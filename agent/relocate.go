package agent

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/abhishek/hardware-aware-container-orchestrator/beacon"
)

// Finding the control plane again after its address changed (roadmap
// 14.7). The credential saved at join time holds the control plane's
// address and the fingerprint of its TLS certificate. The certificate is
// kept on disk and survives an IP change, so the fingerprint identifies the
// control plane wherever it now is: the agent asks the network (mDNS), then
// scans its own subnet, and only accepts an address whose TLS handshake
// presents that same certificate. A different haco control plane on the
// same network never matches, so a node is never moved to another cluster.

// httpStatusError is a reply the control plane did send, as opposed to one
// that never arrived.
type httpStatusError struct {
	method, path string
	code         int
}

func (e *httpStatusError) Error() string {
	return fmt.Sprintf("%s %s: status %d", e.method, e.path, e.code)
}

// Unreachable reports whether err means the control plane could not be
// reached at all (not that it answered with an error, such as a revoked
// credential).
func Unreachable(err error) bool {
	var status *httpStatusError
	return err != nil && !errors.As(err, &status) && !errors.Is(err, context.Canceled)
}

// Reachable reports whether a TLS handshake with endpoint presents the
// pinned certificate.
func Reachable(ctx context.Context, endpoint, fingerprint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" {
		return false
	}
	return probe(ctx, u.Host, fingerprint, 2*time.Second)
}

func probe(ctx context.Context, hostport, fingerprint string, timeout time.Duration) bool {
	d := tls.Dialer{
		NetDialer: &net.Dialer{Timeout: timeout},
		Config: &tls.Config{
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: true, // the pin below is the whole check
			VerifyConnection:   func(cs tls.ConnectionState) error { return verifyPinnedCertificate(cs, fingerprint) },
		},
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, err := d.DialContext(ctx, "tcp", hostport)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// Located is what FindControlPlane learned.
type Located struct {
	// URL is where the matching control plane answers now; "" if not found.
	URL string
	// Via says how: "mdns" or "subnet scan".
	Via string
	// Others are different haco control planes seen on the network. They
	// are never used; they are listed so the operator can tell a wrong
	// network from a control plane that is simply off.
	Others []beacon.Record
}

// FindControlPlane looks for the control plane holding the certificate
// with fingerprint. current is the saved endpoint; its port is the one
// scanned for when mDNS finds nothing.
func FindControlPlane(ctx context.Context, fingerprint, current string) Located {
	var out Located
	if records, err := beacon.Browse(ctx, 2*time.Second); err == nil {
		var mine []beacon.Record
		for _, r := range records {
			if r.Fingerprint == fingerprint {
				mine = append(mine, r)
			} else {
				out.Others = append(out.Others, r)
			}
		}
		for _, r := range mine {
			for _, candidate := range r.URLs() {
				if Reachable(ctx, candidate, fingerprint) {
					out.URL, out.Via = candidate, "mdns"
					return out
				}
			}
		}
	}
	port := 8443
	if u, err := url.Parse(current); err == nil && u.Port() != "" {
		port, _ = strconv.Atoi(u.Port())
	}
	if hostport := scanSubnets(ctx, localSubnetHosts(), port, fingerprint); hostport != "" {
		out.URL, out.Via = "https://"+hostport, "subnet scan"
	}
	return out
}

// localSubnetHosts lists the other addresses of each private IPv4 /24 this
// machine is on (a wider subnet is cut to the /24 around this machine, to
// keep the scan to a few seconds).
func localSubnetHosts() []string {
	var out []string
	seen := map[string]bool{}
	ifaces, _ := net.Interfaces()
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			ip := ipNet.IP.To4()
			if !ok || ip == nil || !ip.IsPrivate() {
				continue
			}
			ones, _ := ipNet.Mask.Size()
			if ones > 24 {
				continue // a point-to-point or tiny VPN subnet: nothing to scan
			}
			base := fmt.Sprintf("%d.%d.%d.", ip[0], ip[1], ip[2])
			if seen[base] {
				continue
			}
			seen[base] = true
			for i := 1; i < 255; i++ {
				if byte(i) != ip[3] {
					out = append(out, base+strconv.Itoa(i))
				}
			}
		}
	}
	return out
}

