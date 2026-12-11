package controlplane

// Licensing, the control plane's side: which limits apply, linking the
// cluster to an account, and renewing the key. Everything about licenses
// lives in the license*.go files; the rest of the control plane only calls
// svc.admitNode and svc.admitProject (license_gate.go). A Service with no
// LicenseManager (tests, builds with licensing.Enforce=false) has no limits.

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/abhishek/hardware-aware-container-orchestrator/buildinfo"
	"github.com/abhishek/hardware-aware-container-orchestrator/licensing"
	"github.com/abhishek/hardware-aware-container-orchestrator/store"
)

const (
	licenseRefreshEvery  = 12 * time.Hour
	licenseRefreshWithin = 7 * 24 * time.Hour // refresh once the key has this little left
	licenseBackoffStart  = time.Minute
	licenseSkewWarning   = 5 * time.Minute
)

// LicenseManager holds the cluster's key and account link.
type LicenseManager struct {
	store      *store.Store
	pub        ed25519.PublicKey
	accountURL string // account web app; "" means linking is unavailable
	client     *http.Client
	now        func() time.Time

	mu      sync.Mutex
	state   store.LicenseState
	lic     licensing.License
	keyErr  error // why the stored key does not count, if it doesn't
	link    *LinkProgress
	skew    time.Duration // server clock minus ours, from the last refresh
	backoff time.Duration
	kick    chan struct{}
}

// LinkProgress is an account link in progress (or its outcome).
type LinkProgress struct {
	State     string    `json:"state"` // pending, approved, denied, expired, error
	UserCode  string    `json:"user_code,omitempty"`
	VerifyURL string    `json:"verify_url,omitempty"`
	Error     string    `json:"error,omitempty"`
	Expires   time.Time `json:"expires,omitzero"`
}

// LicenseOptions configures NewLicenseManager. Zero values pick defaults.
type LicenseOptions struct {
	PublicKey  ed25519.PublicKey // default: licensing.BuiltinPublicKey
	AccountURL string            // default: licensing.AccountURL
	Client     *http.Client
	Now        func() time.Time
}

// NewLicenseManager loads the licensing state, creating the cluster id on
// first start.
func NewLicenseManager(ctx context.Context, s *store.Store, opts LicenseOptions) (*LicenseManager, error) {
	m := &LicenseManager{store: s, pub: opts.PublicKey, accountURL: strings.TrimRight(opts.AccountURL, "/"),
		client: opts.Client, now: opts.Now, kick: make(chan struct{}, 1)}
	if m.pub == nil {
		pub, err := licensing.BuiltinPublicKey()
		if err != nil {
			return nil, err
		}
		m.pub = pub
	}
	if m.accountURL == "" {
		m.accountURL = strings.TrimRight(licensing.AccountURL, "/")
	}
	if m.client == nil {
		m.client = &http.Client{Timeout: 30 * time.Second}
	}
	if m.now == nil {
		m.now = time.Now
	}
	st, err := s.LoadLicenseState(ctx)
	if err != nil {
		return nil, fmt.Errorf("load license state: %w", err)
	}
	if st.ClusterID == "" {
		b := make([]byte, 16)
		if _, err := rand.Read(b); err != nil {
			return nil, err
		}
		st.ClusterID = "cl_" + hex.EncodeToString(b)
		if err := s.SaveLicenseState(ctx, st); err != nil {
			return nil, err
		}
	}
	m.state = st
	m.parseLocked()
	return m, nil
}

func (m *LicenseManager) parseLocked() {
	m.lic, m.keyErr = licensing.License{}, nil
	if m.state.Key != "" {
		m.lic, m.keyErr = licensing.Parse(m.state.Key, m.pub, m.now())
	}
}

// ClusterID identifies this cluster to the account web app.
func (m *LicenseManager) ClusterID() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state.ClusterID
}

// Limits is what applies right now.
func (m *LicenseManager) Limits() licensing.Limits {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.limitsLocked()
}

func (m *LicenseManager) limitsLocked() licensing.Limits {
	if m.state.Key == "" {
		return licensing.Free("no key")
	}
	l, err := licensing.Parse(m.state.Key, m.pub, m.now())
	return licensing.Effective(l, err, m.state.ClusterID, m.now())
}

// UpgradeURL is where the limit message sends people, or "".
func (m *LicenseManager) UpgradeURL() string {
	if m == nil || m.accountURL == "" {
		return ""
	}
	return m.accountURL + "/pricing"
}

