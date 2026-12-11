package controlplane

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/abhishek/hardware-aware-container-orchestrator/licensing"
	"github.com/abhishek/hardware-aware-container-orchestrator/model"
	"github.com/abhishek/hardware-aware-container-orchestrator/store"
)

// licTestKey is the private half of licensing's default (test) public key.
func licTestKey() ed25519.PrivateKey {
	seed := sha256.Sum256([]byte("haco license test key - never use in production"))
	return ed25519.NewKeyFromSeed(seed[:])
}

func signLic(t *testing.T, l licensing.License) string {
	t.Helper()
	k, err := licensing.Sign(l, licTestKey())
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// fakeClock is a settable time source.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) Add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type licEnv struct {
	svc   *Service
	lm    *LicenseManager
	store *store.Store
	clock *fakeClock
}

func newLicEnv(t *testing.T, accountURL string) *licEnv {
	t.Helper()
	ctx := context.Background()
	s, err := store.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	clock := &fakeClock{t: time.Date(2027, 1, 5, 12, 0, 0, 0, time.UTC)}
	lm, err := NewLicenseManager(ctx, s, LicenseOptions{AccountURL: accountURL, Now: clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	return &licEnv{svc: New(s).WithLicenseManager(lm), lm: lm, store: s, clock: clock}
}

func licNode(id string) model.Node {
	return model.Node{ID: id, Address: "10.0.0.1", Architecture: "arm64", Labels: map[string]string{}, Capabilities: map[string]bool{},
		Allocatable: model.Resources{CPUMillis: 8000, MemoryBytes: 16 << 30}}
}

func (e *licEnv) register(id string) error {
	return e.svc.RegisterNode(context.Background(), licNode(id))
}

func (e *licEnv) deploy(project string, services ...string) error {
	var y strings.Builder
	y.WriteString("services:\n")
	for _, s := range services {
		fmt.Fprintf(&y, "  %s:\n    image: alpine\n    deploy: {resources: {limits: {memory: 64M}}}\n", s)
	}
	_, _, err := e.svc.ComposeDeploy(context.Background(), project, "/tmp", []byte(y.String()), DeployOptions{})
	return err
}

func wantLimit(t *testing.T, err error, kind string) {
	t.Helper()
	var le *LimitError
	if !errors.As(err, &le) || le.Kind != kind {
		t.Fatalf("err = %v, want a %s limit", err, kind)
	}
}

func TestFreeTierNodeLimit(t *testing.T) {
	e := newLicEnv(t, "")
	for _, id := range []string{"n1", "n2", "n3"} {
		if err := e.register(id); err != nil {
			t.Fatalf("register %s: %v", id, err)
		}
	}
	err := e.register("n4")
	wantLimit(t, err, "nodes")
	if !strings.Contains(err.Error(), "Free plan allows 3 nodes (you have 3)") {
		t.Fatalf("message = %q", err)
	}
	if err := e.register("n1"); err != nil {
		t.Fatalf("a known node registering again must pass: %v", err)
	}
	if err := e.svc.DeleteNode(context.Background(), "n2", true); err != nil {
		t.Fatal(err)
	}
	if err := e.register("n4"); err != nil {
		t.Fatalf("removing a node should free its slot: %v", err)
	}
}

func TestFreeTierProjectLimit(t *testing.T) {
	e := newLicEnv(t, "")
	if err := e.register("n1"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"one", "two"} {
		if err := e.deploy(p, "web"); err != nil {
			t.Fatalf("deploy %s: %v", p, err)
		}
	}
	wantLimit(t, e.deploy("three", "web"), "projects")
	if err := e.deploy("one", "web", "worker"); err != nil {
		t.Fatalf("redeploying and growing an existing project must pass: %v", err)
	}
	if _, err := e.svc.DeleteWorkloads(context.Background(), "two"); err != nil {
		t.Fatal(err)
	}
	if err := e.deploy("three", "web"); err != nil {
		t.Fatalf("removing a project should free its slot: %v", err)
	}
}

func TestKeyLiftsLimitsThenGraceThenFree(t *testing.T) {
	e := newLicEnv(t, "")
	exp := e.clock.Now().Add(30 * 24 * time.Hour)
	key := signLic(t, licensing.License{Plan: "Pro", Nodes: 10, Cluster: e.lm.state.ClusterID, Expires: exp})
	if _, err := e.lm.SetKey(context.Background(), key); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 4; i++ {
		if err := e.register(fmt.Sprintf("n%d", i)); err != nil {
			t.Fatalf("with a Pro key, node %d: %v", i, err)
		}
	}
	e.clock.Add(31 * 24 * time.Hour) // expired, in grace
	if l := e.lm.Limits(); l.State != licensing.StateGrace || l.Nodes != 10 {
		t.Fatalf("limits = %+v, want grace with Pro limits", l)
	}
	if err := e.register("n5"); err != nil {
		t.Fatalf("grace keeps the key's limits: %v", err)
	}
	e.clock.Add(licensing.Grace) // grace over
	wantLimit(t, e.register("n6"), "nodes")
	if err := e.register("n1"); err != nil {
		t.Fatalf("existing nodes keep working over the limit: %v", err)
	}
}

func TestSetKeyRefusesKeysThatWouldNotCount(t *testing.T) {
	e := newLicEnv(t, "")
	ctx := context.Background()
	for name, key := range map[string]string{
		"garbage":        "haco1.nope.nope",
		"other cluster":  signLic(t, licensing.License{Plan: "Pro", Cluster: "cl_other", Expires: e.clock.Now().Add(time.Hour)}),
		"past its grace": signLic(t, licensing.License{Plan: "Pro", Expires: e.clock.Now().Add(-licensing.Grace - time.Hour)}),
	} {
		if _, err := e.lm.SetKey(ctx, key); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if l := e.lm.Limits(); l.State != licensing.StateFree || l.Reason != "no key" {
		t.Fatalf("a refused key must not be stored: %+v", l)
	}
}

func TestConcurrentJoinsCannotPassTheLimit(t *testing.T) {
	e := newLicEnv(t, "")
	for _, id := range []string{"n1", "n2"} {
		if err := e.register(id); err != nil {
			t.Fatal(err)
		}
	}
	var ok atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if e.register(fmt.Sprintf("x%d", i)) == nil {
				ok.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if ok.Load() != 1 {
		t.Fatalf("%d joins took the last slot, want exactly 1", ok.Load())
	}
}

func TestUnlimitedBuildHasNoLimits(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	e := &licEnv{svc: New(s), store: s}
	for i := 0; i < 10; i++ {
		if err := e.register(fmt.Sprintf("n%d", i)); err != nil {
			t.Fatal(err)
		}
		if err := e.deploy(fmt.Sprintf("p%d", i), "web"); err != nil {
			t.Fatal(err)
		}
	}
	rec := httptest.NewRecorder()
	NewHandler(e.svc).ServeHTTP(rec, httptest.NewRequest("GET", "/v1/admin/license", nil))
	var st LicenseStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil || st.Enforced || st.Usage.Nodes != 10 || st.Usage.Projects != 10 {
		t.Fatalf("status = %s (%v)", rec.Body, err)
	}
	rec = httptest.NewRecorder()
	NewHandler(e.svc).ServeHTTP(rec, httptest.NewRequest("POST", "/v1/admin/license/key", strings.NewReader(`{"key":"x"}`)))
	if rec.Code != http.StatusConflict {
		t.Fatalf("setting a key in an unlimited build: %d", rec.Code)
	}
}

func TestOverTheLimitAnswers402(t *testing.T) {
	e := newLicEnv(t, "https://account.test")
	h := NewHandler(e.svc)
	for i := 1; i <= 4; i++ {
		body, _ := json.Marshal(registerNodeRequest{ID: fmt.Sprintf("n%d", i), Architecture: "arm64", CPUMillis: 1000, MemoryBytes: 1 << 30})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/nodes", bytes.NewReader(body)))
		if i < 4 && rec.Code != http.StatusOK {
			t.Fatalf("node %d: %d %s", i, rec.Code, rec.Body)
		}
		if i == 4 {
			var res map[string]any
			_ = json.Unmarshal(rec.Body.Bytes(), &res)
			if rec.Code != http.StatusPaymentRequired || res["limit"] != "nodes" || res["upgrade"] != "https://account.test/pricing" ||
				!strings.Contains(fmt.Sprint(res["error"]), "haco login") {
				t.Fatalf("4th node: %d %s", rec.Code, rec.Body)
			}
		}
	}
}

// fakeAccount is a scripted account web app.
type fakeAccount struct {
	mu          sync.Mutex
	polls       int
	approveAt   int // poll number that approves; 0 = never
	deny        bool
	refreshCode int
	refreshKey  string
	refreshes   int
	revoked     bool
	lastToken   string
	key         string
}

func (f *fakeAccount) handler(t *testing.T) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/link/start", func(w http.ResponseWriter, r *http.Request) {
		var req map[string]string
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req["cluster_id"] == "" || req["cluster_name"] == "" {
			t.Errorf("link/start missing fields: %v", req)
		}
		writeJSON(w, 200, map[string]any{"device_code": "dev-1", "user_code": "KDQX-7RTM", "verify_url": "https://account.test/link?code=KDQX-7RTM", "expires_in": 5, "interval": 0})
	})
	mux.HandleFunc("POST /api/v1/link/poll", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.polls++
		switch {
		case f.deny:
			writeJSON(w, 200, map[string]string{"status": "denied"})
		case f.approveAt != 0 && f.polls >= f.approveAt:
			writeJSON(w, 200, map[string]string{"status": "approved", "cluster_token": "tok-1", "key": f.key, "account": "you@acme.test"})
		default:
			writeJSON(w, 200, map[string]string{"status": "pending"})
		}
	})
	mux.HandleFunc("POST /api/v1/license/refresh", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.refreshes++
		f.lastToken = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		switch f.refreshCode {
		case 0, 200:
			writeJSON(w, 200, map[string]string{"key": f.refreshKey, "subscription": "active"})
		case 402:
			writeJSON(w, 402, map[string]string{"subscription": "inactive"})
		default:
			w.WriteHeader(f.refreshCode)
		}
	})
	mux.HandleFunc("POST /api/v1/link/revoke", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.revoked = r.Header.Get("Authorization") == "Bearer tok-1"
		f.mu.Unlock()
		w.WriteHeader(204)
	})
	return mux
}

