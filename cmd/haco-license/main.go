// Command haco-license makes signing keys and issues haco license keys.
// It is for the maintainer only: it is not built into any release archive
// (.goreleaser.yaml builds haco, agent and controlplane only).
//
//	haco-license keygen --out DIR
//	haco-license issue --key DIR/haco-license.key --account EMAIL --plan NAME \
//	    [--nodes N] [--projects N] (--days N | --expires 2027-03-01) [--cluster ID]
//
// Keep the private key off git and CI, with an offline backup. Release
// builds get the public key through -ldflags (licensing.PublicKey).
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/abhishek/hardware-aware-container-orchestrator/licensing"
)

func main() {
	if err := run(os.Args[1:], time.Now()); err != nil {
		fmt.Fprintln(os.Stderr, "haco-license:", err)
		os.Exit(1)
	}
}

func run(args []string, now time.Time) error {
	if len(args) == 0 {
		return errors.New("usage: haco-license keygen|issue|inspect [flags]")
	}
	switch args[0] {
	case "keygen":
		return keygen(args[1:])
	case "issue":
		key, err := issue(args[1:], now)
		if err != nil {
			return err
		}
		fmt.Println(key)
		return nil
	case "inspect":
		return inspect(args[1:], now)
	}
	return fmt.Errorf("unknown command %q", args[0])
}

func keygen(args []string) error {
	fs := flag.NewFlagSet("keygen", flag.ContinueOnError)
	out := fs.String("out", ".", "directory for haco-license.key and haco-license.pub")
	if err := fs.Parse(args); err != nil {
		return err
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	privPath := filepath.Join(*out, "haco-license.key")
	if _, err := os.Stat(privPath); err == nil {
		return fmt.Errorf("%s exists; refusing to overwrite a signing key", privPath)
	}
	if err := os.WriteFile(privPath, []byte(base64.StdEncoding.EncodeToString(priv.Seed())+"\n"), 0o600); err != nil {
		return err
	}
	pubText := base64.StdEncoding.EncodeToString(pub)
	if err := os.WriteFile(filepath.Join(*out, "haco-license.pub"), []byte(pubText+"\n"), 0o644); err != nil {
		return err
	}
	fmt.Printf("private key: %s (keep secret, back it up offline)\npublic key:  %s\n", privPath, pubText)
	fmt.Printf("release ldflag: -X github.com/abhishek/hardware-aware-container-orchestrator/licensing.PublicKey=%s\n", pubText)
	return nil
}

func loadPrivateKey(path string) (ed25519.PrivateKey, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("%s is not a haco-license private key", path)
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

func issue(args []string, now time.Time) (string, error) {
	fs := flag.NewFlagSet("issue", flag.ContinueOnError)
	keyPath := fs.String("key", "", "private key file from keygen")
	account := fs.String("account", "", "customer email")
	plan := fs.String("plan", "", "plan name shown to the customer")
	nodes := fs.Int("nodes", 0, "node limit (0 = unlimited)")
	projects := fs.Int("projects", 0, "project limit (0 = unlimited)")
	days := fs.Int("days", 0, "valid for this many days from now")
	expires := fs.String("expires", "", "valid until this date (YYYY-MM-DD, UTC) instead of --days")
	cluster := fs.String("cluster", "", "bind to this cluster id (empty = any cluster)")
	id := fs.String("id", "", "license id (default: random)")
	if err := fs.Parse(args); err != nil {
		return "", err
	}
	if *keyPath == "" || *account == "" || *plan == "" {
		return "", errors.New("--key, --account and --plan are required")
	}
	if *nodes < 0 || *projects < 0 {
		return "", errors.New("limits cannot be negative")
	}
	var exp time.Time
	switch {
	case *days > 0 && *expires == "":
		exp = now.UTC().Add(time.Duration(*days) * 24 * time.Hour).Truncate(time.Second)
	case *days == 0 && *expires != "":
		d, err := time.Parse("2006-01-02", *expires)
		if err != nil {
			return "", fmt.Errorf("--expires: %w", err)
		}
		exp = d.UTC()
	default:
		return "", errors.New("give exactly one of --days or --expires")
	}
	if !exp.After(now) {
		return "", errors.New("expiry is in the past")
	}
	priv, err := loadPrivateKey(*keyPath)
	if err != nil {
		return "", err
	}
	licID := *id
	if licID == "" {
		b := make([]byte, 8)
		_, _ = rand.Read(b)
		licID = fmt.Sprintf("lic_%x", b)
	}
	return licensing.Sign(licensing.License{
		ID: licID, Account: *account, Plan: *plan, Nodes: *nodes, Projects: *projects,
		Cluster: *cluster, Issued: now.UTC().Truncate(time.Second), Expires: exp,
	}, priv)
}

// inspect prints a key's payload and whether it checks against a public
// key (default: this build's).
func inspect(args []string, now time.Time) error {
	fs := flag.NewFlagSet("inspect", flag.ContinueOnError)
	pubText := fs.String("pub", licensing.PublicKey, "public key (base64)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: haco-license inspect [--pub KEY] <license-key>")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(*pubText))
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return errors.New("--pub is not an Ed25519 public key")
	}
	l, err := licensing.Parse(fs.Arg(0), ed25519.PublicKey(raw), now)
	if err != nil && !errors.Is(err, licensing.ErrExpired) {
		return err
	}
	fmt.Printf("id %s\naccount %s\nplan %s\nnodes %d\nprojects %d\ncluster %q\nissued %s\nexpires %s\n",
		l.ID, l.Account, l.Plan, l.Nodes, l.Projects, l.Cluster, l.Issued.Format(time.RFC3339), l.Expires.Format(time.RFC3339))
	if err != nil {
		fmt.Println("status: expired")
	} else {
		fmt.Println("status: valid")
	}
	return nil
}
