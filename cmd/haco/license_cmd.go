package main

// haco license, haco login, haco logout: the CLI side of licensing. They
// only talk to the local control plane, which holds the key and the account
// link (controlplane/license.go).

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

func licenseCommands() []command {
	return []command{
		{
			name: "license", group: groupAccount,
			summary: "show the plan, limits and usage; set, refresh or clear a key",
			detail: `Usage: haco license [status|set <key>|refresh|clear]

  status          plan, limits against usage, expiry and account link (the default)
  set <key>       use a key copied from your account page (for clusters without internet)
  refresh         ask the account site for a new key now, e.g. right after upgrading
  clear           drop a pasted key; the cluster falls back to the free plan

The free plan allows 3 nodes and 2 projects. Running services are never stopped by a limit:
only adding a node or deploying a new project past it is refused. A paid key that expires
keeps its limits for 14 more days (grace), then the free plan applies.

  haco license                   what this cluster may use, and how much it uses
  haco license set 'haco1....'   apply a key on a machine without internet`,
			run: licenseCmd,
		},
		{
			name: "login", group: groupAccount,
			summary: "link this cluster to your haco account; its key then renews by itself",
			detail: `Usage: haco login [--name <cluster name>] [--no-browser]

Shows a code and opens the account page to approve it (sign in or create a free account
there). Once approved, the control plane gets this cluster's key under your account's plan
and renews it by itself; after you upgrade, it picks up the new plan within about 12 hours
('haco license refresh' does it at once). An account covers one cluster on Free and Pro;
linking another replaces it.

  --name <name>   name shown on your account page (default: this machine's host name)
  --no-browser    print the link instead of opening it`,
			run: loginCmd,
		},
		{
			name: "logout", group: groupAccount,
			summary: "unlink this cluster from your account (its key works until it expires)",
			detail: `Usage: haco logout

Unlinks this cluster: its account token is revoked, so its key no longer renews. The current
key keeps working until it expires, then the free plan applies. Run 'haco login' to link again.`,
			run: logoutCmd,
		},
	}
}

// licenseStatusView mirrors controlplane.LicenseStatus.
type licenseStatusView struct {
	Enforced  bool   `json:"enforced"`
	ClusterID string `json:"cluster_id"`
	Limits    struct {
		State     string    `json:"state"`
		Reason    string    `json:"reason"`
		Plan      string    `json:"plan"`
		Account   string    `json:"account"`
		Nodes     int       `json:"nodes"`
		Projects  int       `json:"projects"`
		Expires   time.Time `json:"expires"`
		GraceEnds time.Time `json:"grace_ends"`
	} `json:"limits"`
	Usage struct {
		Nodes    int `json:"nodes"`
		Projects int `json:"projects"`
	} `json:"usage"`
	KeyError         string    `json:"key_error"`
	Linked           bool      `json:"linked"`
	Account          string    `json:"account"`
	LastRefreshAt    time.Time `json:"last_refresh_at"`
	LastRefreshError string    `json:"last_refresh_error"`
	Subscription     string    `json:"subscription"`
	ClockWarning     string    `json:"clock_warning"`
	Link             *struct {
		State     string `json:"state"`
		UserCode  string `json:"user_code"`
		VerifyURL string `json:"verify_url"`
		Error     string `json:"error"`
	} `json:"link"`
	CanLink    bool   `json:"can_link"`
	UpgradeURL string `json:"upgrade_url"`
}

// licenseRequest sends method path body and decodes the answer into out.
// Errors carry the control plane's own message.
func licenseRequest(baseURL, method, path string, body any, out any) error {
	var r io.Reader
	if body != nil {
		data, _ := json.Marshal(body)
		r = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, baseURL+path, r)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &e) == nil && e.Error != "" {
			return errors.New(e.Error)
		}
		return fmt.Errorf("control plane returned %s", resp.Status)
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

func licenseCmd(baseURL string, args []string) error {
	sub := "status"
	if len(args) > 0 {
		sub = args[0]
	}
	var st licenseStatusView
	switch sub {
	case "status":
		if err := licenseRequest(baseURL, "GET", "/v1/admin/license", nil, &st); err != nil {
			return err
		}
	case "set":
		if len(args) != 2 {
			return errors.New("usage: haco license set <key>")
		}
		if err := licenseRequest(baseURL, "POST", "/v1/admin/license/key", map[string]string{"key": args[1]}, &st); err != nil {
			return err
		}
		fmt.Println("key accepted")
	case "refresh":
		if err := licenseRequest(baseURL, "POST", "/v1/admin/license/refresh", map[string]string{}, &st); err != nil {
			return err
		}
	case "clear":
		if err := licenseRequest(baseURL, "DELETE", "/v1/admin/license", nil, &st); err != nil {
			return err
		}
		fmt.Println("key removed")
	default:
		return fmt.Errorf("unknown 'haco license' command %q (status, set, refresh, clear)", sub)
	}
	fmt.Print(formatLicenseStatus(st, time.Now()))
	return nil
}

func limitText(n int) string {
	if n == 0 {
		return "∞"
	}
	return fmt.Sprint(n)
}