// SetKey stores a pasted key. It refuses a key that would not count here:
// invalid, for another cluster, or past its grace period.
func (m *LicenseManager) SetKey(ctx context.Context, key string) (licensing.Limits, error) {
	key = strings.TrimSpace(key)
	l, err := licensing.Parse(key, m.pub, m.now())
	if err != nil && !errors.Is(err, licensing.ErrExpired) {
		return licensing.Limits{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	eff := licensing.Effective(l, err, m.state.ClusterID, m.now())
	switch {
	case eff.Reason == "wrong cluster":
		return eff, fmt.Errorf("this key is for cluster %s; this cluster is %s", l.Cluster, m.state.ClusterID)
	case eff.State == licensing.StateFree:
		return eff, fmt.Errorf("this key expired on %s and its grace period is over", l.Expires.Format("2006-01-02"))
	}
	next := m.state
	next.Key = key
	if err := m.store.SaveLicenseState(ctx, next); err != nil {
		return licensing.Limits{}, err
	}
	m.state = next
	m.parseLocked()
	return eff, nil
}

// ClearKey drops the key; the cluster falls back to the free tier.
func (m *LicenseManager) ClearKey(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := m.state
	next.Key = ""
	if err := m.store.SaveLicenseState(ctx, next); err != nil {
		return err
	}
	m.state = next
	m.parseLocked()
	return nil
}

// --- account web app calls ---------------------------------------------

type accountError struct {
	status int
	body   string
}

func (e *accountError) Error() string {
	return fmt.Sprintf("account service returned %d: %s", e.status, strings.TrimSpace(e.body))
}

// call POSTs body to the account web app and decodes a 2xx answer into out.
// A non-2xx answer is an *accountError (with out still decoded, if it can
// be).
func (m *LicenseManager) call(ctx context.Context, path, token string, body, out any) (*http.Response, error) {
	if m.accountURL == "" {
		return nil, errors.New("this build has no account service configured (set HACO_ACCOUNT_URL)")
	}
	data, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.accountURL+path, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "haco/"+buildinfo.Version)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if out != nil {
		_ = json.Unmarshal(raw, out)
	}
	if resp.StatusCode/100 != 2 {
		return resp, &accountError{status: resp.StatusCode, body: string(raw)}
	}
	return resp, nil
}

// --- linking (device code) ----------------------------------------------

// StartLink asks the account web app for a link code and polls for the
// user's approval in the background. The result shows in Status().Link.
func (m *LicenseManager) StartLink(ctx context.Context, clusterName string) (*LinkProgress, error) {
	m.mu.Lock()
	clusterID := m.state.ClusterID
	if m.link != nil && m.link.State == "pending" && m.now().Before(m.link.Expires) {
		p := *m.link
		m.mu.Unlock()
		return &p, nil
	}
	m.mu.Unlock()

	var start struct {
		DeviceCode string `json:"device_code"`
		UserCode   string `json:"user_code"`
		VerifyURL  string `json:"verify_url"`
		ExpiresIn  int    `json:"expires_in"`
		Interval   int    `json:"interval"`
	}
	if _, err := m.call(ctx, "/api/v1/link/start", "", map[string]string{
		"cluster_id": clusterID, "cluster_name": clusterName, "haco_version": buildinfo.Version,
	}, &start); err != nil {
		return nil, err
	}
	if start.DeviceCode == "" || start.VerifyURL == "" {
		return nil, errors.New("account service gave no link code")
	}
	if start.ExpiresIn <= 0 {
		start.ExpiresIn = 600
	}
	p := &LinkProgress{State: "pending", UserCode: start.UserCode, VerifyURL: start.VerifyURL,
		Expires: m.now().Add(time.Duration(start.ExpiresIn) * time.Second)}
	m.mu.Lock()
	m.link = p
	m.mu.Unlock()
	go m.pollLink(start.DeviceCode, time.Duration(start.Interval)*time.Second, time.Duration(start.ExpiresIn)*time.Second)
	out := *p
	return &out, nil
}

func (m *LicenseManager) setLink(state, errText string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.link != nil {
		m.link.State, m.link.Error = state, errText
	}
}

func (m *LicenseManager) pollLink(deviceCode string, interval, within time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), within+30*time.Second)
	defer cancel()
	deadline := time.Now().Add(within)
	for {
		var res struct {
			Status       string `json:"status"`
			ClusterToken string `json:"cluster_token"`
			Key          string `json:"key"`
			Account      string `json:"account"`
		}
		_, err := m.call(ctx, "/api/v1/link/poll", "", map[string]string{"device_code": deviceCode}, &res)
		switch {
		case err != nil:
			// Network trouble: keep trying until the code expires.
			log.Printf("license: link poll: %v", err)
		case res.Status == "approved":
			if err := m.finishLink(ctx, res.ClusterToken, res.Key, res.Account); err != nil {
				m.setLink("error", err.Error())
			} else {
				m.setLink("approved", "")
			}
			return
		case res.Status == "denied" || res.Status == "expired":
			m.setLink(res.Status, "")
			return
		}
		if time.Now().After(deadline) {
			m.setLink("expired", "")
			return
		}
		select {
		case <-ctx.Done():
			m.setLink("expired", "")
			return
		case <-time.After(interval):
		}
	}
}

