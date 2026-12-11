package controlplane

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/abhishek/hardware-aware-container-orchestrator/model"
	"github.com/abhishek/hardware-aware-container-orchestrator/store"
)

// mysqlOn is a MySQL service whose one volume was seeded at deploy time from
// a docker volume on the host: its record still names the deploy-time seed.
func mysqlOn(node string) store.WorkloadRecord {
	rec := record("hacotest", "mysql", node, model.StatusReady)
	rec.Storage = model.StoragePolicy{Class: model.NodeLocalPersistent, PinnedNodeID: node}
	rec.Volumes = []model.VolumeMount{{ContainerPath: "/var/lib/mysql", SeedDirKey: "hacotest/mysql/latest:seed:0"}}
	return rec
}

// fetchSeed is what the new node's agent does before it starts the service
// (agent.fetchVolumeSeeds): GET the seed of a volume that names one.
func fetchSeed(t *testing.T, svc *Service, node string, index int) (int, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/v1/agent/"+node+"/volume-seed/hacotest/mysql/latest/"+strconv.Itoa(index), nil)
	for k, v := range map[string]string{"node": node, "project": "hacotest", "service": "mysql", "revision": "latest", "index": strconv.Itoa(index)} {
		req.SetPathValue(k, v)
	}
	rr := httptest.NewRecorder()
	svc.handleVolumeSeed(rr, req)
	return rr.Code, rr.Body.String()
}

// TestMoveWithEmptyVolumeDoesNotPointTheNewNodeAtAGoneSeed is the failure
// seen moving hacotest/mysql between two Macs: the control plane had
// restarted since the deploy, so the deploy-time seed was no longer
// stashed, yet the moved record still named it. The new node, creating the
// volume for the first time, asked for it and failed with
// `no stashed volume seed for "hacotest/mysql/latest:seed:0"`.
func TestMoveWithEmptyVolumeDoesNotPointTheNewNodeAtAGoneSeed(t *testing.T) {
	svc, s := twoNodeService(t)
	ctx := context.Background()
	if err := s.CreateWorkload(ctx, mysqlOn("n1")); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.MoveWorkload(ctx, "hacotest/mysql/latest", "n2", false, true); err != nil {
		t.Fatal(err)
	}
	got, _ := svc.GetWorkload(ctx, "hacotest/mysql/latest")
	if got.NodeID != "n2" {
		t.Fatalf("mysql on %s, want n2", got.NodeID)
	}
	for i, v := range got.Volumes {
		if v.SeedDirKey == "" {
			continue
		}
		if code, body := fetchSeed(t, svc, "n2", i); code != http.StatusOK {
			t.Fatalf("n2 would fail to start mysql: seed %s answers %d: %s", v.SeedDirKey, code, body)
		}
	}
}

// fakeSourceAgent answers the copy request the way the old node's agent
// does: it picks the request up on its control poll, uploads each volume's
// tarball and reports which it sent.
func fakeSourceAgent(t *testing.T, svc *Service, h http.Handler, node string, tarball []byte, fail string) {
	t.Helper()
	go func() {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			for _, req := range svc.takeVolumeExports(node) {
				res := volumeExportResult{Error: fail}
				if fail == "" {
					for _, v := range req.Volumes {
						path := "/v1/agent/" + node + "/volume-export/" + req.Key + "/" + strconv.Itoa(v.Index)
						rr := httptest.NewRecorder()
						h.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, path, bytes.NewReader(tarball)))
						if rr.Code != http.StatusNoContent {
							res.Error = rr.Body.String()
							break
						}
						res.Exported = append(res.Exported, v.Index)
					}
				}
				body, _ := json.Marshal(res)
				rr := httptest.NewRecorder()
				h.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/v1/agent/"+node+"/volume-export-done/"+req.Key, bytes.NewReader(body)))
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
}

