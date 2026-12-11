package controlplane

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/abhishek/hardware-aware-container-orchestrator/model"
	"github.com/abhishek/hardware-aware-container-orchestrator/store"
)

// NewHandler builds the control-plane HTTP API (SRS 5.1 "Control Plane
// API"). Paths and payload shapes are intentionally simple/unfrozen, per
// SRS 12.2 — a real OpenAPI contract comes once M2 is proven.
func NewHandler(svc *Service) http.Handler {
	mux := http.NewServeMux()
	svc.registerLicenseRoutes(mux)

	mux.HandleFunc("POST /v1/nodes", svc.handleRegisterNode)
	mux.HandleFunc("POST /v1/nodes/{id}/heartbeat", svc.handleHeartbeat)
	mux.HandleFunc("GET /v1/nodes", svc.handleListNodes)
	mux.HandleFunc("GET /v1/discovered", svc.handleListDiscovered)

	mux.HandleFunc("POST /v1/workloads", svc.refuseDuringShutdown(svc.handleSubmit))
	mux.HandleFunc("GET /v1/workloads", svc.handleListWorkloads)
	mux.HandleFunc("GET /v1/projects", svc.handleListProjects)
	mux.HandleFunc("GET /v1/workloads/{key...}", svc.handleGetWorkload)
	mux.HandleFunc("GET /v1/workloads/{project}/{service}/{revision}/logs", svc.handleGetWorkloadLogs)
	mux.HandleFunc("POST /v1/workloads/{project}/{service}/{revision}/stop", svc.refuseDuringShutdown(svc.handleStopWorkload))
	mux.HandleFunc("DELETE /v1/workloads/{project}/{service}/{revision}", svc.handleDeleteWorkload)
	mux.HandleFunc("POST /v1/workloads/{project}/{service}/{revision}/start", svc.refuseDuringShutdown(svc.handleStartWorkload))
	mux.HandleFunc("POST /v1/workloads/{project}/{service}/{revision}/restart", svc.refuseDuringShutdown(svc.handleRestartWorkload))
	mux.HandleFunc("POST /v1/workloads/{project}/{service}/{revision}/move", svc.refuseDuringShutdown(svc.handleMoveWorkload))
	mux.HandleFunc("POST /v1/admin/nodes/{id}/name", svc.handleSetNodeName)
	mux.HandleFunc("POST /v1/admin/nodes/{id}/limits", svc.handleSetNodeLimits)
	mux.HandleFunc("POST /v1/admin/nodes/{id}/reliability", svc.handleSetNodeReliability)
	mux.HandleFunc("POST /v1/admin/nodes/{id}/ssh", svc.handleSetNodeSSH)
	mux.HandleFunc("POST /v1/admin/nodes/connect", svc.handleConnectNodes)
	mux.HandleFunc("POST /v1/admin/nodes/{id}/images/remove", svc.handleRemoveNodeImages)
	mux.HandleFunc("POST /v1/admin/images/push", svc.handleImagePush)
	mux.HandleFunc("POST /v1/admin/tunnel", svc.handleTunnelOpen)
	mux.HandleFunc("GET /v1/admin/tunnel/ws", svc.handleTunnelWebSocket)
	mux.HandleFunc("POST /v1/admin/forwards", svc.handleStartForward)
	mux.HandleFunc("GET /v1/admin/forwards", svc.handleListForwards)
	mux.HandleFunc("DELETE /v1/admin/forwards/{id}", svc.handleStopForward)
	mux.HandleFunc("POST /v1/agent/{node}/images-removed", svc.handleImagesRemoved)
	mux.HandleFunc("POST /v1/admin/nodes/{id}/volumes/remove", svc.handleRemoveVolumes)
	mux.HandleFunc("POST /v1/agent/{node}/volumes-removed", svc.handleVolumesRemoved)
	mux.HandleFunc("DELETE /v1/workloads", svc.handleDeleteWorkloads)

	mux.HandleFunc("GET /v1/agent/{node}/assignments", svc.handleAssignments)
	mux.HandleFunc("POST /v1/agent/status", svc.handleReportStatus)
	mux.HandleFunc("GET /v1/agent/{node}/log-requests", svc.handleTakeLiveLogRequests)
	mux.HandleFunc("POST /v1/agent/{node}/log-response", svc.handleDeliverLiveLogs)
	mux.HandleFunc("GET /v1/agent/{node}/control", svc.handleAgentControl)
	mux.HandleFunc("POST /v1/agent/{node}/shutdown-done", svc.handleShutdownDone)
	mux.HandleFunc("POST /v1/nodes/{id}/pause", svc.handlePauseNode)
	mux.HandleFunc("POST /v1/admin/shutdown", svc.handleShutdown)
	mux.HandleFunc("POST /v1/admin/nodes/{id}/rename", svc.refuseDuringShutdown(svc.handleRenameNode))
	mux.HandleFunc("POST /v1/agent/{node}/rename-commit", svc.handleRenameCommit)
	mux.HandleFunc("POST /v1/agent/{node}/volume-export/{project}/{service}/{revision}/{index}", svc.handleVolumeExport)
	mux.HandleFunc("POST /v1/agent/{node}/volume-export-done/{project}/{service}/{revision}", svc.handleVolumeExportDone)

	mux.HandleFunc("GET /v1/services/{project}/{service}", svc.handleListServiceInstances)
	mux.HandleFunc("GET /v1/services/{project}", svc.handleListProjectServices)

	mux.HandleFunc("POST /v1/compose/plan", svc.handleComposePlan)
	mux.HandleFunc("POST /v1/compose/build", svc.refuseDuringShutdown(svc.handleComposeBuild))
	mux.HandleFunc("POST /v1/compose/deploy", svc.refuseDuringShutdown(svc.handleComposeDeploy))

	mux.HandleFunc("GET /v1/events", svc.handleListEvents)
	mux.HandleFunc("GET /v1/fs/dirs", svc.handleListDirs)
	mux.HandleFunc("GET /v1/fs/compose", svc.handleReadCompose)
	mux.HandleFunc("GET /v1/metrics", svc.handleMetrics)
	mux.HandleFunc("POST /v1/admin/join-token", svc.handleIssueJoinToken)
	mux.HandleFunc("POST /v1/admin/nodes/{id}/revoke", svc.handleRevokeAgent)
	mux.HandleFunc("DELETE /v1/admin/nodes/{id}", svc.handleDeleteNode)
	mux.HandleFunc("POST /v1/admin/nodes/{id}/cordon", svc.handleCordonNode)
	mux.HandleFunc("POST /v1/admin/nodes/{id}/uncordon", svc.handleUncordonNode)

	return logRequests(mux)
}

