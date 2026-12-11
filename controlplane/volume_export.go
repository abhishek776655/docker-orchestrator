package controlplane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/abhishek/hardware-aware-container-orchestrator/model"
)

// Moving a service that keeps data in a node-local volume carries that data
// with it. The volume lives in a directory on the old node, which only that
// node's agent can read, so the move asks it for a copy: on its next control
// poll the agent stops the container (so a database flushes and closes its
// files), tars each volume directory and uploads it here. The control plane
// stashes each tarball as the volume's one-time seed (the same
// "<key>:seed:<index>" stash a first deploy uses), and the new node's agent
// fetches and unpacks it before it starts the container there.

// volumeExportPickupTimeout bounds how long a move waits for the old node's
// agent to start the copy (it polls about once a second); one that never
// does is down or too old to know the request.
var volumeExportPickupTimeout = 30 * time.Second

// volumeExportTimeout bounds the copy itself, which for a large database
// over a slow link takes a while.
var volumeExportTimeout = 30 * time.Minute

// volumeExportRequest is what a node's agent is asked to upload: the
// workload and which of its volumes hold node-local data.
type volumeExportRequest struct {
	Key     string              `json:"key"`
	Volumes []volumeExportMount `json:"volumes"`
}

type volumeExportMount struct {
	Index         int    `json:"index"`
	ContainerPath string `json:"container_path"`
}

// volumeExportResult is the agent's report once it has uploaded (or failed
// to upload) a workload's volumes. Exported lists the indexes it uploaded;
// a volume whose directory does not exist on the node is left out.
type volumeExportResult struct {
	Exported []int  `json:"exported"`
	Error    string `json:"error,omitempty"`
}

type pendingVolumeExport struct {
	node     string
	req      volumeExportRequest
	taken    bool
	pickedUp chan struct{}
	done     chan volumeExportResult
}

type volumeExportState struct {
	mu      sync.Mutex
	pending map[string]*pendingVolumeExport // workload key -> export
}

// managedVolumeIndexes lists the volumes of w whose data lives in a
// directory the agent manages on its node — the ones that stay behind when
// the service moves, unless copied. Bind mounts of a host path, single
// files carried with the workload, and directory snapshots fetched from the
// control plane on every start are not among them.
func managedVolumeIndexes(w model.Workload) []volumeExportMount {
	var out []volumeExportMount
	for i, v := range w.Volumes {
		if v.HostPath != "" || v.FileContent != nil || v.RemoteDirKey != "" || v.DockerSocket {
			continue
		}
		out = append(out, volumeExportMount{Index: i, ContainerPath: v.ContainerPath})
	}
	return out
}

func volumeSeedKey(workloadKey string, index int) string {
	return fmt.Sprintf("%s:seed:%d", workloadKey, index)
}

