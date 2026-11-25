// Package beacon lets agents find their control plane on the local network
// when its address changes (DHCP, another Wi-Fi). The control plane answers
// mDNS queries for _haco._tcp.local. with its host ID, the SHA-256
// fingerprint of its agent TLS certificate, its addresses and its agent
// port. An agent asks, keeps only the answer whose fingerprint matches the
// one saved in its credential, and connects there; the fingerprint is
// checked again on the TLS handshake, so a look-alike answer can't take a
// node over.
//
// Only what haco needs of mDNS is here: one PTR question, answered with
// PTR, SRV, TXT and A records. Replies go straight back to the asker
// ("legacy unicast", RFC 6762 §6.7), since the asker uses its own port.
// mDNS stays on one network segment: it does not cross VLANs, guest Wi-Fi
// isolation or most VPNs.
package beacon

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/miekg/dns"
	"golang.org/x/sys/unix"
)

// ServiceName is the DNS-SD service type haco control planes announce.
const ServiceName = "_haco._tcp.local."

var mdnsGroup = &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: 5353}

// Record is one control plane as announced.
type Record struct {
	HostID      string
	Fingerprint string
	Addrs       []string // IPv4 addresses it serves agents on
	Port        int      // its agent HTTPS port
}

// URLs are the agent endpoints to try, in address order.
func (r Record) URLs() []string {
	out := make([]string, 0, len(r.Addrs))
	for _, a := range r.Addrs {
		out = append(out, "https://"+net.JoinHostPort(a, strconv.Itoa(r.Port)))
	}
	return out
}

// label turns a host ID into one DNS label (node IDs already are, but stay
// safe against dots and length).
func label(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '.' || r == ' ' {
			return '-'
		}
		return r
	}, s)
	if len(s) > 63 {
		s = s[:63]
	}
	if s == "" {
		s = "haco"
	}
	return s
}

func instance(r Record) string { return label(r.HostID) + "." + ServiceName }

// Query is the question an agent multicasts.
func Query() *dns.Msg {
	m := new(dns.Msg)
	m.SetQuestion(ServiceName, dns.TypePTR)
	m.RecursionDesired = false
	return m
}

// asksForUs reports whether q has a question this control plane answers.
func asksForUs(q *dns.Msg, rec Record) bool {
	if q.Response {
		return false
	}
	for _, question := range q.Question {
		name := strings.ToLower(question.Name)
		if (name == ServiceName && (question.Qtype == dns.TypePTR || question.Qtype == dns.TypeANY)) ||
			name == strings.ToLower(instance(rec)) {
			return true
		}
	}
	return false
}

// Answer builds the reply to q, or nil when q is not for haco.
func Answer(q *dns.Msg, rec Record) *dns.Msg {
	if !asksForUs(q, rec) {
		return nil
	}
	const ttl = 10 // seconds; addresses are what this exists to track
	inst := instance(rec)
	host := label(rec.HostID) + ".local."
	m := new(dns.Msg)
	m.SetReply(q)
	m.Authoritative = true
	m.Answer = append(m.Answer,
		&dns.PTR{Hdr: dns.RR_Header{Name: ServiceName, Rrtype: dns.TypePTR, Class: dns.ClassINET, Ttl: ttl}, Ptr: inst},
		&dns.SRV{Hdr: dns.RR_Header{Name: inst, Rrtype: dns.TypeSRV, Class: dns.ClassINET, Ttl: ttl}, Port: uint16(rec.Port), Target: host},
		&dns.TXT{Hdr: dns.RR_Header{Name: inst, Rrtype: dns.TypeTXT, Class: dns.ClassINET, Ttl: ttl}, Txt: []string{
			"v=1",
			"id=" + rec.HostID,
			"fp=" + rec.Fingerprint,
			"port=" + strconv.Itoa(rec.Port),
			"addr=" + strings.Join(rec.Addrs, ","),
		}},
	)
	for _, a := range rec.Addrs {
		if ip := net.ParseIP(a).To4(); ip != nil {
			m.Extra = append(m.Extra, &dns.A{Hdr: dns.RR_Header{Name: host, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: ttl}, A: ip})
		}
	}
	return m
}

