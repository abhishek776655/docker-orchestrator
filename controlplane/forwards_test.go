package controlplane

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/abhishek/hardware-aware-container-orchestrator/tunnel"
)

func forwardServer(t *testing.T) (*Service, *httptest.Server) {
	t.Helper()
	svc, _ := tunnelServer(t)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/admin/forwards", svc.handleStartForward)
	mux.HandleFunc("GET /v1/admin/forwards", svc.handleListForwards)
	mux.HandleFunc("DELETE /v1/admin/forwards/{id}", svc.handleStopForward)
	mux.HandleFunc("GET /v1/agent/{node}/tunnel-requests", svc.handleTunnelRequests)
	mux.HandleFunc("POST /v1/agent/{node}/tunnel/{id}", svc.handleTunnelAttach)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Cleanup(func() {
		for _, f := range svc.Forwards("") {
			svc.StopForward(f.ID)
		}
	})
	return svc, srv
}

// freePort returns a port nothing on this machine listens on right now.
func freePort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return itoa(l.Addr().(*net.TCPAddr).Port)
}

func startForward(t *testing.T, srv *httptest.Server, body string, origin string) (*http.Response, Forward) {
	t.Helper()
	req, _ := http.NewRequest("POST", srv.URL+"/v1/admin/forwards", strings.NewReader(body))
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var f Forward
	_ = json.NewDecoder(resp.Body).Decode(&f)
	return resp, f
}

// fakeAgentEcho serves one forward session: it checks the spec and echoes
// what it reads back in upper case.
func fakeAgentEcho(t *testing.T, srv *httptest.Server, wantPort int) {
	resp, err := http.Get(srv.URL + "/v1/agent/node-b/tunnel-requests?wait=5")
	if err != nil {
		t.Error(err)
		return
	}
	var specs []tunnel.Spec
	_ = json.NewDecoder(resp.Body).Decode(&specs)
	resp.Body.Close()
	if len(specs) != 1 || specs[0].Kind != tunnel.KindForward || specs[0].Port != wantPort || specs[0].Key != "demo/api/latest" {
		t.Errorf("spec = %+v", specs)
		return
	}
	conn, r := upgrade(t, srv, "POST", "/v1/agent/node-b/tunnel/"+specs[0].ID)
	if conn == nil {
		t.Errorf("agent attach refused: %s", r.Status)
		return
	}
	defer conn.Close()
	buf := make([]byte, 64)
	n, err := conn.Read(buf)
	if err != nil {
		t.Error(err)
		return
	}
	_, _ = conn.Write(bytes.ToUpper(buf[:n]))
}

// The console's Run button: the control plane listens on 127.0.0.1 and a
// connection there reaches the container port through the node's agent.
func TestForwardCarriesBytesToTheService(t *testing.T) {
	_, srv := forwardServer(t)
	resp, f := startForward(t, srv, `{"project":"demo","service":"api","port":5432,"local_port":`+freePort(t)+`}`, "")
	if resp.StatusCode != http.StatusOK || f.ID == "" || !strings.HasPrefix(f.Address, "127.0.0.1:") || f.Port != 5432 {
		t.Fatalf("start = %s %+v", resp.Status, f)
	}

	go fakeAgentEcho(t, srv, 5432)
	c, err := net.DialTimeout("tcp", f.Address, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write([]byte("select 1")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64)
	n, err := io.ReadAtLeast(c, buf, len("SELECT 1"))
	if err != nil || string(buf[:n]) != "SELECT 1" {
		t.Fatalf("read %q, %v", buf[:n], err)
	}
}

func TestForwardListStopAndReuse(t *testing.T) {
	svc, srv := forwardServer(t)
	body := `{"project":"demo","service":"api","port":8080,"local_port":` + freePort(t) + `}`
	_, a := startForward(t, srv, body, "")
	_, again := startForward(t, srv, `{"project":"demo","service":"api","port":8080}`, "")
	if a.ID == "" || again.ID != a.ID {
		t.Fatalf("starting the same forward twice made two: %s and %s", a.ID, again.ID)
	}

	resp, err := http.Get(srv.URL + "/v1/admin/forwards?project=demo")
	if err != nil {
		t.Fatal(err)
	}
	var list []Forward
	_ = json.NewDecoder(resp.Body).Decode(&list)
	resp.Body.Close()
	if len(list) != 1 || list[0].ID != a.ID {
		t.Fatalf("list = %+v", list)
	}

	req, _ := http.NewRequest("DELETE", srv.URL+"/v1/admin/forwards/"+a.ID, nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("stop = %v %v", resp, err)
	}
	if len(svc.Forwards("")) != 0 {
		t.Fatal("forward still listed after stop")
	}
	if c, err := net.DialTimeout("tcp", a.Address, time.Second); err == nil {
		c.Close()
		t.Fatal("still listening after stop")
	}
	resp, _ = http.DefaultClient.Do(req)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("second stop = %s", resp.Status)
	}
}

