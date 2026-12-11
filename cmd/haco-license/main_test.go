package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/abhishek/hardware-aware-container-orchestrator/licensing"
)

func TestKeygenIssueParse(t *testing.T) {
	dir := t.TempDir()
	if err := keygen([]string{"--out", dir}); err != nil {
		t.Fatal(err)
	}
	if err := keygen([]string{"--out", dir}); err == nil {
		t.Fatal("keygen overwrote an existing key")
	}
	info, err := os.Stat(filepath.Join(dir, "haco-license.key"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("private key mode = %v, %v", info.Mode(), err)
	}
	pubText, _ := os.ReadFile(filepath.Join(dir, "haco-license.pub"))
	pub, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(string(pubText)))

	now := time.Date(2027, 1, 5, 0, 0, 0, 0, time.UTC)
	key, err := issue([]string{"--key", filepath.Join(dir, "haco-license.key"), "--account", "a@b.c", "--plan", "Pro",
		"--nodes", "10", "--days", "38", "--cluster", "c1"}, now)
	if err != nil {
		t.Fatal(err)
	}
	l, err := licensing.Parse(key, ed25519.PublicKey(pub), now)
	if err != nil {
		t.Fatal(err)
	}
	if l.Nodes != 10 || l.Projects != 0 || l.Cluster != "c1" || !l.Expires.Equal(now.Add(38*24*time.Hour)) || !strings.HasPrefix(l.ID, "lic_") {
		t.Fatalf("unexpected license %+v", l)
	}
	if _, err := issue([]string{"--key", filepath.Join(dir, "haco-license.key"), "--account", "a", "--plan", "P"}, now); err == nil {
		t.Fatal("issue without an expiry should fail")
	}
}
