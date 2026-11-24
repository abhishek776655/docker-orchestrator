package controlplane

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/abhishek/hardware-aware-container-orchestrator/tunnel"
)

func wsTunnelServer(t *testing.T) (*Service, *httptest.Server) {
	t.Helper()
	svc, _ := tunnelServer(t)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/admin/tunnel/ws", svc.handleTunnelWebSocket)
	mux.HandleFunc("GET /v1/agent/{node}/tunnel-requests", svc.handleTunnelRequests)
	mux.HandleFunc("POST /v1/agent/{node}/tunnel/{id}", svc.handleTunnelAttach)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return svc, srv
}

func wsURL(srv *httptest.Server, query string) string {
	return "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/admin/tunnel/ws?" + query
}

// A browser terminal's keystrokes reach the agent as stdin frames, its
// resize as a resize frame, and the command's output and exit code come back
// as binary and JSON messages.
func TestWebSocketShellCarriesInputOutputResizeAndExit(t *testing.T) {
	_, srv := wsTunnelServer(t)

	agentSaw := make(chan string, 4)
	go func() { // the agent
		resp, err := http.Get(srv.URL + "/v1/agent/node-b/tunnel-requests?wait=5")
		if err != nil {
			t.Error(err)
			return
		}
		var specs []tunnel.Spec
		_ = json.NewDecoder(resp.Body).Decode(&specs)
		resp.Body.Close()
		if len(specs) != 1 || specs[0].Kind != tunnel.KindExec || !specs[0].TTY || specs[0].Cols != 100 || specs[0].Rows != 30 || strings.Join(specs[0].Cmd, " ") != "sh -c bash" {
			t.Errorf("spec = %+v", specs)
			return
		}
		conn, r := upgrade(t, srv, "POST", "/v1/agent/node-b/tunnel/"+specs[0].ID)
		if conn == nil {
			t.Errorf("agent attach refused: %s", r.Status)
			return
		}
		defer conn.Close()
		_ = tunnel.WriteFrame(conn, tunnel.FrameData, []byte("$ "))
		for i := 0; i < 2; i++ {
			typ, p, err := tunnel.ReadFrame(conn)
			if err != nil {
				t.Error(err)
				return
			}
			switch typ {
			case tunnel.FrameData:
				agentSaw <- "data:" + string(p)
			case tunnel.FrameResize:
				c, r, _ := tunnel.ParseResize(p)
				agentSaw <- "resize:" + strings.Join([]string{itoa(c), itoa(r)}, "x")
			}
		}
		_ = tunnel.WriteFrame(conn, tunnel.FrameExit, []byte("3"))
	}()

	ws, _, err := websocket.DefaultDialer.Dial(wsURL(srv, "project=demo&service=api&tty=1&cols=100&rows=30&cmd=sh&cmd=-c&cmd=bash"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))

	kind, msg, err := ws.ReadMessage()
	if err != nil || kind != websocket.BinaryMessage || string(msg) != "$ " {
		t.Fatalf("first message = %d %q, %v", kind, msg, err)
	}
	_ = ws.WriteMessage(websocket.BinaryMessage, []byte("ls\r"))
	_ = ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"resize","cols":132,"rows":43}`))

	got := map[string]bool{}
	for i := 0; i < 2; i++ {
		select {
		case s := <-agentSaw:
			got[s] = true
		case <-time.After(3 * time.Second):
			t.Fatalf("agent saw only %v", got)
		}
	}
	if !got["data:ls\r"] || !got["resize:132x43"] {
		t.Fatalf("agent saw %v", got)
	}

	kind, msg, err = ws.ReadMessage()
	if err != nil || kind != websocket.TextMessage {
		t.Fatalf("exit message = %d %q, %v", kind, msg, err)
	}
	var exit struct {
		Type string `json:"type"`
		Code int    `json:"code"`
	}
	if json.Unmarshal(msg, &exit) != nil || exit.Type != "exit" || exit.Code != 3 {
		t.Fatalf("exit message = %s", msg)
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func TestWebSocketShellTellsTheBrowserWhyItCannotRun(t *testing.T) {
	_, srv := wsTunnelServer(t)
	ws, _, err := websocket.DefaultDialer.Dial(wsURL(srv, "project=demo&service=ghost"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	_ = ws.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, msg, err := ws.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	var m struct{ Type, Message string }
	if json.Unmarshal(msg, &m) != nil || m.Type != "error" || m.Message == "" {
		t.Fatalf("message = %s", msg)
	}
}

func TestWebSocketShellRefusesBadRequestsBeforeUpgrading(t *testing.T) {
	_, srv := wsTunnelServer(t)
	_, resp, err := websocket.DefaultDialer.Dial(wsURL(srv, "project=demo"), nil)
	if err == nil || resp == nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("err = %v, resp = %v", err, resp)
	}
}

// Any web page can open a WebSocket to a local port; the Origin check is the
// only thing keeping it from getting a shell in a container.
func TestWebSocketShellRefusesAForeignOrigin(t *testing.T) {
	svc, srv := wsTunnelServer(t)
	hdr := http.Header{"Origin": {"https://evil.example"}}
	_, resp, err := websocket.DefaultDialer.Dial(wsURL(srv, "project=demo&service=api"), hdr)
	if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("err = %v, resp = %v", err, resp)
	}
	svc.tunnels.mu.Lock()
	defer svc.tunnels.mu.Unlock()
	if len(svc.tunnels.sessions) != 0 {
		t.Fatal("a refused page still started a session")
	}
}

func TestWebSocketShellAcceptsTheConsolesOwnOrigin(t *testing.T) {
	_, srv := wsTunnelServer(t)
	hdr := http.Header{"Origin": {srv.URL}}
	ws, _, err := websocket.DefaultDialer.Dial(wsURL(srv, "project=demo&service=ghost"), hdr)
	if err != nil {
		t.Fatalf("same-origin console refused: %v", err)
	}
	ws.Close()
}
