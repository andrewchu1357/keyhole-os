package notify

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSendsAndTriesAgain(t *testing.T) {
	var busy atomic.Bool
	got := make(chan [3]string, 10)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if busy.Load() {
			w.WriteHeader(503)
			return
		}
		b, _ := io.ReadAll(r.Body)
		got <- [3]string{r.URL.Path, r.Header.Get("Title"), string(b)}
	}))
	defer srv.Close()
	to := ""
	s := &Sender{Conf: func() (string, string) { return to, "Attic Pi" }}
	if s.Send("hello") == nil {
		t.Error("sent without an address")
	}
	to = srv.URL + "/topic"
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go s.Run(ctx)
	if err := s.Send("  It's 31 °C  "); err != nil {
		t.Fatal(err)
	}
	select {
	case m := <-got:
		if m != [3]string{"/topic", "Attic Pi", "It's 31 °C"} {
			t.Errorf("%q", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("it never came")
	}
	busy.Store(true)
	_ = s.Send("later")
	for range 100 {
		if n, why, _ := s.State(); n == 1 && strings.Contains(why, "busy") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if n, why, _ := s.State(); n != 1 || strings.Contains(why, "topic") {
		t.Errorf("%d waiting, %q", n, why)
	}
	busy.Store(false)
	select {
	case m := <-got:
		if m[2] != "later" {
			t.Errorf("%q", m)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("it wasn't tried again")
	}
}

func TestLimits(t *testing.T) {
	s := &Sender{Conf: func() (string, string) { return "http://127.0.0.1:1/", "x" }}
	for i := range 60 {
		if err := s.Send("again"); err != nil {
			t.Fatal(i, err)
		}
	}
	if s.Send("again") == nil {
		t.Error("no limit")
	}
	if n, _, _ := s.State(); n != most {
		t.Errorf("%d waiting", n)
	}
	s.Once("hot", time.Hour, "hot") // refused now, so it has to be said later
	s.dates = nil
	s.Once("hot", time.Hour, "hot")
	if last := s.queue[len(s.queue)-1].text; last != "hot" {
		t.Errorf("a warning was lost to the limit; the last one is %q", last)
	}
	s = &Sender{Conf: s.Conf}
	s.Once("hot", time.Hour, "hot")
	s.Once("hot", time.Hour, "hot")
	s.Once("full", time.Hour, "full")
	if n, _, _ := s.State(); n != 2 {
		t.Errorf("%d waiting instead of 2", n)
	}
	if s.Send(strings.Repeat("é", 5000)); len([]rune(s.queue[2].text)) != long {
		t.Error("a very long message went through whole")
	}
}

func TestShape(t *testing.T) {
	b, kind := shape("https://discord.com/api/webhooks/1/abc", "Pi", "@everyone <b>")
	if kind != "application/json" || !strings.Contains(string(b), `"parse":[]`) || !strings.Contains(string(b), "@everyone") {
		t.Errorf("%s %s", kind, b)
	}
	b, _ = shape("https://hooks.slack.com/services/x", "A & B", "<!channel>")
	if strings.Contains(string(b), "<!channel>") || !strings.Contains(string(b), `*A \u0026amp; B*`) {
		t.Errorf("%s", b)
	}
	if b, kind = shape("https://ntfy.sh/topic", "Pi", "hi"); string(b) != "hi" || kind != "text/plain; charset=utf-8" {
		t.Errorf("%s %s", kind, b)
	}
}