// Parse reads the control planes a reply announces. from, the reply's
// source address, is added when the TXT record lists no address.
func Parse(m *dns.Msg, from string) []Record {
	var out []Record
	for _, rr := range append(append([]dns.RR{}, m.Answer...), m.Extra...) {
		txt, ok := rr.(*dns.TXT)
		if !ok || !strings.HasSuffix(strings.ToLower(txt.Hdr.Name), "."+ServiceName) {
			continue
		}
		var r Record
		for _, kv := range txt.Txt {
			k, v, _ := strings.Cut(kv, "=")
			switch k {
			case "id":
				r.HostID = v
			case "fp":
				r.Fingerprint = strings.ToLower(v)
			case "port":
				r.Port, _ = strconv.Atoi(v)
			case "addr":
				for _, a := range strings.Split(v, ",") {
					if ip := net.ParseIP(strings.TrimSpace(a)); ip != nil {
						r.Addrs = append(r.Addrs, ip.String())
					}
				}
			}
		}
		if len(r.Addrs) == 0 && from != "" {
			r.Addrs = []string{from}
		}
		if r.Fingerprint != "" && r.Port > 0 && len(r.Addrs) > 0 {
			out = append(out, r)
		}
	}
	return out
}

// Announce answers queries for rec until ctx ends. It shares port 5353
// with the system's own mDNS responder (Bonjour, Avahi).
func Announce(ctx context.Context, rec func() Record) error {
	conn, err := net.ListenMulticastUDP("udp4", nil, mdnsGroup)
	if err != nil {
		return fmt.Errorf("listen for mDNS queries: %w", err)
	}
	go func() {
		<-ctx.Done()
		conn.Close()
	}()
	buf := make([]byte, 9000)
	for {
		n, src, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if errors.Is(err, net.ErrClosed) {
				return err
			}
			continue
		}
		q := new(dns.Msg)
		if q.Unpack(buf[:n]) != nil {
			continue
		}
		reply := Answer(q, rec())
		if reply == nil {
			continue
		}
		packed, err := reply.Pack()
		if err != nil {
			continue
		}
		dst := mdnsGroup
		if src.Port != mdnsGroup.Port {
			dst = src // legacy unicast: the asker listens on its own port
		}
		_, _ = conn.WriteToUDP(packed, dst)
	}
}

// Browse asks for haco control planes and collects the answers that
// arrive within wait, one Record per fingerprint.
func Browse(ctx context.Context, wait time.Duration) ([]Record, error) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero})
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	packed, err := Query().Pack()
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(wait)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	// Ask twice: a single datagram on Wi-Fi is easily lost.
	if err := sendEverywhere(conn, packed); err != nil {
		return nil, fmt.Errorf("send mDNS query: %w", err)
	}
	resent := false
	found := map[string]*Record{}
	buf := make([]byte, 9000)
	for time.Now().Before(deadline) && ctx.Err() == nil {
		step := time.Now().Add(250 * time.Millisecond)
		if step.After(deadline) {
			step = deadline
		}
		_ = conn.SetReadDeadline(step)
		n, src, err := conn.ReadFromUDP(buf)
		if err != nil {
			if !resent && time.Until(deadline) < wait/2 {
				_ = sendEverywhere(conn, packed)
				resent = true
			}
			continue
		}
		m := new(dns.Msg)
		if m.Unpack(buf[:n]) != nil || !m.Response {
			continue
		}
		for _, r := range Parse(m, src.IP.String()) {
			if cur, ok := found[r.Fingerprint]; ok {
				cur.Addrs = mergeAddrs(cur.Addrs, r.Addrs)
				continue
			}
			r := r
			found[r.Fingerprint] = &r
		}
	}
	out := make([]Record, 0, len(found))
	for _, r := range found {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].HostID < out[j].HostID })
	return out, nil
}

// sendEverywhere multicasts p out of every up, multicast-capable IPv4
// interface (a laptop often has Wi-Fi plus VPN or Docker bridges, and the
// default route may not be the LAN). It fails only when no send worked.
func sendEverywhere(conn *net.UDPConn, p []byte) error {
	var firstErr error
	sent := false
	ifaces, _ := net.Interfaces()
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagMulticast == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok || ipNet.IP.To4() == nil {
				continue
			}
			if err := setMulticastInterface(conn, ipNet.IP.To4()); err != nil {
				continue
			}
			if _, err := conn.WriteToUDP(p, mdnsGroup); err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			sent = true
			break // one address per interface is enough
		}
	}
	if sent {
		return nil
	}
	if _, err := conn.WriteToUDP(p, mdnsGroup); err == nil {
		return nil
	} else if firstErr == nil {
		firstErr = err
	}
	return firstErr
}

func setMulticastInterface(conn *net.UDPConn, ip net.IP) error {
	raw, err := conn.SyscallConn()
	if err != nil {
		return err
	}
	var sockErr error
	err = raw.Control(func(fd uintptr) {
		sockErr = unix.SetsockoptInet4Addr(int(fd), unix.IPPROTO_IP, unix.IP_MULTICAST_IF, [4]byte(ip.To4()))
	})
	if err != nil {
		return err
	}
	return sockErr
}

func mergeAddrs(a, b []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range append(append([]string{}, a...), b...) {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}
