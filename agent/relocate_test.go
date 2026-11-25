package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/abhishek/hardware-aware-container-orchestrator/beacon"
)

func tlsControlPlane(t *testing.T) (*httptest.Server, string, int) {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	t.Cleanup(srv.Close)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	p, _ := strconv.Atoi(port)
	return srv, certificatePin(srv.Certificate().Raw), p
}

func TestReachableChecksTheCertificateNotJustThePort(t *testing.T) {
	srv, pin, _ := tlsControlPlane(t)
	if !Reachable(t.Context(), srv.URL, pin) {
		t.Fatal("the matching control plane was not recognized")
	}
	if Reachable(t.Context(), srv.URL, strings.Repeat("0", 64)) {
		t.Fatal("a server with another certificate was accepted")
	}
	if Reachable(t.Context(), "https://127.0.0.1:1", pin) {
		t.Fatal("a closed port counted as reachable")
	}
}

func TestSubnetScanFindsOnlyTheMatchingCertificate(t *testing.T) {
	_, pin, port := tlsControlPlane(t)
	hosts := []string{"127.0.0.1"}
	if got := scanSubnets(t.Context(), hosts, port, pin); got != net.JoinHostPort("127.0.0.1", strconv.Itoa(port)) {
		t.Fatalf("scan found %q", got)
	}
	if got := scanSubnets(t.Context(), hosts, port, strings.Repeat("0", 64)); got != "" {
		t.Fatalf("scan accepted another cluster's control plane at %q", got)
	}
}

func TestSaveEndpointKeepsTheRestOfTheCredential(t *testing.T) {
	path := filepath.Join(t.TempDir(), "node.json")
	orig := credentialFile{NodeID: "n1", Credential: "secret", Endpoint: "https://10.0.0.11:8443", Fingerprint: strings.Repeat("ab", 32), DNSSuffix: "haco"}
	data, _ := json.Marshal(orig)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SaveEndpoint(path, "https://10.0.0.2:8443"); err != nil {
		t.Fatal(err)
	}
	var got credentialFile
	data, _ = os.ReadFile(path)
	_ = json.Unmarshal(data, &got)
	want := orig
	want.Endpoint = "https://10.0.0.2:8443"
	if got != want {
		t.Fatalf("saved %+v", got)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatalf("credential mode = %v", info.Mode().Perm())
	}
}

func TestOnlyUnansweredRequestsTriggerASearch(t *testing.T) {
	if Unreachable(&httpStatusError{code: 401}) {
		t.Fatal("a 401 is an answer (revoked credential), not a moved control plane")
	}
	if !Unreachable(errors.New("dial tcp 10.0.0.11:8443: connect: no route to host")) {
		t.Fatal("a dial failure should count")
	}
	if Unreachable(context.Canceled) || Unreachable(nil) {
		t.Fatal("cancel and nil are not unreachable")
	}

	var tr relocateTracker
	now := time.Now()
	dial := errors.New("i/o timeout")
	if tr.failed(dial, now) || tr.failed(dial, now) {
		t.Fatal("searched before three failures")
	}
	if !tr.failed(dial, now) {
		t.Fatal("did not search after three failures")
	}
	if tr.failed(dial, now.Add(10*time.Second)) {
		t.Fatal("searched again within a minute")
	}
	if !tr.failed(dial, now.Add(61*time.Second)) {
		t.Fatal("did not search again after a minute")
	}
	tr.ok()
	if tr.failed(&httpStatusError{code: 500}, now.Add(5*time.Minute)) {
		t.Fatal("an answered error started a search")
	}
}

// The whole path over the real network: a control plane that announces
// itself is found by fingerprint, and another cluster's is listed but not
// used. Skipped where multicast does not loop back.
func TestFindControlPlaneOverMDNS(t *testing.T) {
	_, pin, port := tlsControlPlane(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	mine := beacon.Record{HostID: "relocate-test", Fingerprint: pin, Addrs: []string{"127.0.0.1"}, Port: port}
	other := beacon.Record{HostID: "someone-else", Fingerprint: strings.Repeat("cd", 32), Addrs: []string{"127.0.0.1"}, Port: 1}
	errs := make(chan error, 2)
	go func() { errs <- beacon.Announce(ctx, func() beacon.Record { return mine }) }()
	go func() { errs <- beacon.Announce(ctx, func() beacon.Record { return other }) }()
	select {
	case err := <-errs:
		t.Skipf("cannot listen for mDNS here: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	if seen, err := beacon.Browse(ctx, time.Second); err != nil || len(seen) == 0 {
		t.Skipf("multicast does not loop back here (%v)", err)
	}
	loc := FindControlPlane(ctx, pin, "https://10.255.255.1:"+strconv.Itoa(port))
	if loc.URL != "https://127.0.0.1:"+strconv.Itoa(port) || loc.Via != "mdns" {
		t.Fatalf("located %+v", loc)
	}
	foundOther := false
	for _, r := range loc.Others {
		foundOther = foundOther || r.HostID == "someone-else"
	}
	if !foundOther {
		t.Fatalf("the other cluster's control plane was not reported: %+v", loc.Others)
	}
}
