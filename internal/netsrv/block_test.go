package netsrv

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

func sampleList() string {
	var b strings.Builder
	b.WriteString("# a comment\n127.0.0.1 localhost\n127.0.0.1 localhost.localdomain\n0.0.0.0 0.0.0.0\n::1 ip6-localhost.example\n")
	b.WriteString("0.0.0.0 ads.example.com # with a note\n||tracker.example^\nplain.example.net\n0.0.0.0 bad_under.example.org\n<html>nope</html>\n")
	for i := range 200 {
		fmt.Fprintf(&b, "0.0.0.0 ad%d.filler.example\n", i)
	}
	return b.String()
}

func TestBlocker(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++; w.Write([]byte(sampleList())) }))
	defer srv.Close()
	b := &Blocker{Path: filepath.Join(t.TempDir(), "list"), URL: srv.URL}
	b.Refresh(context.Background())
	if hits != 0 || b.Blocked("ads.example.com") {
		t.Fatal("did something while switched off")
	}
	b.Set(true, []string{"fine.ads.example.com", "ad7.filler.example"}, []string{"chat.example", "games.fine.ads.example.com"})
	b.Refresh(context.Background())
	if n := b.Status().Names; n != 204 {
		t.Fatalf("%d names", n)
	}
	for name, want := range map[string]bool{
		"ads.example.com": true, "x.y.ads.example.com": true, "example.com": false, "example.net": false, "tracker.example": true,
		"plain.example.net": true, "notads.example.com": false, "bad_under.example.org": true, "localhost": false, "localhost.localdomain": false,
		"fine.ads.example.com": false, "very.fine.ads.example.com": false, "games.fine.ads.example.com": true, "chat.example": true, "web.chat.example": true,
		"ad7.filler.example": false, "ad8.filler.example": true, "ip6-localhost.example": false, "com": false, "": false,
	} {
		if got := b.Blocked(name); got != want {
			t.Errorf("Blocked(%q) = %v", name, got)
		}
	}
	b.Blocked("ads.example.com")
	if l := b.Lately(); l[0].Name != "ads.example.com" || l[0].Count != 2 {
		t.Errorf("lately: %+v", l)
	}
	b.Refresh(context.Background())
	if hits != 1 {
		t.Errorf("fetched %d times", hits)
	}
	// It comes back after a restart, without fetching.
	c := &Blocker{Path: b.Path, URL: srv.URL}
	c.Set(true, nil, nil)
	c.Refresh(context.Background())
	if hits != 1 || !c.Blocked("ads.example.com") || c.Status().Names != 204 {
		t.Error("the saved list wasn't used")
	}
	// A damaged file is noticed and fetched again.
	d, _ := os.ReadFile(b.Path)
	d[40] ^= 1
	os.WriteFile(b.Path, d, 0o600)
	e := &Blocker{Path: b.Path, URL: srv.URL}
	e.Set(true, nil, nil)
	if e.Status().Names != 0 {
		t.Error("used a damaged list")
	}
	e.Refresh(context.Background())
	if hits != 2 || !e.Blocked("ads.example.com") {
		t.Error("the damaged list wasn't replaced")
	}
	e.Set(false, nil, nil)
	if e.Blocked("ads.example.com") || e.Status().Names != 0 {
		t.Error("still on")
	}
}

func TestListed(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	b := &Blocker{Path: filepath.Join(t.TempDir(), "list")}
	for name, make := range map[string]func(i int) uint64{
		"spread":  func(int) uint64 { return r.Uint64() },
		"bunched": func(i int) uint64 { return uint64(i%3)<<62 | r.Uint64N(1<<30) },
		"close":   func(i int) uint64 { return 1<<63 + uint64(i)*2 },
		"ends":    func(i int) uint64 { return []uint64{0, 1<<64 - 1, r.Uint64()}[i%3] },
	} {
		for _, n := range []int{1, 2, 511, 512, 513, 1500, 40000} {
			var list []uint64
			for i := range n {
				list = append(list, make(i))
			}
			slices.Sort(list)
			list = slices.Compact(list)
			if err := save(b.Path, list, time.Now()); err != nil {
				t.Fatal(err)
			}
			if err := b.load(); err != nil || b.names != len(list) {
				t.Fatal(name, n, b.names, err)
			}
			for i := 0; i < len(list); i += 1 + len(list)/300 {
				for _, h := range []uint64{list[i], list[i] - 1, list[i] + 1, r.Uint64()} {
					if _, want := slices.BinarySearch(list, h); b.listed(h) != want {
						t.Fatalf("%s, %d of them: %#x should be %v", name, n, h, want)
					}
				}
			}
			for _, h := range []uint64{list[0], list[len(list)-1], 0, 1<<64 - 1} {
				if _, want := slices.BinarySearch(list, h); b.listed(h) != want {
					t.Fatalf("%s, %d of them: %#x at the end should be %v", name, n, h, want)
				}
			}
		}
	}
	if b.trouble != "" {
		t.Error(b.trouble)
	}
}

