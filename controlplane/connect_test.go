package controlplane

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/abhishek/hardware-aware-container-orchestrator/model"
	"github.com/abhishek/hardware-aware-container-orchestrator/nodeadd"
	"github.com/abhishek/hardware-aware-container-orchestrator/store"
)

// scriptedRunner plays one machine: what the start script prints, or how
// ssh fails, and optionally a heartbeat from the agent it "started".
type scriptedRunner struct {
	out   string
	err   error
	after func()
}

func (r scriptedRunner) Run(context.Context, string) (string, error) {
	if r.after != nil {
		go func() { time.Sleep(50 * time.Millisecond); r.after() }()
	}
	return r.out, r.err
}

func (scriptedRunner) Copy(context.Context, string, string) error { return nil }

func connectFixture(t *testing.T) (*Service, *store.Store) {
	t.Helper()
	ctx := context.Background()
	s, err := store.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	stale := time.Now().Add(-time.Hour)
	add := func(id, target string, fresh bool) {
		n := model.Node{ID: id, Address: "10.0.0.9", Architecture: "arm64", Labels: map[string]string{}, Capabilities: map[string]bool{}, Availability: model.Unavailable, HeartbeatAt: stale}
		if fresh {
			n.Availability, n.HeartbeatAt = model.Available, time.Now()
		}
		if err := s.UpsertNode(ctx, n); err != nil {
			t.Fatal(err)
		}
		if err := s.CreateAgentCredential(ctx, id, "hash-"+id); err != nil {
			t.Fatal(err)
		}
		if target != "" {
			if err := s.SetNodeSSH(ctx, id, target, "", ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	add("laptop", "me@laptop.local", false)
	add("off-box", "me@off-box.local", false)
	add("never-joined", "me@fresh.local", false)
	add("no-target", "", false)
	add("running", "me@running.local", true)
	add("revoked", "me@gone.local", false)
	if err := s.RevokeAgentCredential(ctx, "revoked"); err != nil {
		t.Fatal(err)
	}

	sshDown := exec.Command("sh", "-c", "echo 'ssh: connect to host off-box.local port 22: Operation timed out' >&2; exit 255").Run()
	svc := New(s)
	svc.connect.wait = 3 * time.Second
	svc.connect.runner = func(n model.Node) (nodeadd.Runner, error) {
		switch n.ID {
		case "laptop":
			return scriptedRunner{out: "HACO_STARTED LaunchAgent co.haco.agent\n", after: func() { _ = s.Heartbeat(ctx, "laptop", model.Thermal{}, nil) }}, nil
		case "off-box":
			return scriptedRunner{out: "ssh: connect to host off-box.local port 22: Operation timed out\n", err: sshDown}, nil
		case "never-joined":
			return scriptedRunner{out: "HACO_NOT_JOINED\n"}, nil
		}
		return nil, errors.New("this node must not be dialed: " + n.ID)
	}
	return svc, s
}

func outcomes(results []ConnectResult) map[string]string {
	out := map[string]string{}
	for _, r := range results {
		out[r.Node] = r.Outcome
	}
	return out
}

func TestConnectBringsBackEveryNodeAndSaysWhatHappenedToEach(t *testing.T) {
	svc, _ := connectFixture(t)
	start := time.Now()
	results, err := svc.ConnectNodes(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := outcomes(results)
	want := map[string]string{
		"laptop":       ConnectConnected,
		"off-box":      ConnectUnreachable,
		"never-joined": ConnectNotJoined,
		"no-target":    ConnectNoSSHTarget,
		"running":      ConnectAlreadyRunning,
	}
	for id, o := range want {
		if got[id] != o {
			t.Errorf("%s: %q, want %q", id, got[id], o)
		}
	}
	if _, listed := got["revoked"]; listed {
		t.Error("a revoked node was tried as part of 'connect all'")
	}
	// The unreachable node must not hold the others up past its own SSH failure.
	if time.Since(start) > 2500*time.Millisecond {
		t.Errorf("connect took %s", time.Since(start))
	}
	for _, r := range results {
		if r.Node == "off-box" && !strings.Contains(r.Detail, "timed out") {
			t.Errorf("unreachable detail = %q", r.Detail)
		}
	}
}

func TestConnectByNameReportsRevokedAndUnknownNodes(t *testing.T) {
	svc, _ := connectFixture(t)
	results, err := svc.ConnectNodes(t.Context(), []string{"revoked", "ghost"})
	if err != nil {
		t.Fatal(err)
	}
	got := outcomes(results)
	if got["revoked"] != ConnectRevoked || got["ghost"] != ConnectUnknown || len(got) != 2 {
		t.Fatalf("got %v", got)
	}
}

func TestConnectSaysWhenAStartedAgentNeverReportsIn(t *testing.T) {
	svc, s := connectFixture(t)
	svc.connect.wait = 1500 * time.Millisecond
	svc.connect.runner = func(model.Node) (nodeadd.Runner, error) {
		return scriptedRunner{out: "HACO_STARTED nohup agent run\n"}, nil // no heartbeat follows
	}
	results, err := svc.ConnectNodes(t.Context(), []string{"laptop"})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].Outcome != ConnectAgentFailed || !strings.Contains(results[0].Detail, "no heartbeat") {
		t.Fatalf("results = %+v", results)
	}
	events, _ := s.ListEvents(t.Context(), 20, "")
	found := false
	for _, e := range events {
		found = found || (e.Type == "node_connect" && e.NodeID == "laptop")
	}
	if !found {
		t.Fatal("no node_connect event recorded")
	}
}

func TestSettingAnSSHTargetIsValidated(t *testing.T) {
	svc, s := connectFixture(t)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/admin/nodes/{id}/ssh", svc.handleSetNodeSSH)
	mux.HandleFunc("POST /v1/admin/nodes/connect", svc.handleConnectNodes)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	post := func(path, body string) *http.Response {
		resp, err := http.Post(srv.URL+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	stored := func() model.Node {
		nodes, _ := s.ListNodes(t.Context())
		for _, n := range nodes {
			if n.ID == "no-target" {
				return n
			}
		}
		return model.Node{}
	}
	if r := post("/v1/admin/nodes/no-target/ssh", `{"target":"me@box.local:2222","key":"~/.ssh/haco","agent_path":"/opt/haco/agent"}`); r.StatusCode != 200 {
		t.Fatalf("status %d", r.StatusCode)
	}
	if n := stored(); n.SSHTarget != "me@box.local:2222" || n.SSHKey != "~/.ssh/haco" || n.AgentPath != "/opt/haco/agent" {
		t.Fatalf("stored %+v", n)
	}
	for _, bad := range []string{`{"target":"-oProxyCommand=sh"}`, `{"target":"me@box","key":"-oProxyCommand=sh"}`, `{"target":"me@box","agent_path":"a\nb"}`} {
		if r := post("/v1/admin/nodes/no-target/ssh", bad); r.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: status %d", bad, r.StatusCode)
		}
	}
	if r := post("/v1/admin/nodes/no-target/ssh", `{"target":""}`); r.StatusCode != 200 || stored().SSHTarget != "" || stored().SSHKey != "" {
		t.Fatal("an empty target must clear it")
	}
	if r := post("/v1/admin/nodes/ghost/ssh", `{"target":"me@x"}`); r.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown node: %d", r.StatusCode)
	}

	resp := post("/v1/admin/nodes/connect", `{"nodes":["running"]}`)
	var body struct{ Results []ConnectResult }
	_ = json.NewDecoder(resp.Body).Decode(&body)
	if len(body.Results) != 1 || body.Results[0].Outcome != ConnectAlreadyRunning {
		t.Fatalf("connect endpoint = %+v", body)
	}
}