// NewAgentHandler exposes only bootstrap and authenticated agent endpoints
// on the LAN-facing TLS listener.
func NewAgentHandler(svc *Service) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/agent/join", svc.handleAgentJoin)
	mux.Handle("POST /v1/nodes", svc.joinManager.authenticateAgent(http.HandlerFunc(svc.handleRegisterNode)))
	mux.Handle("POST /v1/nodes/{id}/heartbeat", svc.joinManager.authenticateAgent(http.HandlerFunc(svc.handleHeartbeat)))
	mux.Handle("GET /v1/agent/{node}/assignments", svc.joinManager.authenticateAgent(http.HandlerFunc(svc.handleAssignments)))
	mux.Handle("GET /v1/agent/{node}/build-context/{project}/{service}/{revision}", svc.joinManager.authenticateAgent(http.HandlerFunc(svc.handleBuildContext)))
	mux.Handle("GET /v1/agent/{node}/build-ssh/{project}/{service}/{revision}", svc.joinManager.authenticateAgent(http.HandlerFunc(svc.handleBuildSSH)))
	mux.Handle("GET /v1/agent/{node}/volume-context/{project}/{service}/{revision}/{index}", svc.joinManager.authenticateAgent(http.HandlerFunc(svc.handleVolumeContext)))
	mux.Handle("GET /v1/agent/{node}/volume-seed/{project}/{service}/{revision}/{index}", svc.joinManager.authenticateAgent(http.HandlerFunc(svc.handleVolumeSeed)))
	mux.Handle("POST /v1/agent/{node}/volume-export/{project}/{service}/{revision}/{index}", svc.joinManager.authenticateAgent(http.HandlerFunc(svc.handleVolumeExport)))
	mux.Handle("POST /v1/agent/{node}/volume-export-done/{project}/{service}/{revision}", svc.joinManager.authenticateAgent(http.HandlerFunc(svc.handleVolumeExportDone)))
	mux.Handle("POST /v1/agent/status", svc.joinManager.authenticateAgent(http.HandlerFunc(svc.handleReportStatus)))
	mux.Handle("GET /v1/agent/{node}/log-requests", svc.joinManager.authenticateAgent(http.HandlerFunc(svc.handleTakeLiveLogRequests)))
	mux.Handle("POST /v1/agent/{node}/log-response", svc.joinManager.authenticateAgent(http.HandlerFunc(svc.handleDeliverLiveLogs)))
	mux.Handle("GET /v1/agent/{node}/control", svc.joinManager.authenticateAgent(http.HandlerFunc(svc.handleAgentControl)))
	mux.Handle("POST /v1/agent/{node}/shutdown-done", svc.joinManager.authenticateAgent(http.HandlerFunc(svc.handleShutdownDone)))
	mux.Handle("POST /v1/agent/{node}/images-removed", svc.joinManager.authenticateAgent(http.HandlerFunc(svc.handleImagesRemoved)))
	mux.Handle("GET /v1/agent/{node}/tunnel-requests", svc.joinManager.authenticateAgent(http.HandlerFunc(svc.handleTunnelRequests)))
	mux.Handle("POST /v1/agent/{node}/tunnel/{id}", svc.joinManager.authenticateAgent(http.HandlerFunc(svc.handleTunnelAttach)))
	mux.Handle("GET /v1/agent/{node}/image-load/{id}", svc.joinManager.authenticateAgent(http.HandlerFunc(svc.handleImageLoad)))
	mux.Handle("POST /v1/agent/{node}/image-loaded", svc.joinManager.authenticateAgent(http.HandlerFunc(svc.handleImageLoaded)))
	mux.Handle("POST /v1/agent/{node}/volumes-removed", svc.joinManager.authenticateAgent(http.HandlerFunc(svc.handleVolumesRemoved)))
	mux.Handle("POST /v1/agent/{node}/rename-commit", svc.joinManager.authenticateAgent(http.HandlerFunc(svc.handleRenameCommit)))
	mux.Handle("POST /v1/nodes/{id}/pause", svc.joinManager.authenticateAgent(http.HandlerFunc(svc.handlePauseNode)))
	mux.Handle("GET /v1/services/{project}/{service}", svc.joinManager.authenticateAgent(http.HandlerFunc(svc.handleListServiceInstances)))
	mux.Handle("GET /v1/services/{project}", svc.joinManager.authenticateAgent(http.HandlerFunc(svc.handleListProjectServices)))
	return logRequests(mux)
}