func (m *LicenseManager) finishLink(ctx context.Context, token, key, account string) error {
	if token == "" {
		return errors.New("account service approved the link but sent no cluster token")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	next := m.state
	next.ClusterToken, next.LinkedAccount, next.LinkedAt = token, account, m.now()
	next.SubscriptionStatus, next.LastRefreshError = "active", ""
	if key != "" {
		if _, err := licensing.Parse(key, m.pub, m.now()); err != nil {
			return fmt.Errorf("account service sent a key this build does not accept: %w", err)
		}
		next.Key = key
		next.LastRefreshAt = m.now()
	}
	if err := m.store.SaveLicenseState(ctx, next); err != nil {
		return err
	}
	m.state = next
	m.parseLocked()
	return nil
}

// Unlink forgets the account link. The current key stays until it expires.
func (m *LicenseManager) Unlink(ctx context.Context) error {
	m.mu.Lock()
	token := m.state.ClusterToken
	m.mu.Unlock()
	if token != "" && m.accountURL != "" {
		rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		if _, err := m.call(rctx, "/api/v1/link/revoke", token, map[string]string{}, nil); err != nil {
			log.Printf("license: revoke link: %v (unlinking here anyway)", err)
		}
		cancel()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	next := m.state
	next.ClusterToken, next.LinkedAccount, next.LinkedAt, next.SubscriptionStatus = "", "", time.Time{}, ""
	if err := m.store.SaveLicenseState(ctx, next); err != nil {
		return err
	}
	m.state = next
	m.link = nil
	return nil
}

// --- refresh ------------------------------------------------------------

// errRefreshFinal marks an answer retrying will not change (401, 402).
var errRefreshFinal = errors.New("final")

// refreshDue: linked, and the key is missing or near its end (or forced).
func (m *LicenseManager) refreshDue(force bool) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state.ClusterToken == "" {
		return false
	}
	return force || m.state.Key == "" || m.lic.Expires.IsZero() || m.lic.Expires.Sub(m.now()) < licenseRefreshWithin
}

// Refresh asks the account web app for a new key now.
func (m *LicenseManager) Refresh(ctx context.Context) error {
	m.mu.Lock()
	token, clusterID := m.state.ClusterToken, m.state.ClusterID
	m.mu.Unlock()
	if token == "" {
		return errors.New("this cluster is not linked to an account (run haco login)")
	}
	var res struct {
		Key          string `json:"key"`
		Subscription string `json:"subscription"`
	}
	resp, err := m.call(ctx, "/api/v1/license/refresh", token, map[string]string{
		"cluster_id": clusterID, "haco_version": buildinfo.Version,
	}, &res)
	m.mu.Lock()
	defer m.mu.Unlock()
	if resp != nil {
		if d, perr := http.ParseTime(resp.Header.Get("Date")); perr == nil {
			m.skew = d.Sub(m.now())
		}
	}
	next := m.state
	var ae *accountError
	switch {
	case err == nil:
		if _, perr := licensing.Parse(res.Key, m.pub, m.now()); perr != nil {
			next.LastRefreshError = "account service sent a key this build does not accept: " + perr.Error()
			_ = m.store.SaveLicenseState(ctx, next)
			m.state = next
			return errors.New(next.LastRefreshError)
		}
		next.Key, next.LastRefreshAt, next.LastRefreshError, next.SubscriptionStatus = res.Key, m.now(), "", "active"
	case errors.As(err, &ae) && ae.status == http.StatusPaymentRequired:
		next.SubscriptionStatus, next.LastRefreshError = "inactive", ""
		next.LastRefreshAt = m.now()
		err = fmt.Errorf("%w: subscription inactive", errRefreshFinal)
	case errors.As(err, &ae) && ae.status == http.StatusUnauthorized:
		next.ClusterToken, next.LinkedAccount, next.LinkedAt, next.SubscriptionStatus = "", "", time.Time{}, ""
		next.LastRefreshError = "the account no longer links this cluster; run haco login to link it again"
		err = fmt.Errorf("%w: %s", errRefreshFinal, next.LastRefreshError)
	default:
		next.LastRefreshError = err.Error()
	}
	if serr := m.store.SaveLicenseState(ctx, next); serr != nil {
		return serr
	}
	m.state = next
	m.parseLocked()
	return err
}

// tick refreshes if due and says how long to wait before the next tick.
func (m *LicenseManager) tick(ctx context.Context, force bool) time.Duration {
	if !m.refreshDue(force) {
		m.backoff = 0
		return licenseRefreshEvery
	}
	err := m.Refresh(ctx)
	if err == nil || errors.Is(err, errRefreshFinal) {
		m.backoff = 0
		return licenseRefreshEvery
	}
	log.Printf("license: refresh: %v", err)
	if m.backoff == 0 {
		m.backoff = licenseBackoffStart
	} else {
		m.backoff *= 2
	}
	if m.backoff > licenseRefreshEvery {
		m.backoff = licenseRefreshEvery
	}
	return m.backoff
}

// Kick asks Run to refresh now.
func (m *LicenseManager) Kick() {
	select {
	case m.kick <- struct{}{}:
	default:
	}
}

// Run keeps the key fresh until ctx ends.
func (m *LicenseManager) Run(ctx context.Context) {
	wait := m.tick(ctx, false)
	for {
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
			wait = m.tick(ctx, false)
		case <-m.kick:
			timer.Stop()
			wait = m.tick(ctx, true)
		}
	}
}