func TestForwardRefusesTakenPortUnknownServiceAndOtherSites(t *testing.T) {
	_, srv := forwardServer(t)
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	port := taken.Addr().(*net.TCPAddr).Port

	if resp, _ := startForward(t, srv, `{"project":"demo","service":"api","port":80,"local_port":`+itoa(port)+`}`, ""); resp.StatusCode != http.StatusConflict {
		t.Fatalf("taken local port: %s", resp.Status)
	}
	if resp, _ := startForward(t, srv, `{"project":"demo","service":"nope","port":80}`, ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown service: %s", resp.Status)
	}
	if resp, _ := startForward(t, srv, `{"project":"demo","service":"api","port":0}`, ""); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("port 0: %s", resp.Status)
	}
	if resp, _ := startForward(t, srv, `{"project":"demo","service":"api","port":80,"local_port":`+freePort(t)+`}`, "https://evil.example"); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign origin: %s", resp.Status)
	}
	host := strings.TrimPrefix(srv.URL, "http://")
	if resp, _ := startForward(t, srv, `{"project":"demo","service":"api","port":80,"local_port":`+freePort(t)+`}`, "http://"+host); resp.StatusCode != http.StatusOK {
		t.Fatalf("same origin: %s", resp.Status)
	}
}

// When the taken number is the container port's own and no local port was
// asked for, any free port is used instead.
func TestForwardFallsBackToAFreePort(t *testing.T) {
	_, srv := forwardServer(t)
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	port := taken.Addr().(*net.TCPAddr).Port
	resp, f := startForward(t, srv, `{"project":"demo","service":"api","port":`+itoa(port)+`}`, "")
	if resp.StatusCode != http.StatusOK || f.LocalPort == port || f.LocalPort == 0 {
		t.Fatalf("start = %s %+v (taken %d)", resp.Status, f, port)
	}
}

// When the service closes the connection (an HTTP server ending an idle
// keep-alive, say), the agent's side of the session ends, and the local
// client must be told at once. Otherwise a browser reuses the connection and
// waits forever for an answer that cannot come.
func TestForwardPassesTheServiceClosingOnToTheClient(t *testing.T) {
	_, srv := forwardServer(t)
	_, f := startForward(t, srv, `{"project":"demo","service":"api","port":5432,"local_port":`+freePort(t)+`}`, "")

	go fakeAgentEcho(t, srv, 5432) // closes its side after one answer
	c, err := net.DialTimeout("tcp", f.Address, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64)
	if n, err := io.ReadAtLeast(c, buf, 4); err != nil || string(buf[:n]) != "PING" {
		t.Fatalf("read %q, %v", buf[:n], err)
	}
	if _, err := c.Read(buf); err != io.EOF {
		t.Fatalf("after the agent closed its side: read err = %v, want io.EOF", err)
	}
}
