package agent

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// Moving a service with a node-local volume to another node: the control
// plane asks this agent (the old node) for a copy of its volumes. The agent
// stops the container so the data is consistent on disk (a database flushes
// and closes its files), uploads each volume directory as a tarball, and
// reports back; the new node gets that copy as the volume's seed. See the
// control plane's volume_export.go for the other half.

// exportHoldTimeout is how long after a copy the agent keeps the service
// stopped while the move lands. Normally the workload is reassigned within a
// poll and its container removed here; if the move fails after the copy,
// the hold runs out and the service starts here again.
var exportHoldTimeout = 2 * time.Minute

type volumeExportRequest struct {
	Key     string              `json:"key"`
	Volumes []volumeExportMount `json:"volumes"`
}

type volumeExportMount struct {
	Index         int    `json:"index"`
	ContainerPath string `json:"container_path"`
}

type volumeExportResult struct {
	Exported []int  `json:"exported"`
	Error    string `json:"error,omitempty"`
}

// holdForExport keeps a workload from being (re)started here until until; a
// zero until holds it until released.
func (a *Agent) holdForExport(key string, until time.Time) {
	a.exportMu.Lock()
	defer a.exportMu.Unlock()
	if a.exportHolds == nil {
		a.exportHolds = map[string]time.Time{}
	}
	a.exportHolds[key] = until
}

func (a *Agent) releaseExportHold(key string) {
	a.exportMu.Lock()
	defer a.exportMu.Unlock()
	delete(a.exportHolds, key)
}

// heldForExport reports whether key must not be started here right now.
func (a *Agent) heldForExport(key string, now time.Time) bool {
	a.exportMu.Lock()
	defer a.exportMu.Unlock()
	until, ok := a.exportHolds[key]
	if !ok {
		return false
	}
	if !until.IsZero() && now.After(until) {
		delete(a.exportHolds, key)
		return false
	}
	return true
}

// dropExportHoldsExcept forgets the holds of workloads no longer assigned
// here: the move landed, so there is nothing left to hold.
func (a *Agent) dropExportHoldsExcept(assignedHere map[string]bool) {
	a.exportMu.Lock()
	defer a.exportMu.Unlock()
	for key, until := range a.exportHolds {
		if !assignedHere[key] && !until.IsZero() {
			delete(a.exportHolds, key)
		}
	}
}

// exportWorkloadVolumes stops the workload, uploads its volumes and reports
// the result to the control plane.
func (a *Agent) exportWorkloadVolumes(ctx context.Context, req volumeExportRequest) {
	a.holdForExport(req.Key, time.Time{})
	// Wait for a start already in flight to finish, so it can't start the
	// container again behind the copy.
	l := a.locks.get(req.Key)
	l.Lock()
	var res volumeExportResult
	err := a.stopForExport(ctx, req.Key)
	if err == nil {
		res.Exported, err = a.uploadVolumes(ctx, req)
	}
	l.Unlock()
	if err != nil {
		res.Error = err.Error()
		res.Exported = nil
		a.releaseExportHold(req.Key) // it stays here: start it again
		log.Printf("copy volumes of %s for a move failed: %v", req.Key, err)
	} else {
		a.holdForExport(req.Key, time.Now().Add(exportHoldTimeout))
		log.Printf("copied %d volume(s) of %s to the control plane for a move", len(res.Exported), req.Key)
	}
	if err := a.post(ctx, "/v1/agent/"+a.cfg.NodeID+"/volume-export-done/"+req.Key, res, nil); err != nil {
		log.Printf("report volume copy of %s: %v", req.Key, err)
	}
}

// stopForExport stops the workload's container, if it runs, so its files
// are consistent while they are copied.
func (a *Agent) stopForExport(ctx context.Context, key string) error {
	managed, err := a.docker.ManagedContainers(ctx)
	if err != nil {
		return err
	}
	for _, c := range managed {
		if c.WorkloadKey == key && c.Running {
			if err := a.docker.StopContainer(ctx, c.ContainerID); err != nil {
				return fmt.Errorf("stop %s: %w", key, err)
			}
		}
	}
	return nil
}

// uploadVolumes streams each requested volume directory to the control
// plane as a tarball, and returns the indexes it uploaded. A volume with no
// directory here (never created) is skipped: the new node starts it empty,
// the same as it would have started here.
func (a *Agent) uploadVolumes(ctx context.Context, req volumeExportRequest) ([]int, error) {
	exported := []int{}
	for _, v := range req.Volumes {
		dir := a.docker.VolumeHostPath(req.Key, v.ContainerPath)
		info, err := os.Stat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("volume %s: %s is not a directory", v.ContainerPath, dir)
		}
		pr, pw := io.Pipe()
		go func() { pw.CloseWithError(writeDirTar(dir, pw)) }()
		path := "/v1/agent/" + a.cfg.NodeID + "/volume-export/" + req.Key + "/" + strconv.Itoa(v.Index)
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, a.cfg.ControlPlaneURL+path, pr)
		if err != nil {
			pr.Close()
			return nil, err
		}
		httpReq.Header.Set("Content-Type", "application/x-tar")
		resp, err := a.doStream(httpReq)
		pr.CloseWithError(errors.New("upload ended")) // stop the writer if the upload stopped early
		if err != nil {
			return nil, fmt.Errorf("upload volume %s: %w", v.ContainerPath, err)
		}
		if resp.StatusCode >= 300 {
			msg := errorBody(resp)
			resp.Body.Close()
			return nil, fmt.Errorf("upload volume %s: control plane returned %s: %s", v.ContainerPath, resp.Status, msg)
		}
		resp.Body.Close()
		exported = append(exported, v.Index)
	}
	return exported, nil
}

// writeDirTar writes dir's directories and regular files to w as a tar
// stream, without holding it in memory (a database volume can be many GB).
// Other entries (a server's socket file, symlinks) are left out: ExtractTar
// only recreates directories and regular files.
func writeDirTar(dir string, w io.Writer) error {
	tw := tar.NewWriter(w)
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return tw.WriteHeader(&tar.Header{Name: rel + "/", Typeflag: tar.TypeDir, Mode: int64(info.Mode().Perm()), ModTime: info.ModTime()})
		case info.Mode().IsRegular():
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			defer f.Close()
			hdr := &tar.Header{Name: rel, Typeflag: tar.TypeReg, Mode: int64(info.Mode().Perm()), Size: info.Size(), ModTime: info.ModTime()}
			if err := tw.WriteHeader(hdr); err != nil {
				return err
			}
			_, err = io.CopyN(tw, f, info.Size())
			return err
		default:
			return nil
		}
	})
	if err != nil {
		return err
	}
	return tw.Close()
}
