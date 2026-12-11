package agent

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestUploadVolumesSendsWhatTheNewNodeUnpacks: the tarball the old node
// uploads for a move, unpacked the way the new node unpacks a seed
// (ExtractTar), gives back the volume's files and directories, empty ones
// included. A volume never created here is skipped, not an error.
func TestUploadVolumesSendsWhatTheNewNodeUnpacks(t *testing.T) {
	uploads := map[string][]byte{}
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		uploads[r.Method+" "+r.URL.Path] = body
		return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(bytes.NewReader(nil)), Request: r}, nil
	})
	a := &Agent{
		cfg:    Config{NodeID: "old", ControlPlaneURL: "https://controlplane"},
		docker: &Docker{nodeID: "old", dataDir: t.TempDir()},
		http:   &http.Client{Transport: transport},
	}
	key := "hacotest/mysql/latest"
	dir := a.docker.VolumeHostPath(key, "/var/lib/mysql")
	for name, content := range map[string]string{"ibdata1": "rows", "hacotest/users.ibd": "alice,bob"} {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o640); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "#innodb_temp"), 0o750); err != nil {
		t.Fatal(err)
	}

	exported, err := a.uploadVolumes(context.Background(), volumeExportRequest{Key: key, Volumes: []volumeExportMount{
		{Index: 0, ContainerPath: "/var/lib/mysql"},
		{Index: 1, ContainerPath: "/var/log/mysql"}, // never created on this node
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(exported) != 1 || exported[0] != 0 {
		t.Fatalf("exported = %v, want [0]", exported)
	}
	tarball, ok := uploads["POST /v1/agent/old/volume-export/hacotest/mysql/latest/0"]
	if !ok || len(uploads) != 1 {
		t.Fatalf("uploads = %v, want one POST of volume 0", keys(uploads))
	}

	dst := filepath.Join(t.TempDir(), "new-node-volume")
	if err := ExtractTar(dst, bytes.NewReader(tarball)); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"ibdata1": "rows", "hacotest/users.ibd": "alice,bob"} {
		got, err := os.ReadFile(filepath.Join(dst, name))
		if err != nil || string(got) != want {
			t.Fatalf("%s = %q, %v; want %q", name, got, err, want)
		}
	}
	if info, err := os.Stat(filepath.Join(dst, "#innodb_temp")); err != nil || !info.IsDir() {
		t.Fatalf("empty directory #innodb_temp not carried over: %v", err)
	}
}

func TestExportHoldKeepsTheServiceStoppedUntilTheMoveLandsOrTimesOut(t *testing.T) {
	a := &Agent{}
	key := "hacotest/mysql/latest"
	now := time.Now()

	a.holdForExport(key, time.Time{}) // copying
	if !a.heldForExport(key, now.Add(time.Hour)) {
		t.Fatal("a copy in progress must hold the service however long it takes")
	}
	a.dropExportHoldsExcept(map[string]bool{})
	if !a.heldForExport(key, now) {
		t.Fatal("a copy in progress must survive the reassignment check")
	}

	a.holdForExport(key, now.Add(exportHoldTimeout)) // copied, waiting for the move
	if !a.heldForExport(key, now.Add(time.Second)) {
		t.Fatal("after the copy, the service must stay stopped while the move lands")
	}
	if a.heldForExport(key, now.Add(exportHoldTimeout+time.Second)) {
		t.Fatal("a move that never landed must let the service start here again")
	}

	a.holdForExport(key, now.Add(exportHoldTimeout))
	a.dropExportHoldsExcept(map[string]bool{}) // moved away: no longer assigned here
	if a.heldForExport(key, now) {
		t.Fatal("hold must be dropped once the workload is no longer assigned here")
	}
}

func keys(m map[string][]byte) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