func (svc *Service) handleAgentJoin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token  string `json:"token"`
		NodeID string `json:"node_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	// Refuse before the token is spent, so a full cluster can be joined
	// later with the same token once there is room.
	if err := svc.checkNewNode(r.Context(), req.NodeID); err != nil {
		if !writeLimitError(w, err) {
			writeError(w, http.StatusInternalServerError, err)
		}
		return
	}
	credential, err := svc.joinManager.Redeem(r.Context(), req.Token, req.NodeID)
	if err != nil {
		writeError(w, http.StatusUnauthorized, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"node_id": req.NodeID, "credential": credential})
}

func (svc *Service) handleIssueJoinToken(w http.ResponseWriter, r *http.Request) {
	if svc.joinManager == nil {
		writeError(w, http.StatusServiceUnavailable, fmt.Errorf("agent join is not configured"))
		return
	}
	bundle, err := svc.joinManager.Issue(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusCreated, bundle)
}

func (svc *Service) handleRevokeAgent(w http.ResponseWriter, r *http.Request) {
	if svc.joinManager == nil {
		writeError(w, http.StatusServiceUnavailable, fmt.Errorf("agent join is not configured"))
		return
	}
	if err := svc.joinManager.Revoke(r.Context(), r.PathValue("id")); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "revoked"})
}

func (svc *Service) handleDeleteNode(w http.ResponseWriter, r *http.Request) {
	force := r.URL.Query().Get("force") == "true"
	err := svc.DeleteNode(r.Context(), r.PathValue("id"), force)
	if errors.Is(err, ErrNodeHasActiveWorkloads) {
		writeError(w, http.StatusConflict, err)
		return
	}
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (svc *Service) handleCordonNode(w http.ResponseWriter, r *http.Request) {
	if err := svc.CordonNode(r.Context(), r.PathValue("id")); err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "cordoned"})
}

func (svc *Service) handleUncordonNode(w http.ResponseWriter, r *http.Request) {
	if err := svc.UncordonNode(r.Context(), r.PathValue("id")); err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "uncordoned"})
}

func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r)
		log.Printf("%s %s", r.Method, r.URL.Path)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

type registerNodeRequest struct {
	ID           string            `json:"id"`
	Address      string            `json:"address"`
	Architecture string            `json:"architecture"`
	Labels       map[string]string `json:"labels"`
	Capabilities map[string]bool   `json:"capabilities"`
	CPUMillis    int64             `json:"cpu_millis"`
	MemoryBytes  int64             `json:"memory_bytes"`
	GPUs         []model.GPU       `json:"gpus"`
	Thermal      model.Thermal     `json:"thermal"`
	CachedImages []string          `json:"cached_images"`
	BusyPorts    map[int]string    `json:"busy_ports"`
}

func (svc *Service) handleRegisterNode(w http.ResponseWriter, r *http.Request) {
	var req registerNodeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if nodeID := authenticatedNode(r); nodeID != "" && nodeID != req.ID {
		writeError(w, http.StatusForbidden, fmt.Errorf("credential is not authorized for node %q", req.ID))
		return
	}
	n := model.Node{
		ID:           req.ID,
		Address:      req.Address,
		Architecture: req.Architecture,
		Labels:       req.Labels,
		Capabilities: req.Capabilities,
		Allocatable:  model.Resources{CPUMillis: req.CPUMillis, MemoryBytes: req.MemoryBytes},
		GPUs:         req.GPUs,
		Thermal:      req.Thermal,
		CachedImages: req.CachedImages,
	}
	svc.recordBusyPorts(n.ID, req.BusyPorts)
	if err := svc.RegisterNode(r.Context(), n); err != nil {
		if writeLimitError(w, err) {
			return
		}
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, n)
}

type heartbeatRequest struct {
	Thermal         model.Thermal    `json:"thermal"`
	CachedImages    []string         `json:"cached_images"`
	ContainerMemory map[string]int64 `json:"container_memory"`
	BusyPorts       map[int]string   `json:"busy_ports"`
	// GapSeconds is how long this agent went without running its loop just
	// before this heartbeat: the machine slept, or the agent stalled.
	GapSeconds int `json:"gap_seconds"`
}

func (svc *Service) handleHeartbeat(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req heartbeatRequest
	_ = json.NewDecoder(r.Body).Decode(&req) // telemetry is optional; a bare heartbeat still counts

	if err := svc.Heartbeat(r.Context(), id, req.Thermal, req.CachedImages); err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	if req.GapSeconds >= 30 {
		svc.store.RecordNodeEvent(r.Context(), id, "node_resumed", fmt.Sprintf("back after %s without running (the machine probably slept; its services were left in place)", (time.Duration(req.GapSeconds)*time.Second).Round(time.Second)))
	}
	if err := svc.recoverUnreachable(r.Context(), id); err != nil {
		log.Printf("recover workloads on %s: %v", id, err)
	}
	if authenticated := authenticatedNode(r); authenticated == "" || authenticated == id {
		svc.recordMemory(id, req.ContainerMemory)
		svc.recordBusyPorts(id, req.BusyPorts)
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (svc *Service) handleListNodes(w http.ResponseWriter, r *http.Request) {
	nodes, err := svc.ListNodes(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, nodes)
}

type submitRequest struct {
	Project             string               `json:"project"`
	Service             string               `json:"service"`
	Revision            string               `json:"revision"`
	Image               string               `json:"image"`
	Command             []string             `json:"command"`
	Env                 map[string]string    `json:"env"`
	CPUMillis           int64                `json:"cpu_millis"`
	MemoryBytes         int64                `json:"memory_bytes"`
	Architecture        string               `json:"architecture"`
	HostPorts           []int                `json:"host_ports"`
	ContainerPorts      []int                `json:"container_ports"`
	StorageClass        string               `json:"storage_class"`
	StoragePinnedNodeID string               `json:"storage_pinned_node_id"`
	Volumes             []model.VolumeMount  `json:"volumes"`
	DependsOn           []string             `json:"depends_on"`
	GPU                 model.GPURequirement `json:"gpu"`
}

func (svc *Service) handleSubmit(w http.ResponseWriter, r *http.Request) {
	var req submitRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	storageClass := model.Ephemeral
	if req.StorageClass != "" {
		storageClass = model.StorageClass(req.StorageClass)
	}
	wl := model.Workload{
		Project:  req.Project,
		Service:  req.Service,
		Revision: req.Revision,
		Image:    req.Image,
		Command:  req.Command,
		Env:      req.Env,
		Resources: model.Resources{
			CPUMillis:   req.CPUMillis,
			MemoryBytes: req.MemoryBytes,
		},
		Constraints: model.Constraints{
			Architecture: req.Architecture,
			HostPorts:    req.HostPorts,
			GPU:          req.GPU,
		},
		ContainerPorts: req.ContainerPorts,
		Storage: model.StoragePolicy{
			Class:        storageClass,
			PinnedNodeID: req.StoragePinnedNodeID,
		},
		Volumes:      req.Volumes,
		DesiredState: model.DesiredRunning,
		DependsOn:    req.DependsOn,
	}

	release, err := svc.admitProject(r.Context(), wl.Project)
	if err != nil {
		if !writeLimitError(w, err) {
			writeError(w, http.StatusInternalServerError, err)
		}
		return
	}
	defer release()
	result, err := svc.Submit(r.Context(), wl, false)
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":    err.Error(),
			"decision": result.Decision,
		})
		return
	}
	writeJSON(w, http.StatusCreated, result)
}

func (svc *Service) handleListWorkloads(w http.ResponseWriter, r *http.Request) {
	workloads, err := svc.ListWorkloads(r.Context(), r.URL.Query().Get("project"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	svc.withMemory(workloads)
	writeJSON(w, http.StatusOK, workloads)
}

func (svc *Service) handleListProjects(w http.ResponseWriter, r *http.Request) {
	projects, err := svc.ListProjects(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, projects)
}

func (svc *Service) handleGetWorkload(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	rec, err := svc.GetWorkload(r.Context(), key)
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	one := []store.WorkloadRecord{*rec}
	svc.withMemory(one)
	writeJSON(w, http.StatusOK, one[0])
}

func (svc *Service) handleAssignments(w http.ResponseWriter, r *http.Request) {
	nodeID := r.PathValue("node")
	if authenticated := authenticatedNode(r); authenticated != "" && authenticated != nodeID {
		writeError(w, http.StatusForbidden, fmt.Errorf("credential is not authorized for node %q", nodeID))
		return
	}
	recs, err := svc.AssignedWorkloads(r.Context(), nodeID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, recs)
}

// handleBuildContext serves a stashed build-context tarball to the agent
// that actually needs it — the transport half of registry-optional builds'
// multi-machine case (resolveBuilds stashes the bytes at deploy time). The
// requesting node must be both the authenticated credential's own node and
// the workload's actual assigned node, so one node can never fetch
// another's build context.
func (svc *Service) handleBuildContext(w http.ResponseWriter, r *http.Request) {
	nodeID := r.PathValue("node")
	if authenticated := authenticatedNode(r); authenticated != "" && authenticated != nodeID {
		writeError(w, http.StatusForbidden, fmt.Errorf("credential is not authorized for node %q", nodeID))
		return
	}
	key := strings.Join([]string{r.PathValue("project"), r.PathValue("service"), r.PathValue("revision")}, "/")
	rec, err := svc.GetWorkload(r.Context(), key)
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	if rec.NodeID != nodeID {
		writeError(w, http.StatusForbidden, fmt.Errorf("workload %q is not assigned to node %q", key, nodeID))
		return
	}
	f, ok := svc.OpenBuildContext(key)
	if !ok {
		writeError(w, http.StatusNotFound, fmt.Errorf("no stashed build context for %q", key))
		return
	}
	serveTarball(w, r, f)
}

// handleBuildSSH serves a build's BuildKit SSH keys (ID -> key) to the
// node assigned that workload, with the same ownership check as
// handleBuildContext.
func (svc *Service) handleBuildSSH(w http.ResponseWriter, r *http.Request) {
	nodeID := r.PathValue("node")
	if authenticated := authenticatedNode(r); authenticated != "" && authenticated != nodeID {
		writeError(w, http.StatusForbidden, fmt.Errorf("credential is not authorized for node %q", nodeID))
		return
	}
	key := strings.Join([]string{r.PathValue("project"), r.PathValue("service"), r.PathValue("revision")}, "/")
	rec, err := svc.GetWorkload(r.Context(), key)
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	if rec.NodeID != nodeID {
		writeError(w, http.StatusForbidden, fmt.Errorf("workload %q is not assigned to node %q", key, nodeID))
		return
	}
	keys, ok := svc.FetchBuildSSH(key)
	if !ok {
		writeError(w, http.StatusNotFound, fmt.Errorf("no stashed build SSH keys for %q; redeploy so the control plane can load them", key))
		return
	}
	out := make(map[string]string, len(keys))
	for id, k := range keys {
		out[id] = string(k)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

// handleVolumeContext serves a stashed directory bind-mount snapshot to
// the agent that needs it — the transport half of a directory bind mount
// not explicitly pinned to the control-plane host (resolveVolumeSnapshots
// stashes the bytes at deploy time). Same node/workload-ownership check
// as handleBuildContext; index picks which of the workload's volumes.
func (svc *Service) handleVolumeContext(w http.ResponseWriter, r *http.Request) {
	nodeID := r.PathValue("node")
	if authenticated := authenticatedNode(r); authenticated != "" && authenticated != nodeID {
		writeError(w, http.StatusForbidden, fmt.Errorf("credential is not authorized for node %q", nodeID))
		return
	}
	key := strings.Join([]string{r.PathValue("project"), r.PathValue("service"), r.PathValue("revision")}, "/")
	rec, err := svc.GetWorkload(r.Context(), key)
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	if rec.NodeID != nodeID {
		writeError(w, http.StatusForbidden, fmt.Errorf("workload %q is not assigned to node %q", key, nodeID))
		return
	}
	snapshotKey := key + ":" + r.PathValue("index")
	f, ok := svc.OpenVolumeSnapshot(snapshotKey)
	if !ok {
		writeError(w, http.StatusNotFound, fmt.Errorf("no stashed volume snapshot for %q", snapshotKey))
		return
	}
	serveTarball(w, r, f)
}

// handleVolumeSeed serves a stashed one-time managed-volume seed to the
// agent that needs it — the transport half of resolveVolumeSeeds. Same
// node/workload-ownership check as handleVolumeContext; the key namespace
// ("...:seed:N") is distinct so it can never collide with an always-fresh
// RemoteDirKey snapshot of the same volume.
func (svc *Service) handleVolumeSeed(w http.ResponseWriter, r *http.Request) {
	nodeID := r.PathValue("node")
	if authenticated := authenticatedNode(r); authenticated != "" && authenticated != nodeID {
		writeError(w, http.StatusForbidden, fmt.Errorf("credential is not authorized for node %q", nodeID))
		return
	}
	key := strings.Join([]string{r.PathValue("project"), r.PathValue("service"), r.PathValue("revision")}, "/")
	rec, err := svc.GetWorkload(r.Context(), key)
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	if rec.NodeID != nodeID {
		writeError(w, http.StatusForbidden, fmt.Errorf("workload %q is not assigned to node %q", key, nodeID))
		return
	}
	seedKey := key + ":seed:" + r.PathValue("index")
	f, ok := svc.OpenVolumeSnapshot(seedKey)
	if !ok {
		writeError(w, http.StatusNotFound, fmt.Errorf("no stashed volume seed for %q", seedKey))
		return
	}
	serveTarball(w, r, f)
}

type reportStatusRequest struct {
	Key         string       `json:"key"`
	Status      model.Status `json:"status"`
	Reason      string       `json:"reason"`
	ContainerID string       `json:"container_id"`
	Logs        string       `json:"logs,omitempty"`
}

func (svc *Service) handleListServiceInstances(w http.ResponseWriter, r *http.Request) {
	instances, err := svc.ListServiceInstances(r.Context(), r.PathValue("project"), r.PathValue("service"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, instances)
}

func (svc *Service) handleListProjectServices(w http.ResponseWriter, r *http.Request) {
	var instances []model.ServiceInstance
	var err error
	if r.URL.Query().Get("failed") == "1" {
		// For an agent gating on service_completed_successfully, which has
		// to tell a failed job from one that is not placed yet.
		instances, err = svc.store.ListProjectServiceTargetsWithFailed(r.Context(), r.PathValue("project"))
	} else {
		instances, err = svc.ListProjectServices(r.Context(), r.PathValue("project"))
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, instances)
}

type composeRequest struct {
	Project     string `json:"project"`
	WorkingDir  string `json:"working_dir"`
	Yaml        string `json:"yaml"`
	NoCache     bool   `json:"no_cache"`
	OnlyService string `json:"only_service"`
	// PinHost, when non-nil (including an empty, non-null list), pins the
	// named services to this control-plane host — see
	// compose.MergePinOverride/ApplyPinOverride. Omitted/null, combined
	// with an empty PinNodes, means "no override".
	PinHost *[]string `json:"pin_host"`
	// PinNodes pins each named service to an explicit node ID — e.g.
	// {"192-168-1-3": ["metaapi"]} to pin metaapi to that worker node
	// specifically, rather than the control-plane host.
	PinNodes map[string][]string `json:"pin_nodes"`
	// Unpin lists services of a chatty group to leave off the control-plane
	// host: by default a group (the Kafka family, or `x-haco-group`) is pinned
	// there together, unless pin_host is given.
	Unpin []string `json:"unpin"`
	// KeepRunning: see DeployOptions.KeepRunning.
	KeepRunning []string `json:"keep_running"`
	// Fresh skips reusing any currently-unpinned service's existing stored
	// pin — see DeployOptions.Fresh. For /v1/compose/plan, it previews
	// exactly what /v1/compose/deploy --fresh would actually do, instead
	// of showing the existing-pin reuse a plain deploy would use.
	Fresh bool `json:"fresh"`
	// Force lists services whose pin_nodes placement must be used even on
	// a node the scheduler rejects; the rejection becomes a warning.
	Force []string `json:"force"`
}

func (svc *Service) handleComposePlan(w http.ResponseWriter, r *http.Request) {
	var req composeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	plan, decisions, err := svc.ComposePlan(r.Context(), req.Project, req.WorkingDir, []byte(req.Yaml), req.OnlyService, req.PinHost, req.PinNodes, req.Fresh, req.Force, req.Unpin)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	status := http.StatusOK
	if !plan.Valid() {
		status = http.StatusUnprocessableEntity
	}
	writeJSON(w, status, map[string]any{"plan": plan, "decisions": decisions})
}

func (svc *Service) handleComposeBuild(w http.ResponseWriter, r *http.Request) {
	var req composeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	plan, results, err := svc.ComposeBuild(r.Context(), req.Project, req.WorkingDir, []byte(req.Yaml), DeployOptions{NoCache: req.NoCache, OnlyService: req.OnlyService, PinHost: req.PinHost, PinNodes: req.PinNodes, Unpin: req.Unpin})
	if err != nil {
		status := http.StatusInternalServerError
		if plan != nil && !plan.Valid() {
			status = http.StatusUnprocessableEntity
		}
		writeJSON(w, status, map[string]any{"error": err.Error(), "plan": plan, "results": results})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"plan": plan, "results": results})
}

func (svc *Service) handleComposeDeploy(w http.ResponseWriter, r *http.Request) {
	var req composeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	plan, results, err := svc.ComposeDeploy(r.Context(), req.Project, req.WorkingDir, []byte(req.Yaml), DeployOptions{NoCache: req.NoCache, OnlyService: req.OnlyService, PinHost: req.PinHost, PinNodes: req.PinNodes, Unpin: req.Unpin, Fresh: req.Fresh, Force: req.Force, KeepRunning: req.KeepRunning})
	if err != nil {
		if writeLimitError(w, err) {
			return
		}
		status := http.StatusInternalServerError
		if plan != nil && !plan.CanDeploy() {
			status = http.StatusUnprocessableEntity
		}
		writeJSON(w, status, map[string]any{"error": err.Error(), "plan": plan, "results": results})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"plan": plan, "results": results})
}

func (svc *Service) handleListEvents(w http.ResponseWriter, r *http.Request) {
	limit := 100
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	events, err := svc.ListEvents(r.Context(), limit, r.URL.Query().Get("project"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, events)
}

func (svc *Service) handleMetrics(w http.ResponseWriter, r *http.Request) {
	m, err := svc.Metrics(r.Context(), r.URL.Query().Get("project"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, m)
}

func (svc *Service) handleReportStatus(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 512*1024)
	var req reportStatusRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if len(req.Logs) > 72*1024 {
		writeError(w, http.StatusRequestEntityTooLarge, fmt.Errorf("container logs exceed the 72 KiB limit"))
		return
	}
	if req.Logs != "" && req.Status != model.StatusFailed && req.Status != model.StatusCompleted {
		writeError(w, http.StatusBadRequest, fmt.Errorf("container logs may only accompany failed or completed status reports"))
		return
	}
	if nodeID := authenticatedNode(r); nodeID != "" {
		rec, err := svc.GetWorkload(r.Context(), req.Key)
		if err != nil || rec.NodeID != nodeID {
			writeError(w, http.StatusForbidden, fmt.Errorf("credential is not authorized for workload %q", req.Key))
			return
		}
	}
	if err := svc.ReportStatus(r.Context(), req.Key, req.Status, req.Reason, req.ContainerID); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if req.Logs != "" {
		if err := svc.ReportWorkloadLogs(r.Context(), req.Key, req.Logs); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (svc *Service) handleGetWorkloadLogs(w http.ResponseWriter, r *http.Request) {
	key := strings.Join([]string{r.PathValue("project"), r.PathValue("service"), r.PathValue("revision")}, "/")
	var liveErr error
	if r.URL.Query().Get("live") != "0" {
		tail := 200
		if v, err := strconv.Atoi(r.URL.Query().Get("tail")); err == nil && v > 0 {
			tail = min(v, 5000)
		}
		live, err := svc.RequestLiveLogs(r.Context(), key, tail)
		if err == nil {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("X-Haco-Logs-Source", "live")
			_, _ = io.WriteString(w, live)
			return
		}
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, err)
			return
		}
		liveErr = err
	}
	logs, err := svc.GetWorkloadLogs(r.Context(), key)
	if errors.Is(err, store.ErrNotFound) {
		if liveErr != nil {
			writeError(w, http.StatusNotFound, fmt.Errorf("no logs for workload %q: %v; and nothing was captured at a failure either", key, liveErr))
			return
		}
		writeError(w, http.StatusNotFound, fmt.Errorf("no container logs found for workload %q", key))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Haco-Logs-Source", "captured")
	if liveErr != nil {
		w.Header().Set("X-Haco-Live-Error", strings.ReplaceAll(liveErr.Error(), "\n", " "))
	}
	_, _ = io.WriteString(w, logs)
}

func (svc *Service) handleStopWorkload(w http.ResponseWriter, r *http.Request) {
	key := strings.Join([]string{r.PathValue("project"), r.PathValue("service"), r.PathValue("revision")}, "/")
	err := svc.StopWorkload(r.Context(), key)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, err)
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "stopped"})
}

func (svc *Service) handleDeleteWorkload(w http.ResponseWriter, r *http.Request) {
	key := strings.Join([]string{r.PathValue("project"), r.PathValue("service"), r.PathValue("revision")}, "/")
	err := svc.DeleteWorkload(r.Context(), key)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, err)
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (svc *Service) handleDeleteWorkloads(w http.ResponseWriter, r *http.Request) {
	n, err := svc.DeleteWorkloads(r.Context(), r.URL.Query().Get("project"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "deleted", "count": n})
}

// serveTarball streams a stashed tarball file to an agent, then closes it.
func serveTarball(w http.ResponseWriter, r *http.Request, f *os.File) {
	defer f.Close()
	w.Header().Set("Content-Type", "application/x-tar")
	if st, err := f.Stat(); err == nil {
		http.ServeContent(w, r, "", st.ModTime(), f)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
}