// --- status -------------------------------------------------------------

// LicenseStatus is GET /v1/admin/license.
type LicenseStatus struct {
	Enforced         bool             `json:"enforced"`
	ClusterID        string           `json:"cluster_id,omitempty"`
	Limits           licensing.Limits `json:"limits"`
	Usage            LicenseUsage     `json:"usage"`
	LicenseID        string           `json:"license_id,omitempty"`
	KeyError         string           `json:"key_error,omitempty"`
	Linked           bool             `json:"linked"`
	Account          string           `json:"account,omitempty"`
	LinkedAt         time.Time        `json:"linked_at,omitzero"`
	LastRefreshAt    time.Time        `json:"last_refresh_at,omitzero"`
	LastRefreshError string           `json:"last_refresh_error,omitempty"`
	Subscription     string           `json:"subscription,omitempty"`
	ClockWarning     string           `json:"clock_warning,omitempty"`
	Link             *LinkProgress    `json:"link,omitempty"`
	CanLink          bool             `json:"can_link"`
	UpgradeURL       string           `json:"upgrade_url,omitempty"`
}

// LicenseUsage is what counts toward the limits.
type LicenseUsage struct {
	Nodes    int `json:"nodes"`
	Projects int `json:"projects"`
}

func (m *LicenseManager) status(usage LicenseUsage) LicenseStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := LicenseStatus{
		Enforced: true, ClusterID: m.state.ClusterID, Limits: m.limitsLocked(), Usage: usage,
		LicenseID: m.lic.ID, Linked: m.state.ClusterToken != "", Account: m.state.LinkedAccount,
		LinkedAt: m.state.LinkedAt, LastRefreshAt: m.state.LastRefreshAt, LastRefreshError: m.state.LastRefreshError,
		Subscription: m.state.SubscriptionStatus, CanLink: m.accountURL != "", UpgradeURL: m.UpgradeURL(),
	}
	if m.keyErr != nil && !errors.Is(m.keyErr, licensing.ErrExpired) {
		st.KeyError = m.keyErr.Error()
	}
	if m.skew > licenseSkewWarning || m.skew < -licenseSkewWarning {
		st.ClockWarning = fmt.Sprintf("this machine's clock is %s off from the account service", m.skew.Round(time.Minute))
	}
	if m.link != nil {
		p := *m.link
		st.Link = &p
	}
	return st
}
