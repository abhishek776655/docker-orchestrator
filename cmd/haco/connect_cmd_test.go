package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func captureStdout(t *testing.T, f func() error) (string, error) {
	t.Helper()
	r, w, _ := os.Pipe()
	old := os.Stdout
	os.Stdout = w
	err := f()
	w.Close()
	os.Stdout = old
	out, _ := io.ReadAll(r)
	return string(out), err
}

func TestConnectPrintsOneLinePerNode(t *testing.T) {
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/admin/nodes/connect" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		var req struct{ Nodes []string }
		_ = json.NewDecoder(r.Body).Decode(&req)
		asked = req.Nodes
		_, _ = io.WriteString(w, `{"results":[{"node":"laptop","outcome":"connected","detail":"LaunchAgent co.haco.agent"},{"node":"nas","outcome":"unreachable over SSH","detail":"timed out"}]}`)
	}))
	defer srv.Close()
	out, err := captureStdout(t, func() error { return connectCmd(srv.URL, []string{"laptop", "nas"}) })
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(asked, ",") != "laptop,nas" {
		t.Fatalf("asked for %v", asked)
	}
	for _, want := range []string{"laptop", "connected", "LaunchAgent co.haco.agent", "nas", "unreachable over SSH", "1 of 2 nodes up"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestConnectExplainsAnOlderControlPlane(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	_, err := captureStdout(t, func() error { return connectCmd(srv.URL, nil) })
	if err == nil || !strings.Contains(err.Error(), "predates haco connect") {
		t.Fatalf("err = %v", err)
	}
}

func TestNodeSSHSendsTargetKeyAndAgentPath(t *testing.T) {
	var got map[string]string
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = io.WriteString(w, `{}`)
	}))
	defer srv.Close()
	if _, err := captureStdout(t, func() error {
		return setNodeSSH(srv.URL, []string{"nas", "me@nas.local:2222", "--ssh-key", "~/.ssh/nas", "--agent", "/opt/haco/agent"})
	}); err != nil {
		t.Fatal(err)
	}
	if path != "/v1/admin/nodes/nas/ssh" || got["target"] != "me@nas.local:2222" || got["key"] != "~/.ssh/nas" || got["agent_path"] != "/opt/haco/agent" {
		t.Fatalf("%s %v", path, got)
	}
	if _, err := captureStdout(t, func() error { return setNodeSSH(srv.URL, []string{"nas", "--clear"}) }); err != nil || got["target"] != "" {
		t.Fatalf("clear sent %v, %v", got, err)
	}
	for _, bad := range [][]string{{"nas"}, {"nas", "--ssh-key"}, {"nas", "a@b", "c@d"}, {"nas", "--bogus"}} {
		if err := setNodeSSH(srv.URL, bad); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

func TestStartRefusesConnectWithAttachedModes(t *testing.T) {
	for _, flag := range []string{"--logs", "--tui", "--foreground"} {
		if err := start("http://127.0.0.1:1", []string{"--connect", flag}); err == nil || !strings.Contains(err.Error(), "--connect") {
			t.Errorf("%s: %v", flag, err)
		}
	}
}