// exportVolumes asks node's agent to upload req's volumes and waits for it
// to finish. It returns the indexes uploaded, each now stashed under
// volumeSeedKey.
func (svc *Service) exportVolumes(ctx context.Context, node string, req volumeExportRequest) ([]int, error) {
	p := &pendingVolumeExport{node: node, req: req, pickedUp: make(chan struct{}), done: make(chan volumeExportResult, 1)}
	st := &svc.volumeExports
	st.mu.Lock()
	if st.pending == nil {
		st.pending = map[string]*pendingVolumeExport{}
	}
	if _, busy := st.pending[req.Key]; busy {
		st.mu.Unlock()
		return nil, fmt.Errorf("%w: its data is already being copied for another move", ErrNotMovable)
	}
	st.pending[req.Key] = p
	st.mu.Unlock()
	defer func() {
		st.mu.Lock()
		delete(st.pending, req.Key)
		st.mu.Unlock()
	}()

	pickup := time.NewTimer(volumeExportPickupTimeout)
	defer pickup.Stop()
	select {
	case <-p.pickedUp:
	case <-pickup.C:
		return nil, fmt.Errorf("%w: the agent on %s did not answer the request to copy its data within %s. Check that it is running and up to date (haco agent run), then move it again, or move it with an empty volume", ErrNotMovable, node, volumeExportPickupTimeout)
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	copying := time.NewTimer(volumeExportTimeout)
	defer copying.Stop()
	select {
	case res := <-p.done:
		if res.Error != "" {
			return nil, fmt.Errorf("%w: copying its data off %s failed: %s", ErrNotMovable, node, res.Error)
		}
		for _, i := range res.Exported {
			if !svc.HasVolumeSnapshot(volumeSeedKey(req.Key, i)) {
				return nil, fmt.Errorf("%w: the agent on %s reported volume %d copied, but the control plane did not receive it", ErrNotMovable, node, i)
			}
		}
		return res.Exported, nil
	case <-copying.C:
		return nil, fmt.Errorf("%w: copying its data off %s did not finish within %s", ErrNotMovable, node, volumeExportTimeout)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// takeVolumeExports hands node's agent the copies it has not yet been asked
// for, on its control poll.
func (svc *Service) takeVolumeExports(node string) []volumeExportRequest {
	st := &svc.volumeExports
	st.mu.Lock()
	defer st.mu.Unlock()
	var out []volumeExportRequest
	for _, p := range st.pending {
		if p.node != node || p.taken {
			continue
		}
		p.taken = true
		close(p.pickedUp)
		out = append(out, p.req)
	}
	return out
}

// pendingVolumeExportFor returns the export node's agent is running for key.
func (svc *Service) pendingVolumeExportFor(node, key string) (*pendingVolumeExport, bool) {
	st := &svc.volumeExports
	st.mu.Lock()
	defer st.mu.Unlock()
	p, ok := st.pending[key]
	if !ok || p.node != node || !p.taken {
		return nil, false
	}
	return p, true
}

var errNoVolumeExport = errors.New("no copy of this workload's volumes was requested from this node")

// handleVolumeExport receives one volume's tarball from the agent copying
// it for a move, and stashes it as that volume's seed.
func (svc *Service) handleVolumeExport(w http.ResponseWriter, r *http.Request) {
	node := r.PathValue("node")
	if authenticated := authenticatedNode(r); authenticated != "" && authenticated != node {
		writeError(w, http.StatusForbidden, fmt.Errorf("credential is not authorized for node %q", node))
		return
	}
	key := strings.Join([]string{r.PathValue("project"), r.PathValue("service"), r.PathValue("revision")}, "/")
	index, err := strconv.Atoi(r.PathValue("index"))
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("volume index %q: %w", r.PathValue("index"), err))
		return
	}
	p, ok := svc.pendingVolumeExportFor(node, key)
	if !ok {
		writeError(w, http.StatusNotFound, fmt.Errorf("%w (%s)", errNoVolumeExport, key))
		return
	}
	requested := false
	for _, v := range p.req.Volumes {
		requested = requested || v.Index == index
	}
	if !requested {
		writeError(w, http.StatusNotFound, fmt.Errorf("volume %d of %s was not requested", index, key))
		return
	}
	if err := svc.stashVolumeSnapshot(volumeSeedKey(key, index), r.Body); err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Errorf("stash volume %d of %s: %w", index, key, err))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleVolumeExportDone is the agent's report that it has uploaded every
// volume it could (or why it could not), which lets the move go ahead.
func (svc *Service) handleVolumeExportDone(w http.ResponseWriter, r *http.Request) {
	node := r.PathValue("node")
	if authenticated := authenticatedNode(r); authenticated != "" && authenticated != node {
		writeError(w, http.StatusForbidden, fmt.Errorf("credential is not authorized for node %q", node))
		return
	}
	key := strings.Join([]string{r.PathValue("project"), r.PathValue("service"), r.PathValue("revision")}, "/")
	var res volumeExportResult
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&res); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	p, ok := svc.pendingVolumeExportFor(node, key)
	if !ok {
		writeError(w, http.StatusNotFound, fmt.Errorf("%w (%s)", errNoVolumeExport, key))
		return
	}
	select {
	case p.done <- res:
	default:
	}
	w.WriteHeader(http.StatusNoContent)
}
