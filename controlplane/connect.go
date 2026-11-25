package controlplane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/abhishek/hardware-aware-container-orchestrator/agent"
	"github.com/abhishek/hardware-aware-container-orchestrator/model"
	"github.com/abhishek/hardware-aware-container-orchestrator/nodeadd"
)

// `haco connect` (roadmap 15): bring every known node's agent back after a
// reboot or sleep. Each node the control plane has seen, that is not
// already heartbeating, gets its agent started over SSH with the
// credential it already holds; nothing is joined and no token is issued.
// Nodes are tried at once, so a laptop that is off costs one SSH timeout,
// not one per node.

// Connect outcomes, one per node.
const (
	ConnectConnected      = "connected"
	ConnectAlreadyRunning = "already running"
	ConnectUnreachable    = "unreachable over SSH"
	ConnectNotJoined      = "not joined"
	ConnectNoSSHTarget    = "no SSH target"
	ConnectAgentFailed    = "agent failed to start"
	ConnectRevoked        = "credential revoked"
	ConnectUnknown        = "unknown node"
)

type ConnectResult struct {
	Node    string `json:"node"`
	Outcome string `json:"outcome"`
	Detail  string `json:"detail,omitempty"`
}

type connectState struct {
	// runner reaches one node; tests replace it. nil means the system ssh.
	runner func(n model.Node) (nodeadd.Runner, error)
	// wait is how long a started agent has to heartbeat.
	wait time.Duration
	// one connect at a time: two would restart the same agents twice.
	mu sync.Mutex
}

func sshRunner(n model.Node) (nodeadd.Runner, error) {
	target, port, err := nodeadd.ParseTarget(n.SSHTarget)
	if err != nil {
		return nil, err
	}
	r := nodeadd.SSH{Target: target, Port: port, Batch: true}
	if n.SSHKey != "" {
		r.Args = []string{"-i", n.SSHKey}
	}
	return r, nil
}

// heartbeating: the node answered recently, so its agent is up.
func heartbeating(n model.Node, now time.Time) bool {
	return n.Availability == model.Available && now.Sub(n.HeartbeatAt) < 30*time.Second
}

// ConnectNodes starts the agent of every listed node (every known node when
// ids is empty) that is not already heartbeating, and waits for each to
// report in. Results are in node order.
func (svc *Service) ConnectNodes(ctx context.Context, ids []string) ([]ConnectResult, error) {
	svc.connect.mu.Lock()
	defer svc.connect.mu.Unlock()

	nodes, err := svc.store.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	active, err := svc.store.ActiveCredentialNodes(ctx)
	if err != nil {
		return nil, err
	}
	byID := map[string]model.Node{}
	for _, n := range nodes {
		byID[n.ID] = n
	}
	var results []ConnectResult
	var todo []model.Node
	if len(ids) == 0 {
		for _, n := range nodes {
			if !active[n.ID] {
				continue // revoked nodes are out of the cluster; only listed when asked for by name
			}
			todo = append(todo, n)
		}
	} else {
		for _, id := range ids {
			n, ok := byID[id]
			if !ok {
				n, ok = nodeByName(nodes, id)
			}
			if !ok {
				results = append(results, ConnectResult{Node: id, Outcome: ConnectUnknown})
				continue
			}
			if !active[n.ID] {
				results = append(results, ConnectResult{Node: n.ID, Outcome: ConnectRevoked, Detail: "join it again with a new token from haco node join-token"})
				continue
			}
			todo = append(todo, n)
		}
	}

	runner := svc.connect.runner
	if runner == nil {
		runner = sshRunner
	}
	wait := svc.connect.wait
	if wait == 0 {
		wait = 45 * time.Second
	}
	out := make([]ConnectResult, len(todo))
	var wg sync.WaitGroup
	for i, n := range todo {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i] = svc.connectOne(ctx, n, runner, wait)
		}()
	}
	wg.Wait()
	results = append(results, out...)
	sort.SliceStable(results, func(i, j int) bool { return results[i].Node < results[j].Node })
	return results, nil
}

func nodeByName(nodes []model.Node, name string) (model.Node, bool) {
	for _, n := range nodes {
		if n.DisplayName != "" && n.DisplayName == name {
			return n, true
		}
	}
	return model.Node{}, false
}

