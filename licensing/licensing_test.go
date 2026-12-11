package licensing

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"
)

// testPrivateKey is the private half of the default PublicKey. It exists
// only in tests; release builds replace PublicKey with the production key.
func testPrivateKey() ed25519.PrivateKey {
	seed := sha256.Sum256([]byte("haco license test key - never use in production"))
	return ed25519.NewKeyFromSeed(seed[:])
}

func testPub(t *testing.T) ed25519.PublicKey {
	t.Helper()
	pub, err := BuiltinPublicKey()
	if err != nil {
		t.Fatal(err)
	}
	return pub
}

var t0 = time.Date(2027, 1, 5, 12, 0, 0, 0, time.UTC)

func sign(t *testing.T, l License) string {
	t.Helper()
	k, err := Sign(l, testPrivateKey())
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestDefaultPublicKeyIsTheTestKey(t *testing.T) {
	if !testPrivateKey().Public().(ed25519.PublicKey).Equal(testPub(t)) {
		t.Fatal("default PublicKey does not match the test private key")
	}
}

func TestParseRoundTrip(t *testing.T) {
	want := License{ID: "lic_1", Account: "a@b.c", Plan: "Pro", Nodes: 10, Cluster: "c1", Issued: t0, Expires: t0.Add(30 * 24 * time.Hour)}
	got, err := Parse(sign(t, want), testPub(t), t0)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

// TestKeyVector pins the exact key text for a fixed payload, so the
// account web app's signer can check it produces byte-identical keys.
func TestKeyVector(t *testing.T) {
	l := License{ID: "lic_vector", Account: "vector@example.com", Plan: "Pro", Nodes: 10, Projects: 0, Cluster: "cluster-vector",
		Issued: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), Expires: time.Date(2027, 2, 8, 0, 0, 0, 0, time.UTC)}
	got := sign(t, l)
	const want = "haco1.eyJpZCI6ImxpY192ZWN0b3IiLCJhY2NvdW50IjoidmVjdG9yQGV4YW1wbGUuY29tIiwicGxhbiI6IlBybyIsIm5vZGVzIjoxMCwicHJvamVjdHMiOjAsImNsdXN0ZXIiOiJjbHVzdGVyLXZlY3RvciIsImlzc3VlZCI6IjIwMjctMDEtMDFUMDA6MDA6MDBaIiwiZXhwaXJlcyI6IjIwMjctMDItMDhUMDA6MDA6MDBaIn0."
	if !strings.HasPrefix(got, want) {
		t.Fatalf("payload changed:\n got %s\nwant prefix %s", got, want)
	}
	if _, err := Parse(got, testPub(t), l.Issued); err != nil {
		t.Fatal(err)
	}
}

func TestParseRejects(t *testing.T) {
	good := sign(t, License{Plan: "Pro", Expires: t0.Add(time.Hour)})
	parts := strings.Split(good, ".")
	otherSeed := sha256.Sum256([]byte("someone else"))
	forged, _ := Sign(License{Plan: "Pro", Nodes: 1000, Expires: t0.Add(time.Hour)}, ed25519.NewKeyFromSeed(otherSeed[:]))
	edited := strings.Replace(parts[1], parts[1][:4], "eyJp", 1) // still base64, different text
	for name, tc := range map[string]struct {
		key  string
		want error
	}{
		"empty":         {"", ErrMalformed},
		"wrong prefix":  {"haco2." + parts[1] + "." + parts[2], ErrMalformed},
		"two parts":     {parts[0] + "." + parts[1], ErrMalformed},
		"bad sig b64":   {parts[0] + "." + parts[1] + ".!!!", ErrMalformed},
		"other signer":  {forged, ErrBadSignature},
		"edited":        {parts[0] + "." + edited + "x." + parts[2], ErrBadSignature},
		"swapped sig":   {parts[0] + "." + strings.Split(forged, ".")[1] + "." + parts[2], ErrBadSignature},
		"no expiry key": {signNoExpiry(t), ErrMalformed},
	} {
		if _, err := Parse(tc.key, testPub(t), t0); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", name, err, tc.want)
		}
	}
}

// signNoExpiry signs a payload with no expiry by hand (Sign refuses one).
func signNoExpiry(t *testing.T) string {
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"plan":"Pro"}`))
	sig := ed25519.Sign(testPrivateKey(), []byte(payload))
	return "haco1." + payload + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestEffective(t *testing.T) {
	exp := t0.Add(24 * time.Hour)
	key := sign(t, License{Plan: "Pro", Account: "a@b.c", Nodes: 10, Cluster: "c1", Expires: exp})
	anyCluster := sign(t, License{Plan: "Deal", Nodes: 5, Projects: 4, Expires: exp})
	for name, tc := range map[string]struct {
		key     string
		cluster string
		now     time.Time
		state   State
		reason  string
		nodes   int
	}{
		"no key":                {"", "c1", t0, StateFree, "no key", FreeNodes},
		"garbage":               {"nope", "c1", t0, StateFree, "invalid", FreeNodes},
		"active":                {key, "c1", t0, StateActive, "", 10},
		"other cluster":         {key, "c2", t0, StateFree, "wrong cluster", FreeNodes},
		"any cluster":           {anyCluster, "zz", t0, StateActive, "", 5},
		"at expiry is grace":    {key, "c1", exp, StateGrace, "", 10},
		"grace last minute":     {key, "c1", exp.Add(Grace - time.Minute), StateGrace, "", 10},
		"grace over":            {key, "c1", exp.Add(Grace), StateFree, "expired", FreeNodes},
		"expired other cluster": {key, "c2", exp.Add(time.Hour), StateFree, "wrong cluster", FreeNodes},
	} {
		_, got, _ := EffectiveKey(tc.key, testPub(t), tc.cluster, tc.now)
		if got.State != tc.state || got.Reason != tc.reason || got.Nodes != tc.nodes {
			t.Errorf("%s: got %+v, want state %s reason %q nodes %d", name, got, tc.state, tc.reason, tc.nodes)
		}
	}
}

func TestEnforceSwitch(t *testing.T) {
	old := Enforce
	t.Cleanup(func() { Enforce = old })
	Enforce = ""
	if Enforced() {
		t.Fatal("limits must be off unless the build turns them on")
	}
	Enforce = "true"
	if !Enforced() {
		t.Fatal("Enforce=true must turn limits on")
	}
}

// FuzzSignatureCoversPayload: changing any byte of the payload text must
// break the signature (or the format), never yield a different license.
func FuzzSignatureCoversPayload(f *testing.F) {
	f.Add(0, byte('A'))
	f.Add(17, byte('z'))
	f.Fuzz(func(t *testing.T, pos int, b byte) {
		key := sign(t, License{Plan: "Pro", Nodes: 10, Expires: t0.Add(time.Hour)})
		parts := strings.Split(key, ".")
		p := []byte(parts[1])
		if pos < 0 {
			pos = -pos
		}
		pos %= len(p)
		if p[pos] == b {
			return
		}
		p[pos] = b
		_, err := Parse(parts[0]+"."+string(p)+"."+parts[2], testPub(t), t0)
		if err == nil {
			t.Fatalf("altered payload at %d accepted", pos)
		}
	})
}
