package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// LicenseState is the control plane's one row of licensing data: which
// cluster this is, its current key, and the account link. Only the
// licensing code in controlplane reads it.
type LicenseState struct {
	ClusterID          string
	Key                string
	ClusterToken       string // secret from linking; never leaves the control plane
	LinkedAccount      string
	LinkedAt           time.Time
	LastRefreshAt      time.Time
	LastRefreshError   string
	SubscriptionStatus string // "active", "inactive" or ""
}

const licenseSchema = `
CREATE TABLE IF NOT EXISTS license_state (
	id                  integer PRIMARY KEY CHECK (id = 1),
	cluster_id          text NOT NULL DEFAULT '',
	license_key         text NOT NULL DEFAULT '',
	cluster_token       text NOT NULL DEFAULT '',
	linked_account      text NOT NULL DEFAULT '',
	linked_at           text NOT NULL DEFAULT '',
	last_refresh_at     text NOT NULL DEFAULT '',
	last_refresh_error  text NOT NULL DEFAULT '',
	subscription_status text NOT NULL DEFAULT ''
)`

// LoadLicenseState returns the saved state, or a zero one on first start.
func (s *Store) LoadLicenseState(ctx context.Context) (LicenseState, error) {
	if _, err := s.db.ExecContext(ctx, licenseSchema); err != nil {
		return LicenseState{}, err
	}
	var st LicenseState
	var linkedAt, refreshedAt string
	err := s.db.QueryRowContext(ctx, `SELECT cluster_id, license_key, cluster_token, linked_account, linked_at,
		last_refresh_at, last_refresh_error, subscription_status FROM license_state WHERE id = 1`).
		Scan(&st.ClusterID, &st.Key, &st.ClusterToken, &st.LinkedAccount, &linkedAt, &refreshedAt, &st.LastRefreshError, &st.SubscriptionStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return LicenseState{}, nil
	}
	if err != nil {
		return LicenseState{}, err
	}
	st.LinkedAt = parseLicenseTime(linkedAt)
	st.LastRefreshAt = parseLicenseTime(refreshedAt)
	return st, nil
}

// SaveLicenseState replaces the saved state.
func (s *Store) SaveLicenseState(ctx context.Context, st LicenseState) error {
	if _, err := s.db.ExecContext(ctx, licenseSchema); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO license_state (id, cluster_id, license_key, cluster_token, linked_account,
		linked_at, last_refresh_at, last_refresh_error, subscription_status) VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET cluster_id = excluded.cluster_id, license_key = excluded.license_key,
		cluster_token = excluded.cluster_token, linked_account = excluded.linked_account, linked_at = excluded.linked_at,
		last_refresh_at = excluded.last_refresh_at, last_refresh_error = excluded.last_refresh_error,
		subscription_status = excluded.subscription_status`,
		st.ClusterID, st.Key, st.ClusterToken, st.LinkedAccount, formatLicenseTime(st.LinkedAt),
		formatLicenseTime(st.LastRefreshAt), st.LastRefreshError, st.SubscriptionStatus)
	return err
}

func formatLicenseTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func parseLicenseTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}
