package controlplane

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/abhishek/hardware-aware-container-orchestrator/store"
	"github.com/abhishek/hardware-aware-container-orchestrator/tunnel"
)

// Port forwards run by the control plane itself, for the console's "Run"
// button. A browser tab cannot listen on a port, but the control plane runs
// on the operator's machine (its API is local-only), so it can: it listens
// on 127.0.0.1 and, for every connection, opens the same forward session
// `haco port-forward` does. Like the CLI, each connection looks the service
// up again, so a forward follows a service that moved node. Forwards live
// in memory and end when the control plane stops.

// Forward is one running forward as the API reports it.
type Forward struct {
	ID          string    `json:"id"`
	Project     string    `json:"project"`
	Service     string    `json:"service"`
	Port        int       `json:"port"`       // the container port
	LocalPort   int       `json:"local_port"` // on 127.0.0.1 of the control-plane machine
	Address     string    `json:"address"`    // "127.0.0.1:<local_port>"
	StartedAt   time.Time `json:"started_at"`
	Connections int       `json:"connections"` // open right now
	LastError   string    `json:"last_error,omitempty"`
}

type activeForward struct {
	info  Forward
	l     net.Listener
	conns map[net.Conn]struct{}
}

type forwardState struct {
	mu   sync.Mutex
	byID map[string]*activeForward
}

// ErrPortInUse: the local port asked for is taken on this machine.
var ErrPortInUse = errors.New("local port is in use")

// StartForward listens on 127.0.0.1:localPort (0: the container port's own
// number, or any free one if that is taken) and forwards each connection to
// port of project/service. Starting the same forward twice returns the one
// already running.
func (svc *Service) StartForward(ctx context.Context, project, service string, port, localPort int) (Forward, error) {
	if project == "" || service == "" {
		return Forward{}, errors.New("project and service are required")
	}
	if port < 1 || port > 65535 || localPort < 0 || localPort > 65535 {
		return Forward{}, errors.New("ports must be 1-65535")
	}
	key := project + "/" + service + "/latest"
	if _, err := svc.store.GetWorkload(ctx, key); err != nil {
		return Forward{}, err
	}

	fs := &svc.forwards
	fs.mu.Lock()
	defer fs.mu.Unlock()
	for _, f := range fs.byID {
		if f.info.Project == project && f.info.Service == service && f.info.Port == port && (localPort == 0 || localPort == f.info.LocalPort) {
			return f.snapshot(), nil
		}
	}

	var l net.Listener
	var err error
	if localPort != 0 {
		l, err = net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(localPort)))
		if err != nil {
			return Forward{}, fmt.Errorf("%w: 127.0.0.1:%d (%v)", ErrPortInUse, localPort, err)
		}
	} else {
		l, err = net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err != nil {
			l, err = net.Listen("tcp", "127.0.0.1:0") // that number is taken: any free one
		}
		if err != nil {
			return Forward{}, fmt.Errorf("listen on 127.0.0.1: %w", err)
		}
	}
	var id [6]byte
	_, _ = rand.Read(id[:])
	addr := l.Addr().(*net.TCPAddr)
	f := &activeForward{
		info: Forward{
			ID: hex.EncodeToString(id[:]), Project: project, Service: service, Port: port,
			LocalPort: addr.Port, Address: addr.String(), StartedAt: time.Now().UTC(),
		},
		l:     l,
		conns: map[net.Conn]struct{}{},
	}
	if fs.byID == nil {
		fs.byID = map[string]*activeForward{}
	}
	fs.byID[f.info.ID] = f
	go svc.acceptForward(f)
	log.Printf("forwarding %s -> %s/%s:%d", f.info.Address, project, service, port)
	return f.snapshot(), nil
}

// snapshot needs forwards.mu held.
func (f *activeForward) snapshot() Forward {
	out := f.info
	out.Connections = len(f.conns)
	return out
}