func ago(t, now time.Time) string {
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}

// formatLicenseStatus renders `haco license`.
func formatLicenseStatus(st licenseStatusView, now time.Time) string {
	var b strings.Builder
	if !st.Enforced {
		fmt.Fprintf(&b, "This build has no limits.\nNodes %d · Projects %d\n", st.Usage.Nodes, st.Usage.Projects)
		return b.String()
	}
	l := st.Limits
	plan := l.Plan
	if l.Account != "" {
		plan += " (" + l.Account + ")"
	}
	switch l.State {
	case "active":
		plan += " · active until " + l.Expires.Format("2006-01-02")
	case "grace":
		plan += fmt.Sprintf(" · EXPIRED %s, grace until %s", l.Expires.Format("2006-01-02"), l.GraceEnds.Format("2006-01-02"))
	case "free":
		if l.Reason == "expired" {
			plan += " · license expired " + l.Expires.Format("2006-01-02")
		}
	}
	fmt.Fprintln(&b, plan)
	fmt.Fprintf(&b, "Nodes %d/%s · Projects %d/%s\n", st.Usage.Nodes, limitText(l.Nodes), st.Usage.Projects, limitText(l.Projects))
	if l.Nodes > 0 && st.Usage.Nodes > l.Nodes || l.Projects > 0 && st.Usage.Projects > l.Projects {
		fmt.Fprintln(&b, "Over the limit: everything keeps running, but new nodes and projects are refused.")
	}
	switch {
	case st.Linked:
		line := "Linked to " + st.Account
		if !st.LastRefreshAt.IsZero() {
			line += ", refreshed " + ago(st.LastRefreshAt, now)
		}
		fmt.Fprintln(&b, line)
		if st.Subscription == "inactive" {
			fmt.Fprintln(&b, "Subscription inactive: no new keys until it is paid; the current key runs out on its date.")
		}
	case l.State == "free" && st.CanLink:
		fmt.Fprintln(&b, "Not linked. Upgrade: haco login")
	}
	for _, w := range []string{st.KeyError, st.LastRefreshError, st.ClockWarning} {
		if w != "" {
			fmt.Fprintln(&b, "warning: "+w)
		}
	}
	if st.UpgradeURL != "" && l.State != "active" {
		fmt.Fprintln(&b, "Plans: "+st.UpgradeURL)
	}
	fmt.Fprintf(&b, "Cluster %s\n", st.ClusterID)
	return b.String()
}

func loginCmd(baseURL string, args []string) error {
	name, browser := "", true
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--name":
			if i+1 >= len(args) {
				return errors.New("--name needs a value")
			}
			name = args[i+1]
			i++
		case "--no-browser":
			browser = false
		default:
			return fmt.Errorf("unknown flag %q", args[i])
		}
	}
	var p struct {
		UserCode  string `json:"user_code"`
		VerifyURL string `json:"verify_url"`
	}
	if err := licenseRequest(baseURL, "POST", "/v1/admin/license/link", map[string]string{"cluster_name": name}, &p); err != nil {
		return err
	}
	fmt.Printf("Your code: %s\nApprove it at: %s\n", p.UserCode, p.VerifyURL)
	if browser {
		_ = openBrowser(p.VerifyURL)
	}
	fmt.Println("Waiting for approval…")
	deadline := time.Now().Add(11 * time.Minute)
	for time.Now().Before(deadline) {
		time.Sleep(2 * time.Second)
		var st licenseStatusView
		if err := licenseRequest(baseURL, "GET", "/v1/admin/license", nil, &st); err != nil {
			return err
		}
		if st.Link == nil {
			continue
		}
		switch st.Link.State {
		case "approved":
			l := st.Limits
			fmt.Printf("Linked to %s, %s: %s nodes, %s projects, renews by %s\n",
				st.Account, l.Plan, limitText(l.Nodes), limitText(l.Projects), l.Expires.Format("2006-01-02"))
			return nil
		case "denied":
			return errors.New("the link was denied on the account page")
		case "expired":
			return errors.New("the code expired before it was approved; run haco login again")
		case "error":
			return errors.New(st.Link.Error)
		}
	}
	return errors.New("gave up waiting for approval")
}

func logoutCmd(baseURL string, args []string) error {
	if len(args) != 0 {
		return errors.New("usage: haco logout")
	}
	var st licenseStatusView
	if err := licenseRequest(baseURL, "DELETE", "/v1/admin/license/link", nil, &st); err != nil {
		return err
	}
	fmt.Println("Unlinked. The current key keeps working until it expires.")
	return nil
}

func openBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "linux":
		if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
			return errors.New("no display")
		}
		cmd = exec.Command("xdg-open", url)
	default:
		return errors.New("unsupported")
	}
	return cmd.Start()
}

// limitRefusal turns a 402 body from the control plane into its message.
func limitRefusal(status int, data []byte) error {
	if status != http.StatusPaymentRequired {
		return nil
	}
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(data, &e) == nil && e.Error != "" {
		return errors.New(e.Error)
	}
	return errors.New("refused: plan limit reached (see haco license)")
}