func BenchmarkListed(b *testing.B) {
	r := rand.New(rand.NewPCG(1, 2))
	var list []uint64
	for range 92000 {
		list = append(list, r.Uint64())
	}
	slices.Sort(list)
	k := &Blocker{Path: filepath.Join(b.TempDir(), "list")}
	if err := save(k.Path, list, time.Now()); err != nil {
		b.Fatal(err)
	}
	if err := k.load(); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for b.Loop() {
		k.listed(r.Uint64())
	}
}

func TestBlockerRefusesNonsense(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("<html>Please sign in to this Wi-Fi</html>"))
	}))
	defer srv.Close()
	b := &Blocker{Path: filepath.Join(t.TempDir(), "list"), URL: srv.URL}
	b.Set(true, nil, nil)
	b.Refresh(context.Background())
	if s := b.Status(); s.Trouble == "" || s.Names != 0 || s.Busy {
		t.Errorf("%+v", s)
	}
	if _, err := os.Stat(b.Path); err == nil {
		t.Error("saved it")
	}
}

func TestBlockedAnswer(t *testing.T) {
	b := &Blocker{Path: filepath.Join(t.TempDir(), "list")}
	b.Set(true, nil, []string{"ads.example.com"})
	d := &DNS{Self: netip.MustParseAddr("10.55.0.1"), IsUs: func(string) bool { return false }, Upstream: func() []string { return []string{"192.0.2.1"} }, Blocker: b,
		Lookup: func(n string) netip.Addr {
			if n == "nas.example.ts.net" {
				return netip.MustParseAddr("100.64.0.9")
			}
			return netip.Addr{}
		}}
	never := func(string, netip.Addr, []byte) ([]byte, error) { t.Error("passed it on"); return nil, os.ErrInvalid }
	ask := func(name string, typ dnsmessage.Type) (string, dnsmessage.RCode) {
		m := dnsmessage.Message{Header: dnsmessage.Header{ID: 7, RecursionDesired: true}, Questions: []dnsmessage.Question{{Name: dnsmessage.MustNewName(name), Type: typ, Class: dnsmessage.ClassINET}}}
		q, _ := m.Pack()
		var a dnsmessage.Message
		if err := a.Unpack(d.answer(q, netip.Addr{}, never)); err != nil {
			t.Fatal(err)
		}
		if len(a.Answers) == 0 {
			return "", a.RCode
		}
		return netip.AddrFrom4(a.Answers[0].Body.(*dnsmessage.AResource).A).String(), a.RCode
	}
	if a, c := ask("ADS.example.com.", dnsmessage.TypeA); a != "0.0.0.0" || c != dnsmessage.RCodeSuccess {
		t.Error(a, c)
	}
	if a, c := ask("ads.example.com.", dnsmessage.TypeAAAA); a != "" || c != dnsmessage.RCodeSuccess {
		t.Error(a, c)
	}
	if _, c := ask("use-application-dns.net.", dnsmessage.TypeA); c != dnsmessage.RCodeNameError {
		t.Error("browsers would go around it:", c)
	}
	if a, _ := ask("nas.example.ts.net.", dnsmessage.TypeA); a != "100.64.0.9" {
		t.Error(a)
	}
}

func TestFilter(t *testing.T) {
	filter := "127.0.0.1:5335"
	d := &DNS{Self: netip.MustParseAddr("10.55.0.1"), IsUs: func(n string) bool { return n == "keyhole" }, Upstream: func() []string { return []string{"192.0.2.1"} },
		Filter: func() string { return filter }}
	var asked []string
	down := false
	fwd := func(server string, as netip.Addr, q []byte) ([]byte, error) {
		asked = append(asked, server+" "+as.String())
		if server == filter && down {
			return nil, os.ErrDeadlineExceeded
		}
		return append([]byte(nil), q...), nil
	}
	m := dnsmessage.Message{Header: dnsmessage.Header{ID: 7}, Questions: []dnsmessage.Question{{Name: dnsmessage.MustNewName("example.com."), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}}}
	q, _ := m.Pack()
	d.answer(q, netip.MustParseAddr("10.55.0.23"), fwd)
	if len(asked) != 1 || asked[0] != "127.0.0.1:5335 127.55.0.23" {
		t.Error(asked)
	}
	down, asked = true, nil
	if d.answer(q, netip.MustParseAddr("10.55.0.23"), fwd) == nil || len(asked) != 2 || asked[1] != "192.0.2.1 invalid IP" {
		t.Error("a broken filter took the internet with it:", asked)
	}
}