func (svc *Service) acceptForward(f *activeForward) {
	for {
		c, err := f.l.Accept()
		if err != nil {
			return // stopped
		}
		svc.forwards.mu.Lock()
		f.conns[c] = struct{}{}
		svc.forwards.mu.Unlock()
		go func() {
			err := svc.serveForwardConn(f, c)
			svc.forwards.mu.Lock()
			delete(f.conns, c)
			if err != nil {
				f.info.LastError = err.Error()
			} else {
				f.info.LastError = ""
			}
			svc.forwards.mu.Unlock()
			if err != nil {
				log.Printf("forward %s -> %s/%s:%d: %v", f.info.Address, f.info.Project, f.info.Service, f.info.Port, err)
			}
		}()
	}
}

func (svc *Service) serveForwardConn(f *activeForward, c net.Conn) error {
	defer c.Close()
	spec := tunnel.Spec{Kind: tunnel.KindForward, Key: f.info.Project + "/" + f.info.Service + "/latest", Port: f.info.Port}
	sess, err := svc.OpenTunnel(context.Background(), spec)
	if err != nil {
		return err
	}
	defer svc.tunnels.drop(sess.spec.ID)
	var agentConn io.ReadWriteCloser
	select {
	case agentConn = <-sess.attach:
	case <-time.After(tunnelAttachTimeout):
		return fmt.Errorf("node %s did not answer in %s (is its agent running and up to date?)", sess.node, tunnelAttachTimeout)
	}
	splice(c, agentConn)
	return nil
}

// StopForward closes the listener and every connection through it.
func (svc *Service) StopForward(id string) bool {
	fs := &svc.forwards
	fs.mu.Lock()
	f := fs.byID[id]
	delete(fs.byID, id)
	var conns []net.Conn
	if f != nil {
		for c := range f.conns {
			conns = append(conns, c)
		}
	}
	fs.mu.Unlock()
	if f == nil {
		return false
	}
	f.l.Close()
	for _, c := range conns {
		c.Close()
	}
	log.Printf("stopped forwarding %s -> %s/%s:%d", f.info.Address, f.info.Project, f.info.Service, f.info.Port)
	return true
}

// Forwards lists the running forwards, optionally for one project.
func (svc *Service) Forwards(project string) []Forward {
	fs := &svc.forwards
	fs.mu.Lock()
	defer fs.mu.Unlock()
	out := []Forward{}
	for _, f := range fs.byID {
		if project == "" || f.info.Project == project {
			out = append(out, f.snapshot())
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Service != out[j].Service {
			return out[i].Service < out[j].Service
		}
		return out[i].Port < out[j].Port
	})
	return out
}

// sameOriginOrNone refuses a browser request sent from another site: the
// API is local-only, but any page the operator has open could still post to
// it. Clients that send no Origin (the CLI, curl) pass.
func sameOriginOrNone(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	return err == nil && u.Host == r.Host
}

// handleStartForward: POST /v1/admin/forwards {"project","service","port","local_port"}.
func (svc *Service) handleStartForward(w http.ResponseWriter, r *http.Request) {
	if !sameOriginOrNone(r) {
		writeError(w, http.StatusForbidden, errors.New("cross-site request refused"))
		return
	}
	var req struct {
		Project   string `json:"project"`
		Service   string `json:"service"`
		Port      int    `json:"port"`
		LocalPort int    `json:"local_port"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	f, err := svc.StartForward(r.Context(), req.Project, req.Service, req.Port, req.LocalPort)
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, err)
	case errors.Is(err, ErrPortInUse):
		writeError(w, http.StatusConflict, err)
	case err != nil:
		writeError(w, http.StatusBadRequest, err)
	default:
		writeJSON(w, http.StatusOK, f)
	}
}

// handleListForwards: GET /v1/admin/forwards[?project=].
func (svc *Service) handleListForwards(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, svc.Forwards(r.URL.Query().Get("project")))
}

// handleStopForward: DELETE /v1/admin/forwards/{id}.
func (svc *Service) handleStopForward(w http.ResponseWriter, r *http.Request) {
	if !sameOriginOrNone(r) {
		writeError(w, http.StatusForbidden, errors.New("cross-site request refused"))
		return
	}
	if !svc.StopForward(r.PathValue("id")) {
		writeError(w, http.StatusNotFound, errors.New("no such forward"))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