func (svc *Service) connectOne(ctx context.Context, n model.Node, runner func(model.Node) (nodeadd.Runner, error), wait time.Duration) ConnectResult {
	res := ConnectResult{Node: n.ID}
	if heartbeating(n, time.Now()) {
		res.Outcome = ConnectAlreadyRunning
		return res
	}
	if n.Labels["haco.io/role"] == "host" || n.ID == agent.HostNodeID() {
		// Its agent lives in this very process; if it is not heartbeating,
		// Docker on this machine is the problem, not a stopped agent.
		res.Outcome, res.Detail = ConnectAgentFailed, "this machine's own agent runs inside the control plane; check that Docker is running here"
		return res
	}
	if n.SSHTarget == "" {
		res.Outcome, res.Detail = ConnectNoSSHTarget, "set one with: haco node ssh "+n.ID+" user@host"
		return res
	}
	r, err := runner(n)
	if err != nil {
		res.Outcome, res.Detail = ConnectNoSSHTarget, err.Error()
		return res
	}
	started := time.Now()
	sshCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	outcome, detail, err := nodeadd.StartAgent(sshCtx, r, n.AgentPath)
	cancel()
	switch {
	case err != nil && (nodeadd.IsConnectError(err) || errors.Is(err, context.DeadlineExceeded)):
		res.Outcome, res.Detail = ConnectUnreachable, firstLine(detail, err)
		return res
	case err != nil:
		res.Outcome, res.Detail = ConnectAgentFailed, firstLine(detail, err)
		return res
	case outcome == nodeadd.NotJoined:
		res.Outcome, res.Detail = ConnectNotJoined, detail
		return res
	case outcome == nodeadd.NoAgent:
		res.Outcome, res.Detail = ConnectAgentFailed, detail
		return res
	}
	svc.store.RecordNodeEvent(ctx, n.ID, "node_connect", "agent started over SSH by haco connect ("+detail+")")
	if svc.waitForHeartbeat(ctx, n.ID, started, wait) {
		res.Outcome, res.Detail = ConnectConnected, detail
		return res
	}
	res.Outcome = ConnectAgentFailed
	res.Detail = fmt.Sprintf("started (%s) but no heartbeat within %s; see ~/.haco/logs/agent.log or journalctl --user -u haco-agent on it", detail, wait)
	return res
}

func firstLine(detail string, err error) string {
	text := strings.TrimSpace(detail)
	if text == "" {
		text = err.Error()
	}
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		text = text[:i]
	}
	return text
}

func (svc *Service) waitForHeartbeat(ctx context.Context, id string, since time.Time, wait time.Duration) bool {
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		nodes, err := svc.store.ListNodes(ctx)
		if err == nil {
			for _, n := range nodes {
				if n.ID == id && n.Availability == model.Available && !n.HeartbeatAt.Before(since) {
					return true
				}
			}
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(time.Second):
		}
	}
	return false
}

// handleConnectNodes: POST /v1/admin/nodes/connect {"nodes": [...]} (empty
// or absent: every known node).
func (svc *Service) handleConnectNodes(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Nodes []string `json:"nodes"`
	}
	if r.ContentLength != 0 {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
	}
	results, err := svc.ConnectNodes(r.Context(), req.Nodes)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if results == nil {
		results = []ConnectResult{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

// handleSetNodeSSH: POST /v1/admin/nodes/{id}/ssh {"target","key","agent_path"};
// an empty target clears it.
func (svc *Service) handleSetNodeSSH(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Target    string `json:"target"`
		Key       string `json:"key"`
		AgentPath string `json:"agent_path"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	target := strings.TrimSpace(req.Target)
	key := strings.TrimSpace(req.Key)
	agentPath := strings.TrimSpace(req.AgentPath)
	if target != "" {
		if _, _, err := nodeadd.ParseTarget(target); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
	}
	// Both reach ssh or a shell; neither may look like an option or span lines.
	for name, v := range map[string]string{"key": key, "agent_path": agentPath} {
		if strings.HasPrefix(v, "-") || strings.ContainsAny(v, "\n\r\x00") {
			writeError(w, http.StatusBadRequest, fmt.Errorf("%s %q is not a usable path", name, v))
			return
		}
	}
	if target == "" {
		key, agentPath = "", ""
	}
	if err := svc.store.SetNodeSSH(r.Context(), r.PathValue("id"), target, key, agentPath); err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": r.PathValue("id"), "target": target, "key": key, "agent_path": agentPath})
}