// scanSubnets tries each host on port, many at once, and returns the first
// "host:port" whose certificate matches.
func scanSubnets(ctx context.Context, hosts []string, port int, fingerprint string) string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	jobs := make(chan string)
	var (
		mu    sync.Mutex
		found string
		wg    sync.WaitGroup
	)
	for w := 0; w < 64; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for h := range jobs {
				hp := net.JoinHostPort(h, strconv.Itoa(port))
				if probe(ctx, hp, fingerprint, 500*time.Millisecond) {
					mu.Lock()
					if found == "" {
						found = hp
						cancel()
					}
					mu.Unlock()
				}
			}
		}()
	}
feed:
	for _, h := range hosts {
		select {
		case jobs <- h:
		case <-ctx.Done():
			break feed
		}
	}
	close(jobs)
	wg.Wait()
	return found
}

// SaveEndpoint rewrites the control-plane address in a saved credential,
// leaving everything else as it was.
func SaveEndpoint(credentialPath, endpoint string) error {
	data, err := os.ReadFile(credentialPath)
	if err != nil {
		return err
	}
	var saved credentialFile
	if err := json.Unmarshal(data, &saved); err != nil {
		return err
	}
	saved.Endpoint = endpoint
	out, err := json.Marshal(saved)
	if err != nil {
		return err
	}
	tmp := filepath.Join(filepath.Dir(credentialPath), "."+filepath.Base(credentialPath)+".tmp")
	if err := os.WriteFile(tmp, out, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, credentialPath)
}

// Relocate finds the control plane for cfg and, when it has moved, saves
// the new address in the credential file. It returns the address to use
// ("" when the control plane was not found anywhere).
func Relocate(ctx context.Context, cfg Config) string {
	loc := FindControlPlane(ctx, cfg.TLSFingerprint, cfg.ControlPlaneURL)
	if loc.URL == "" {
		if len(loc.Others) > 0 {
			for _, r := range loc.Others {
				log.Printf("another haco control plane is on this network (host %s at %v); not this node's cluster, so not used", r.HostID, r.Addrs)
			}
		}
		return ""
	}
	if loc.URL != cfg.ControlPlaneURL {
		log.Printf("found the control plane at %s by %s (saved address was %s)", loc.URL, loc.Via, cfg.ControlPlaneURL)
		if cfg.CredentialPath != "" {
			if err := SaveEndpoint(cfg.CredentialPath, loc.URL); err != nil {
				log.Printf("could not save the new control-plane address: %v", err)
			}
		}
	}
	return loc.URL
}

// RegisterError is a failed registration; Unreachable(err.Err) tells
// whether waiting for the control plane could help.
type RegisterError struct{ Err error }

func (e *RegisterError) Error() string { return "register: " + e.Err.Error() }
func (e *RegisterError) Unwrap() error { return e.Err }

// relocateTracker decides when heartbeat failures mean the control plane
// may have moved: after three in a row that never reached it, and at most
// once a minute after that.
type relocateTracker struct {
	fails int
	last  time.Time
}

func (t *relocateTracker) ok() { t.fails = 0 }

func (t *relocateTracker) failed(err error, now time.Time) bool {
	if !Unreachable(err) {
		return false // it answered: it has not moved
	}
	t.fails++
	if t.fails < 3 || now.Sub(t.last) < time.Minute {
		return false
	}
	t.last = now
	return true
}

// canRelocate: the host's own agent always talks to the control plane in
// its own process, and an agent without a credential file has nowhere to
// save a new address.
func (a *Agent) canRelocate() bool {
	return a.cfg.Role != "host" && a.cfg.CredentialPath != "" && os.Getenv("HACO_NO_RELOCATE") == ""
}

func (a *Agent) lookForControlPlane(ctx context.Context, moved chan<- string) {
	if Reachable(ctx, a.cfg.ControlPlaneURL, a.cfg.TLSFingerprint) {
		return // still there; the failures were something else
	}
	if u := Relocate(ctx, a.cfg); u != "" && u != a.cfg.ControlPlaneURL {
		select {
		case moved <- u:
		default:
		}
	}
}
