package controlplane

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/abhishek/hardware-aware-container-orchestrator/model"
	"github.com/abhishek/hardware-aware-container-orchestrator/store"
)

// ErrMoveNeedsEmptyVolume: the service keeps data in a node-local volume and
// the node it is on can't hand it over (it is offline), so moving it now
// means starting with an empty volume, which the operator has to accept.
var ErrMoveNeedsEmptyVolume = errors.New("moving needs the operator to accept an empty volume")

// ErrNotMovable: the service can't be moved as it is right now.
var ErrNotMovable = errors.New("service cannot be moved")

// MoveResult is what MoveWorkload did.
type MoveResult struct {
	From      string          `json:"from"`
	To        string          `json:"to"`
	Decision  *model.Decision `json:"decision,omitempty"`
	Restarted []string        `json:"restarted"` // dependents restarted to pick up the new address
}

// MoveWorkload runs a service on another node: the old node's agent removes
// its container, the new node's agent starts it, and the services that
// depend on it are restarted so their address entries point at the new node
// (an address is resolved when a container starts, not afterwards).
//
// A service with a node-local volume takes its data along: the old node's
// agent stops it, uploads each volume, and the new node unpacks that copy
// before it starts (volume_export.go). That needs the old node online; when
// it is not, the move is refused unless acceptEmptyVolume says to start with
// an empty volume instead, leaving the old data where it is.
//
// force places it even if the scheduler rejects the node (a busy port, not
// enough memory).
func (svc *Service) MoveWorkload(ctx context.Context, key, node string, force, acceptEmptyVolume bool) (*MoveResult, error) {
	rec, err := svc.store.GetWorkload(ctx, key)
	if err != nil {
		return nil, err
	}
	if node == "" {
		return nil, fmt.Errorf("%w: choose a node", ErrNotMovable)
	}
	if rec.NodeID == node {
		return nil, fmt.Errorf("%w: it already runs on %s", ErrNotMovable, node)
	}
	if rec.DesiredState != model.DesiredRunning || rec.Status == model.StatusStopped {
		return nil, fmt.Errorf("%w: it is stopped; start it first, then move it", ErrNotMovable)
	}

	w := rec.Workload
	w.Volumes = append([]model.VolumeMount(nil), w.Volumes...)
	// A volume's seed is consumed once, by the first node to create the
	// volume, and the control plane keeps it only until it restarts. The
	// new node creates the volume afresh, so it must not be pointed at the
	// deploy-time seed: that is stale at best, and gone after a restart,
	// which fails the start with "no stashed volume seed". Below, a volume
	// whose data is copied gets a seed again, holding that copy.
	for i := range w.Volumes {
		w.Volumes[i].SeedDirKey = ""
	}
	var carry []volumeExportMount
	if w.Storage.Class == model.NodeLocalPersistent {
		w.Storage.PinnedNodeID = node // the volume's home is now the new node
		if !acceptEmptyVolume {
			carry = managedVolumeIndexes(w)
		}
	}
	// What the new node has to fetch from this control plane: it holds those
	// copies in memory only, so after a restart there is nothing to send.
	for _, v := range w.Volumes {
		if v.RemoteDirKey != "" {
			if !svc.HasVolumeSnapshot(v.RemoteDirKey) {
				return nil, fmt.Errorf("%w: the control plane no longer holds the source snapshot for %s (it restarted since the deploy), so another node can't get it; redeploy the service instead", ErrNotMovable, v.ContainerPath)
			}
		}
	}
	if w.RemoteBuild != nil {
		if !svc.HasBuildContext(key) {
			return nil, fmt.Errorf("%w: the control plane no longer holds its build context (it restarted since the deploy), so another node can't build it; redeploy the service instead", ErrNotMovable)
		}
	}

	w.Constraints.PinnedNodeID = node
	w.Constraints.Forced = force
	if len(carry) > 0 {
		// Copying stops the service on the old node, so first make sure the
		// new node will take it, and that the old one is there to ask.
		if result, err := svc.checkPlacement(ctx, w); err != nil {
			return &MoveResult{From: rec.NodeID, To: node, Decision: result}, err
		}
		if err := svc.sourceOnline(ctx, rec.NodeID, node); err != nil {
			return nil, err
		}
		exported, err := svc.exportVolumes(ctx, rec.NodeID, volumeExportRequest{Key: key, Volumes: carry})
		if err != nil {
			return nil, err
		}
		for _, i := range exported {
			w.Volumes[i].SeedDirKey = volumeSeedKey(key, i)
		}
	}

	from := rec.NodeID
	result, err := svc.Submit(ctx, w, false)
	if err != nil {
		failed := &MoveResult{From: from, To: node}
		if result != nil {
			failed.Decision = result.Decision
		}
		// A copy already made stopped the service on the old node; its
		// agent starts it there again shortly (agent.exportHold).
		return failed, err
	}
	_ = svc.store.UpdateStatus(ctx, key, model.StatusAssigned, fmt.Sprintf("moved from %s to %s by operator", from, node), "")

	out := &MoveResult{From: from, To: node, Decision: result.Decision, Restarted: []string{}}
	all, err := svc.store.ListWorkloads(ctx, rec.Project)
	if err != nil {
		return out, err
	}
	for _, d := range dependentsToRestart([]store.WorkloadRecord{*rec}, all, rec.Project) {
		if err := svc.RestartWorkload(ctx, d.Key()); err != nil {
			return out, fmt.Errorf("restart %s: %w", d.Service, err)
		}
		out.Restarted = append(out.Restarted, d.Service)
	}
	return out, nil
}

// checkPlacement reports whether the scheduler would put w where it is
// pinned, without placing it, and the decision when it would not.
func (svc *Service) checkPlacement(ctx context.Context, w model.Workload) (*model.Decision, error) {
	_, result, err := svc.place(ctx, w, false)
	if err != nil && result != nil {
		return result.Decision, err
	}
	return nil, err
}

// sourceOnline refuses a move whose volume data sits on a node that can't
// hand it over right now.
func (svc *Service) sourceOnline(ctx context.Context, from, to string) error {
	nodes, err := svc.store.ListNodes(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(nodes, func(n model.Node) bool { return n.ID == from })
	if i >= 0 && (nodes[i].Availability == model.Available || nodes[i].Availability == model.Disabled) {
		return nil
	}
	state := "not in the cluster"
	if i >= 0 {
		state = string(nodes[i].Availability)
	}
	return fmt.Errorf("%w: its data is on %s, which is %s, so it can't be copied to %s. Start the agent on %s (haco agent run) and move it again, or move it with an empty volume (the old data stays on %s)", ErrMoveNeedsEmptyVolume, from, state, to, from, from)
}
