package beacon

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/miekg/dns"
)

var cp = Record{HostID: "mac-studio", Fingerprint: strings.Repeat("ab", 32), Addrs: []string{"192.168.1.2", "10.0.0.5"}, Port: 8443}

func roundTrip(t *testing.T, m *dns.Msg) *dns.Msg {
	t.Helper()
	b, err := m.Pack()
	if err != nil {
		t.Fatal(err)
	}
	out := new(dns.Msg)
	if err := out.Unpack(b); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestAnswerCarriesIdentityAddressesAndPort(t *testing.T) {
	q := roundTrip(t, Query())
	reply := Answer(q, cp)
	if reply == nil {
		t.Fatal("no answer to the haco question")
	}
	if reply.Id != q.Id || !reply.Response || len(reply.Question) != 1 {
		t.Fatalf("a legacy-unicast reply must echo the ID and question: %+v", reply.MsgHdr)
	}
	got := Parse(roundTrip(t, reply), "192.168.1.2")
	if len(got) != 1 {
		t.Fatalf("parsed %d records", len(got))
	}
	r := got[0]
	if r.HostID != "mac-studio" || r.Fingerprint != cp.Fingerprint || r.Port != 8443 || strings.Join(r.Addrs, ",") != "192.168.1.2,10.0.0.5" {
		t.Fatalf("record = %+v", r)
	}
	if strings.Join(r.URLs(), " ") != "https://192.168.1.2:8443 https://10.0.0.5:8443" {
		t.Fatalf("urls = %v", r.URLs())
	}
}

func TestAnswerIgnoresOtherQuestions(t *testing.T) {
	q := new(dns.Msg)
	q.SetQuestion("_airplay._tcp.local.", dns.TypePTR)
	if Answer(q, cp) != nil {
		t.Fatal("answered someone else's service")
	}
	resp := Answer(Query(), cp)
	if Answer(resp, cp) != nil {
		t.Fatal("answered a response")
	}
}

func TestParseFallsBackToTheSenderAddress(t *testing.T) {
	noAddr := cp
	noAddr.Addrs = nil
	got := Parse(roundTrip(t, Answer(Query(), noAddr)), "192.168.7.9")
	if len(got) != 1 || strings.Join(got[0].Addrs, ",") != "192.168.7.9" {
		t.Fatalf("got %+v", got)
	}
}

func TestParseDropsIncompleteAnnouncements(t *testing.T) {
	m := new(dns.Msg)
	m.Response = true
	m.Answer = append(m.Answer, &dns.TXT{Hdr: dns.RR_Header{Name: "x." + ServiceName, Rrtype: dns.TypeTXT, Class: dns.ClassINET}, Txt: []string{"id=x", "port=8443"}})
	if got := Parse(m, "1.2.3.4"); len(got) != 0 {
		t.Fatalf("a record without a fingerprint was accepted: %+v", got)
	}
}

func TestLabelKeepsHostIDsUsable(t *testing.T) {
	if label("a.b c") != "a-b-c" || len(label(strings.Repeat("x", 80))) != 63 || label("") != "haco" {
		t.Fatal("label is not a safe DNS label")
	}
}

// End to end over the real network stack. Skipped where this machine
// cannot share port 5353 or multicast does not loop back (some CI hosts).
func TestAnnounceAndBrowseOverMulticast(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	listening := make(chan error, 1)
	go func() { listening <- Announce(ctx, func() Record { return cp }) }()
	select {
	case err := <-listening:
		t.Skipf("cannot listen for mDNS here: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	found, err := Browse(ctx, 1500*time.Millisecond)
	if err != nil {
		t.Skipf("cannot send mDNS here: %v", err)
	}
	for _, r := range found {
		if r.Fingerprint == cp.Fingerprint {
			if r.HostID != cp.HostID || r.Port != cp.Port {
				t.Fatalf("found %+v", r)
			}
			return
		}
	}
	t.Skipf("multicast does not loop back on this machine (found %d other records)", len(found))
}
