package main

import (
	"strings"
	"testing"
	"time"
)

func TestFormatLicenseStatus(t *testing.T) {
	now := time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)
	var st licenseStatusView
	st.Enforced, st.ClusterID, st.CanLink = true, "cl_1", true
	st.Limits.State, st.Limits.Reason, st.Limits.Plan, st.Limits.Nodes, st.Limits.Projects = "free", "no key", "Free", 3, 2
	st.Usage.Nodes, st.Usage.Projects = 4, 1
	st.UpgradeURL = "https://acct.test/pricing"
	got := formatLicenseStatus(st, now)
	for _, want := range []string{"Free\n", "Nodes 4/3 · Projects 1/2", "Over the limit", "Not linked. Upgrade: haco login", "Plans: https://acct.test/pricing", "Cluster cl_1"} {
		if !strings.Contains(got, want) {
			t.Errorf("free status missing %q:\n%s", want, got)
		}
	}

	st.Limits.State, st.Limits.Plan, st.Limits.Account, st.Limits.Nodes, st.Limits.Projects = "active", "Pro", "you@acme.test", 10, 0
	st.Limits.Expires = time.Date(2027, 2, 12, 0, 0, 0, 0, time.UTC)
	st.Linked, st.Account, st.LastRefreshAt = true, "you@acme.test", now.Add(-2*time.Hour)
	got = formatLicenseStatus(st, now)
	for _, want := range []string{"Pro (you@acme.test) · active until 2027-02-12", "Nodes 4/10 · Projects 1/∞", "Linked to you@acme.test, refreshed 2h ago"} {
		if !strings.Contains(got, want) {
			t.Errorf("pro status missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Plans:") || strings.Contains(got, "Over the limit") {
		t.Errorf("active status should not nag:\n%s", got)
	}

	st.Enforced = false
	if got := formatLicenseStatus(st, now); !strings.HasPrefix(got, "This build has no limits.") {
		t.Errorf("unlimited build: %s", got)
	}
}

func TestLimitRefusalUsesTheControlPlaneMessage(t *testing.T) {
	if err := limitRefusal(201, nil); err != nil {
		t.Fatal(err)
	}
	err := limitRefusal(402, []byte(`{"error":"Free plan allows 2 projects (you have 2). Upgrade: haco login"}`))
	if err == nil || !strings.HasPrefix(err.Error(), "Free plan allows 2 projects") {
		t.Fatalf("err = %v", err)
	}
}
