package controlplane

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/abhishek/hardware-aware-container-orchestrator/tunnel"
)

// The console's "open shell" button: a browser cannot speak the
// haco-tunnel Upgrade the CLI uses, so this endpoint carries the same exec
// session over a WebSocket. Output and input are binary messages; control
// travels as small JSON text messages:
//
//	browser to server: {"type":"resize","cols":120,"rows":30}
//	server to browser: {"type":"exit","code":0} or {"type":"error","message":"..."}
//
// Only exec is offered: a browser cannot listen on a local port, so there
// is nothing for a forward session to hand its bytes to.

// wsUpgrader leaves CheckOrigin unset, which means the gorilla default: a
// browser's Origin must match this request's Host. That is what stops any
// other web page in the user's browser from opening a shell in a container
// through the local-only API. Clients that send no Origin (curl, tests) pass.
var wsUpgrader = websocket.Upgrader{ReadBufferSize: 4 << 10, WriteBufferSize: 32 << 10}

// wsChunk keeps one browser paste from becoming a frame over the limit.
const wsChunk = 32 << 10

type wsControl struct {
	Type string `json:"type"`
	Cols int    `json:"cols"`
	Rows int    `json:"rows"`
}

// handleTunnelWebSocket: GET /v1/admin/tunnel/ws?project=&service=
// [&revision=][&cmd=..][&tty=1&cols=&rows=] with a WebSocket upgrade.
func (svc *Service) handleTunnelWebSocket(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	q.Set("kind", tunnel.KindExec)
	spec, err := tunnelSpecFromQuery(q)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	ws, err := wsUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return // Upgrade has already answered (403 for a foreign Origin, 400 otherwise)
	}
	defer ws.Close()

	sess, err := svc.OpenTunnel(r.Context(), spec)
	if err != nil {
		wsFail(ws, err)
		return
	}
	defer svc.tunnels.drop(sess.spec.ID)

	var agentConn io.ReadWriteCloser
	select {
	case agentConn = <-sess.attach:
	case <-time.After(tunnelAttachTimeout):
		wsFail(ws, fmt.Errorf("node %s did not answer in %s (is its agent running and up to date?)", sess.node, tunnelAttachTimeout))
		return
	case <-r.Context().Done():
		return
	}
	bridgeExecWebSocket(ws, agentConn)
}

func wsFail(ws *websocket.Conn, err error) {
	msg, _ := json.Marshal(map[string]string{"type": "error", "message": err.Error()})
	_ = ws.WriteMessage(websocket.TextMessage, msg)
	wsClose(ws, websocket.CloseInternalServerErr)
}

func wsClose(ws *websocket.Conn, code int) {
	_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, ""), time.Now().Add(time.Second))
}

// bridgeExecWebSocket joins a browser to an agent's framed exec stream until
// either ends, then closes both.
func bridgeExecWebSocket(ws *websocket.Conn, agent io.ReadWriteCloser) {
	var once sync.Once
	closeAll := func() { once.Do(func() { agent.Close(); ws.Close() }) }
	defer closeAll()

	go func() { // browser to command
		defer closeAll()
		for {
			kind, msg, err := ws.ReadMessage()
			if err != nil {
				return
			}
			switch kind {
			case websocket.BinaryMessage:
				for len(msg) > 0 {
					n := min(len(msg), wsChunk)
					if err := tunnel.WriteFrame(agent, tunnel.FrameData, msg[:n]); err != nil {
						return
					}
					msg = msg[n:]
				}
			case websocket.TextMessage:
				var c wsControl
				if json.Unmarshal(msg, &c) != nil {
					continue
				}
				if c.Type == "resize" && c.Cols > 0 && c.Rows > 0 && c.Cols < 1<<16 && c.Rows < 1<<16 {
					if err := tunnel.WriteFrame(agent, tunnel.FrameResize, tunnel.ResizePayload(c.Cols, c.Rows)); err != nil {
						return
					}
				}
			}
		}
	}()

	for { // command to browser
		typ, p, err := tunnel.ReadFrame(agent)
		if err != nil {
			if !errors.Is(err, io.EOF) {
				wsClose(ws, websocket.CloseInternalServerErr)
			}
			return
		}
		switch typ {
		case tunnel.FrameData:
			if err := ws.WriteMessage(websocket.BinaryMessage, p); err != nil {
				return
			}
		case tunnel.FrameExit:
			code, _ := strconv.Atoi(string(p))
			msg, _ := json.Marshal(map[string]any{"type": "exit", "code": code})
			_ = ws.WriteMessage(websocket.TextMessage, msg)
			wsClose(ws, websocket.CloseNormalClosure)
			return
		}
	}
}