func waitLink(t *testing.T, lm *LicenseManager, want string) LicenseStatus {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st := lm.status(LicenseUsage{})
		if st.Link != nil && st.Link.State == want {
			return st
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("link never reached %q: %+v", want, lm.status(LicenseUsage{}).Link)
	return LicenseStatus{}
}

func TestLinkThenRefreshThenUnlink(t *testing.T) {
	f := &fakeAccount{approveAt: 3}
	srv := httptest.NewServer(f.handler(t))
	defer srv.Close()
	e := newLicEnv(t, srv.URL)
	ctx := context.Background()
	f.key = signLic(t, licensing.License{Plan: "Pro", Account: "you@acme.test", Nodes: 10, Cluster: e.lm.state.ClusterID, Expires: e.clock.Now().Add(38 * 24 * time.Hour)})

	p, err := e.lm.StartLink(ctx, "home-lab")
	if err != nil || p.UserCode != "KDQX-7RTM" || p.State != "pending" {
		t.Fatalf("StartLink = %+v, %v", p, err)
	}
	st := waitLink(t, e.lm, "approved")
	if !st.Linked || st.Account != "you@acme.test" || st.Limits.Plan != "Pro" || st.Limits.Nodes != 10 {
		t.Fatalf("after link: %+v", st)
	}

	// 38 days left: no refresh due.
	if wait := e.lm.tick(ctx, false); wait != licenseRefreshEvery || f.refreshes != 0 {
		t.Fatalf("refresh with plenty left: wait %v, refreshes %d", wait, f.refreshes)
	}
	// 6 days left: refresh due, new key stored.
	e.clock.Add(32 * 24 * time.Hour)
	f.refreshKey = signLic(t, licensing.License{Plan: "Pro", Nodes: 20, Cluster: e.lm.state.ClusterID, Expires: e.clock.Now().Add(37 * 24 * time.Hour)})
	if wait := e.lm.tick(ctx, false); wait != licenseRefreshEvery || f.refreshes != 1 || f.lastToken != "tok-1" {
		t.Fatalf("due refresh: wait %v, refreshes %d, token %q", wait, f.refreshes, f.lastToken)
	}
	if l := e.lm.Limits(); l.Nodes != 20 {
		t.Fatalf("refreshed key not used: %+v", l)
	}

	if err := e.lm.Unlink(ctx); err != nil || !f.revoked {
		t.Fatalf("unlink: %v, revoked %v", err, f.revoked)
	}
	if st := e.lm.status(LicenseUsage{}); st.Linked || st.Limits.Nodes != 20 {
		t.Fatalf("after unlink the key stays until it expires: %+v", st)
	}
}

func TestLinkDenied(t *testing.T) {
	f := &fakeAccount{deny: true}
	srv := httptest.NewServer(f.handler(t))
	defer srv.Close()
	e := newLicEnv(t, srv.URL)
	if _, err := e.lm.StartLink(context.Background(), "x"); err != nil {
		t.Fatal(err)
	}
	if st := waitLink(t, e.lm, "denied"); st.Linked {
		t.Fatal("denied link must not link")
	}
}

func TestLinkWithoutAccountServiceSaysSo(t *testing.T) {
	e := newLicEnv(t, "")
	if _, err := e.lm.StartLink(context.Background(), "x"); err == nil || !strings.Contains(err.Error(), "HACO_ACCOUNT_URL") {
		t.Fatalf("err = %v", err)
	}
}

func linkedEnv(t *testing.T, f *fakeAccount) *licEnv {
	t.Helper()
	srv := httptest.NewServer(f.handler(t))
	t.Cleanup(srv.Close)
	e := newLicEnv(t, srv.URL)
	key := signLic(t, licensing.License{Plan: "Pro", Nodes: 10, Cluster: e.lm.state.ClusterID, Expires: e.clock.Now().Add(3 * 24 * time.Hour)})
	if err := e.lm.finishLink(context.Background(), "tok-1", key, "you@acme.test"); err != nil {
		t.Fatal(err)
	}
	return e
}

func TestRefreshInactiveKeepsKey(t *testing.T) {
	e := linkedEnv(t, &fakeAccount{refreshCode: 402})
	if wait := e.lm.tick(context.Background(), false); wait != licenseRefreshEvery {
		t.Fatalf("402 must not retry fast: %v", wait)
	}
	st := e.lm.status(LicenseUsage{})
	if st.Subscription != "inactive" || st.Limits.State != licensing.StateActive || !st.Linked {
		t.Fatalf("after 402: %+v", st)
	}
}

func TestRefreshUnauthorizedUnlinks(t *testing.T) {
	e := linkedEnv(t, &fakeAccount{refreshCode: 401})
	e.lm.tick(context.Background(), false)
	st := e.lm.status(LicenseUsage{})
	if st.Linked || st.Limits.State != licensing.StateActive || st.LastRefreshError == "" {
		t.Fatalf("after 401: %+v", st)
	}
}

func TestRefreshOutageBacksOff(t *testing.T) {
	f := &fakeAccount{refreshCode: 503}
	e := linkedEnv(t, f)
	ctx := context.Background()
	want := []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute}
	for i, w := range want {
		if got := e.lm.tick(ctx, false); got != w {
			t.Fatalf("attempt %d: wait %v, want %v", i, got, w)
		}
	}
	if st := e.lm.status(LicenseUsage{}); st.LastRefreshError == "" || st.Limits.State != licensing.StateActive {
		t.Fatalf("outage must record an error and keep the key: %+v", st)
	}
	for i := 0; i < 20; i++ {
		e.lm.tick(ctx, false)
	}
	if e.lm.backoff != licenseRefreshEvery {
		t.Fatalf("backoff not capped: %v", e.lm.backoff)
	}
	f.mu.Lock()
	f.refreshCode = 200
	f.refreshKey = signLic(t, licensing.License{Plan: "Pro", Nodes: 10, Cluster: e.lm.state.ClusterID, Expires: e.clock.Now().Add(37 * 24 * time.Hour)})
	f.mu.Unlock()
	if got := e.lm.tick(ctx, false); got != licenseRefreshEvery || e.lm.status(LicenseUsage{}).LastRefreshError != "" {
		t.Fatalf("recovery: wait %v", got)
	}
}

func TestRefreshRejectsKeyForAnotherBuild(t *testing.T) {
	f := &fakeAccount{}
	e := linkedEnv(t, f)
	other := sha256.Sum256([]byte("other"))
	f.refreshKey, _ = licensing.Sign(licensing.License{Plan: "Pro", Expires: e.clock.Now().Add(time.Hour * 900)}, ed25519.NewKeyFromSeed(other[:]))
	before := e.lm.state.Key
	if err := e.lm.Refresh(context.Background()); err == nil {
		t.Fatal("accepted a key signed by someone else")
	}
	if e.lm.state.Key != before {
		t.Fatal("a rejected key replaced the working one")
	}
}

func TestLicenseStateSurvivesRestart(t *testing.T) {
	e := linkedEnv(t, &fakeAccount{})
	lm2, err := NewLicenseManager(context.Background(), e.store, LicenseOptions{Now: e.clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	st := lm2.status(LicenseUsage{})
	if st.ClusterID != e.lm.state.ClusterID || !st.Linked || st.Limits.Plan != "Pro" {
		t.Fatalf("after restart: %+v", st)
	}
}
