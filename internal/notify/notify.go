// Package notify tells the owner's phone when something happens, as there is
// no screen to look at. Messages go to an address the owner picks: a topic on
// ntfy.sh or an ntfy server of their own, a Discord or Slack channel, or
// anything else that takes a POST.
package notify

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"

	"keyhole/internal/config"
)

const (
	most = 30             // messages waiting, before the oldest is dropped
	old  = 12 * time.Hour // a message that couldn't be sent for this long isn't news
	long = 2000           // characters in one
)

// ErrOff means the owner hasn't said where messages should go.
var ErrOff = config.ErrInvalid("Notifications aren't set up. Do that on the System page.")

type message struct {
	text string
	at   time.Time
}

// Sender passes messages on, holding on to them while there is no internet.
type Sender struct {
	Conf   func() (url, name string)
	Client http.Client

	mu    sync.Mutex
	queue []message
	kick  chan struct{}
	said  map[string]time.Time
	last  time.Time
	err   string
	dates []time.Time // when the latest were asked for
}

func (s *Sender) init() {
	if s.kick == nil {
		s.kick, s.said = make(chan struct{}, 1), map[string]time.Time{}
	}
}

// Send queues a message.
func (s *Sender) Send(text string) error {
	if to, _ := s.Conf(); to == "" {
		return ErrOff
	}
	text = strings.TrimSpace(strings.ToValidUTF8(text, "?"))
	if text == "" {
		return config.ErrInvalid("There is nothing to send.")
	}
	if r := []rune(text); len(r) > long {
		text = string(r[:long-1]) + "…"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.init()
	// A script in a tight loop shouldn't get its owner banned.
	now := time.Now()
	for len(s.dates) > 0 && now.Sub(s.dates[0]) > time.Hour {
		s.dates = s.dates[1:]
	}
	if len(s.dates) >= 60 {
		return config.ErrInvalid("That's 60 messages in an hour, which is the limit.")
	}
	s.dates = append(s.dates, now)
	if s.queue = append(s.queue, message{text, now}); len(s.queue) > most {
		s.queue = s.queue[1:]
	}
	select {
	case s.kick <- struct{}{}:
	default:
	}
	return nil
}

// Once sends a message, unless one with the same key went out less than every
// ago. It keeps quiet when notifications are off.
func (s *Sender) Once(key string, every time.Duration, text string) {
	s.mu.Lock()
	s.init()
	last, ok := s.said[key]
	fresh := ok && time.Since(last) < every
	if !fresh {
		s.said[key] = time.Now()
	}
	s.mu.Unlock()
	if !fresh && s.Send(text) != nil { // the limit was reached, so it's still to be said
		s.mu.Lock()
		delete(s.said, key)
		s.mu.Unlock()
	}
}

// State says how many messages are waiting, why, and when one last got through.
func (s *Sender) State() (waiting int, err string, last time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.queue), s.err, s.last
}

// Run sends what is queued until ctx ends.
func (s *Sender) Run(ctx context.Context) {
	s.mu.Lock()
	s.init()
	s.mu.Unlock()
	fails := 0
	for {
		s.mu.Lock()
		for len(s.queue) > 0 && time.Since(s.queue[0].at) > old {
			s.queue = s.queue[1:]
		}
		var m message
		if len(s.queue) > 0 {
			m = s.queue[0]
		}
		s.mu.Unlock()

		wait := time.Hour
		if m.text != "" {
			err := s.Try(ctx, m.text)
			var no refused
			switch {
			case err == nil || errors.As(err, &no): // a message it won't have now, it won't have later
				s.mu.Lock()
				if len(s.queue) > 0 && s.queue[0] == m {
					s.queue = s.queue[1:]
				}
				s.mu.Unlock()
				fails, wait = 0, time.Second
			default:
				fails = min(fails+1, 6)
				wait = time.Duration(5<<fails) * time.Second // 10 seconds to 5 minutes
			}
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-s.kick:
			t.Stop()
			if fails > 0 { // the news doesn't make the network any better
				select {
				case <-ctx.Done():
					return
				case <-time.After(5 * time.Second):
				}
			}
		case <-t.C:
		}
	}
}

// refused is an answer that trying again won't change.
type refused struct{ error }

// Try sends one message now.
func (s *Sender) Try(ctx context.Context, text string) error {
	to, name := s.Conf()
	if to == "" {
		return ErrOff
	}
	err := s.post(ctx, to, name, text)
	s.mu.Lock()
	was := s.err
	if s.err = ""; err == nil {
		s.last = time.Now()
	} else {
		s.err = err.Error()
	}
	now := s.err
	s.mu.Unlock()
	if err != nil && was != now {
		log.Printf("notifications: %v", err)
	}
	return err
}

func (s *Sender) post(ctx context.Context, to, name, text string) error {
	ctx, stop := context.WithTimeout(ctx, 25*time.Second)
	defer stop()
	body, kind := shape(to, name, text)
	q, err := http.NewRequestWithContext(ctx, "POST", to, bytes.NewReader(body))
	if err != nil {
		return refused{errors.New("the address isn't right")}
	}
	q.Header.Set("Content-Type", kind)
	q.Header.Set("User-Agent", "Keyhole-OS")
	if strings.HasPrefix(kind, "text/") {
		q.Header.Set("Title", mime.QEncoding.Encode("utf-8", name)) // ntfy shows it in bold
	}
	a, err := s.Client.Do(q)
	if err != nil {
		return errors.New(why(err))
	}
	defer a.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(a.Body, 64<<10))
	switch c := a.StatusCode; {
	case c < 300:
		return nil
	case c == 429 || c >= 500:
		return fmt.Errorf("%s is too busy (%d)", q.URL.Hostname(), c)
	default:
		return refused{fmt.Errorf("%s refused it (%d). Check the address", q.URL.Hostname(), c)}
	}
}

// why says what went wrong without repeating the address, which is a secret.
func why(err error) string {
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	switch {
	case errors.As(err, &dns), errors.Is(err, syscall.ENETUNREACH):
		return "there is no internet, or the address isn't right"
	case errors.Is(err, syscall.ECONNREFUSED), errors.Is(err, syscall.EHOSTUNREACH):
		return "nothing answers at that address"
	case errors.Is(err, context.DeadlineExceeded):
		return "it took too long to answer"
	case errors.As(err, &cert):
		return "its certificate can't be trusted"
	}
	return "it can't be reached"
}

// shape writes a message the way the other end expects it.
func shape(to, name, text string) (body []byte, kind string) {
	u, err := url.Parse(to)
	if err != nil {
		return []byte(text), "text/plain; charset=utf-8"
	}
	host := strings.ToLower(u.Hostname())
	switch {
	case (host == "discord.com" || host == "discordapp.com") && strings.HasPrefix(u.Path, "/api/webhooks/"):
		body, _ = json.Marshal(map[string]any{"username": name, "content": text, "allowed_mentions": map[string]any{"parse": []string{}}})
		return body, "application/json"
	case host == "hooks.slack.com":
		safe := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
		body, _ = json.Marshal(map[string]string{"text": "*" + safe.Replace(name) + "*\n" + safe.Replace(text)})
		return body, "application/json"
	}
	return []byte(text), "text/plain; charset=utf-8"
}
