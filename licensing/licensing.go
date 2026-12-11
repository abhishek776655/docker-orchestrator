// Package licensing reads and checks haco license keys.
//
// A key is one line, "haco1.<payload>.<signature>": payload is base64url
// (no padding) JSON, signature is the base64url Ed25519 signature of the
// payload text. haco builds carry only the public key, so they can check a
// key but not make one; cmd/haco-license and the account web app hold the
// private key.
//
// This package is pure: no I/O, no clock of its own, nothing from the rest
// of haco. The control plane decides what to do with the limits it returns.
package licensing

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Free-tier limits and the grace period after a key expires. Kept in one
// place so they are easy to find and change.
const (
	FreeNodes    = 3
	FreeProjects = 2
	Grace        = 14 * 24 * time.Hour
)

// Set at build time with -ldflags -X (see .goreleaser.yaml):
//
//   - PublicKey: base64 (standard) Ed25519 public key that signs keys. The
//     default is a test key whose private half lives only in this package's
//     tests, so a build from source never accepts production keys and a
//     release build never accepts test keys.
//   - Enforce: "true" turns limits on. Off by default, so builds from
//     source and releases made before the account service exists have no
//     limits; a release turns them on together with its PublicKey and
//     AccountURL (see .goreleaser.yaml).
//   - AccountURL: the account web app, e.g. https://haco.dev. Empty means
//     linking is not available in this build; HACO_ACCOUNT_URL overrides it.
const testPublicKey = "6WNK88LFdx2GcACY7iN/dUxqt07m6+RoPRR2COQn9lI="

var (
	PublicKey  = testPublicKey
	Enforce    = "false"
	AccountURL = ""
)

// Enforced reports whether this build applies limits at all. Turning
// licensing on or off for everyone is one ldflag and a release.
func Enforced() bool { return Enforce == "true" }

// UsingTestKey reports whether this build still has the test public key,
// whose private half is in this repository's tests: anyone can sign keys
// it accepts.
func UsingTestKey() bool { return PublicKey == testPublicKey }

// BuiltinPublicKey decodes PublicKey.
func BuiltinPublicKey() (ed25519.PublicKey, error) {
	raw, err := base64.StdEncoding.DecodeString(PublicKey)
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("licensing: built-in public key is not a valid Ed25519 key")
	}
	return ed25519.PublicKey(raw), nil
}

const prefix = "haco1"

var (
	ErrMalformed    = errors.New("not a valid haco key")
	ErrBadSignature = errors.New("key signature does not match: not issued for this haco build, or altered")
	ErrExpired      = errors.New("key has expired")
)

// License is a key's payload. Nodes or Projects of 0 mean unlimited; an
// empty Cluster means the key works on any cluster.
type License struct {
	ID       string    `json:"id"`
	Account  string    `json:"account"`
	Plan     string    `json:"plan"`
	Nodes    int       `json:"nodes"`
	Projects int       `json:"projects"`
	Cluster  string    `json:"cluster"`
	Issued   time.Time `json:"issued"`
	Expires  time.Time `json:"expires"`
}

// Sign makes a key from l. Only cmd/haco-license and tests call it.
func Sign(l License, priv ed25519.PrivateKey) (string, error) {
	if l.Expires.IsZero() {
		return "", errors.New("licensing: expires is required")
	}
	body, err := json.Marshal(l)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(body)
	sig := ed25519.Sign(priv, []byte(payload))
	return prefix + "." + payload + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// Parse checks key against pub. On ErrExpired the License is still filled
// in, so the caller can work out the grace period.
func Parse(key string, pub ed25519.PublicKey, now time.Time) (License, error) {
	parts := strings.Split(strings.TrimSpace(key), ".")
	if len(parts) != 3 || parts[0] != prefix {
		return License{}, ErrMalformed
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sig) != ed25519.SignatureSize {
		return License{}, ErrMalformed
	}
	if !ed25519.Verify(pub, []byte(parts[1]), sig) {
		return License{}, ErrBadSignature
	}
	body, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return License{}, ErrMalformed
	}
	var l License
	if err := json.Unmarshal(body, &l); err != nil || l.Expires.IsZero() || l.Nodes < 0 || l.Projects < 0 {
		return License{}, ErrMalformed
	}
	if !now.Before(l.Expires) {
		return l, ErrExpired
	}
	return l, nil
}

// State is which limits apply.
type State string

const (
	StateActive    State = "active"    // a valid key's limits
	StateGrace     State = "grace"     // an expired key's limits, for Grace after expiry
	StateFree      State = "free"      // free-tier limits
	StateUnlimited State = "unlimited" // a build without enforcement
)

// Limits is what the control plane enforces. Nodes or Projects of 0 mean
// unlimited.
type Limits struct {
	State    State     `json:"state"`
	Reason   string    `json:"reason,omitempty"` // why free: "no key", "invalid", "wrong cluster", "expired"
	Plan     string    `json:"plan"`
	Account  string    `json:"account,omitempty"`
	Nodes    int       `json:"nodes"`
	Projects int       `json:"projects"`
	Expires  time.Time `json:"expires,omitzero"`
	// GraceEnds is when an expired key stops counting (StateGrace only).
	GraceEnds time.Time `json:"grace_ends,omitzero"`
}

// Free is the free tier.
func Free(reason string) Limits {
	return Limits{State: StateFree, Reason: reason, Plan: "Free", Nodes: FreeNodes, Projects: FreeProjects}
}

// Unlimited is what a build without enforcement uses.
func Unlimited() Limits { return Limits{State: StateUnlimited, Plan: "Unlimited"} }

// Effective turns Parse's result into the limits that apply on cluster
// clusterID at now. A zero License with a nil error means no key.
func Effective(l License, parseErr error, clusterID string, now time.Time) Limits {
	switch {
	case parseErr != nil && !errors.Is(parseErr, ErrExpired):
		return Free("invalid")
	case l.Expires.IsZero():
		return Free("no key")
	case l.Cluster != "" && l.Cluster != clusterID:
		return Free("wrong cluster")
	}
	out := Limits{State: StateActive, Plan: l.Plan, Account: l.Account, Nodes: l.Nodes, Projects: l.Projects, Expires: l.Expires}
	if now.Before(l.Expires) {
		return out
	}
	graceEnds := l.Expires.Add(Grace)
	if now.Before(graceEnds) {
		out.State = StateGrace
		out.GraceEnds = graceEnds
		return out
	}
	free := Free("expired")
	free.Expires = l.Expires
	free.Account = l.Account
	return free
}

// EffectiveKey parses key (empty means no key) and returns its limits.
func EffectiveKey(key string, pub ed25519.PublicKey, clusterID string, now time.Time) (License, Limits, error) {
	if strings.TrimSpace(key) == "" {
		return License{}, Free("no key"), nil
	}
	l, err := Parse(key, pub, now)
	return l, Effective(l, err, clusterID, now), err
}