func TestMoveCarriesTheVolumeDataToTheNewNode(t *testing.T) {
	svc, s := twoNodeService(t)
	ctx := context.Background()
	if err := s.CreateWorkload(ctx, mysqlOn("n1")); err != nil {
		t.Fatal(err)
	}
	h := NewHandler(svc)
	fakeSourceAgent(t, svc, h, "n1", []byte("current mysql data"), "")

	res, err := svc.MoveWorkload(ctx, "hacotest/mysql/latest", "n2", false, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.From != "n1" || res.To != "n2" {
		t.Fatalf("moved %s -> %s, want n1 -> n2", res.From, res.To)
	}
	got, _ := svc.GetWorkload(ctx, "hacotest/mysql/latest")
	if got.NodeID != "n2" || got.Storage.PinnedNodeID != "n2" {
		t.Fatalf("mysql on %s with its volume pinned to %s, want both n2", got.NodeID, got.Storage.PinnedNodeID)
	}
	if got.Volumes[0].SeedDirKey != "hacotest/mysql/latest:seed:0" {
		t.Fatalf("seed = %q, want the copy hacotest/mysql/latest:seed:0", got.Volumes[0].SeedDirKey)
	}
	code, body := fetchSeed(t, svc, "n2", 0)
	if code != http.StatusOK || body != "current mysql data" {
		t.Fatalf("n2 fetches %d %q, want 200 with the data copied off n1", code, body)
	}
}

func TestMoveRefusesWhenTheOldNodeCannotHandOverItsData(t *testing.T) {
	svc, s := twoNodeService(t)
	ctx := context.Background()
	if err := s.CreateWorkload(ctx, mysqlOn("n1")); err != nil {
		t.Fatal(err)
	}
	off := model.Node{ID: "n1", Address: "10.0.0.1", Architecture: "arm64", Labels: map[string]string{}, Capabilities: map[string]bool{},
		Availability: model.Unavailable, HeartbeatAt: time.Now(), Allocatable: model.Resources{CPUMillis: 4000, MemoryBytes: 8 << 30}}
	if err := s.UpsertNode(ctx, off); err != nil {
		t.Fatal(err)
	}
	_, err := svc.MoveWorkload(ctx, "hacotest/mysql/latest", "n2", false, false)
	if !errors.Is(err, ErrMoveNeedsEmptyVolume) || !strings.Contains(err.Error(), "n1, which is unavailable") {
		t.Fatalf("err = %v, want ErrMoveNeedsEmptyVolume naming n1 as unavailable", err)
	}
	if got, _ := svc.GetWorkload(ctx, "hacotest/mysql/latest"); got.NodeID != "n1" {
		t.Fatalf("refused move must change nothing, mysql is on %s", got.NodeID)
	}
}

func TestMoveRefusesWhenTheCopyFails(t *testing.T) {
	svc, s := twoNodeService(t)
	ctx := context.Background()
	if err := s.CreateWorkload(ctx, mysqlOn("n1")); err != nil {
		t.Fatal(err)
	}
	fakeSourceAgent(t, svc, NewHandler(svc), "n1", nil, "disk read error")
	_, err := svc.MoveWorkload(ctx, "hacotest/mysql/latest", "n2", false, false)
	if !errors.Is(err, ErrNotMovable) || !strings.Contains(err.Error(), "disk read error") {
		t.Fatalf("err = %v, want ErrNotMovable with the agent's reason", err)
	}
	if got, _ := svc.GetWorkload(ctx, "hacotest/mysql/latest"); got.NodeID != "n1" {
		t.Fatalf("failed copy must leave mysql where it is, it is on %s", got.NodeID)
	}
}

func TestMoveRefusesWhenTheOldNodesAgentNeverAnswers(t *testing.T) {
	old := volumeExportPickupTimeout
	volumeExportPickupTimeout = 20 * time.Millisecond
	t.Cleanup(func() { volumeExportPickupTimeout = old })
	svc, s := twoNodeService(t)
	ctx := context.Background()
	if err := s.CreateWorkload(ctx, mysqlOn("n1")); err != nil {
		t.Fatal(err)
	}
	_, err := svc.MoveWorkload(ctx, "hacotest/mysql/latest", "n2", false, false)
	if !errors.Is(err, ErrNotMovable) || !strings.Contains(err.Error(), "did not answer") {
		t.Fatalf("err = %v, want ErrNotMovable saying the agent did not answer", err)
	}
	if got, _ := svc.GetWorkload(ctx, "hacotest/mysql/latest"); got.NodeID != "n1" {
		t.Fatalf("mysql must stay on n1, it is on %s", got.NodeID)
	}
}

func TestVolumeExportUploadNeedsAPendingRequest(t *testing.T) {
	svc, _ := twoNodeService(t)
	rr := httptest.NewRecorder()
	NewHandler(svc).ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/v1/agent/n1/volume-export/hacotest/mysql/latest/0", strings.NewReader("x")))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("unrequested upload answered %d, want 404", rr.Code)
	}
	if svc.HasVolumeSnapshot("hacotest/mysql/latest:seed:0") {
		t.Fatal("an unrequested upload must not be stashed")
	}
}
