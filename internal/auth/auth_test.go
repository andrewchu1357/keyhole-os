package auth

import "testing"

func TestHash(t *testing.T) {
	h, err := Hash("correct horse")
	if err != nil || !Verify(h, "correct horse") || Verify(h, "correct horsf") || Verify("", "") || Verify("a$b$c$d", "x") {
		t.Fatal("password check is wrong", err)
	}
}

// From the IEEE 802.11i annex: the standard's own passphrase test vector.
func TestWifiKey(t *testing.T) {
	k, _ := WifiKey("IEEE", "password")
	if k != "f42c6fc52df0ebef9ebb4b90b38a5f902e83fe1b135a70e23aed762e9710a12e" {
		t.Fatal(k)
	}
}

func TestSessions(t *testing.T) {
	s := NewSessions()
	a, b := s.New(), s.New()
	if a == b || !s.Valid(a) || !s.Valid(b) || s.Valid("") || s.Valid("nope") {
		t.Fatal("session validity")
	}
	s.Drop(a)
	if s.Valid(a) || !s.Valid(b) {
		t.Fatal("drop")
	}
	for i := 0; i < maxSessions*2; i++ {
		s.New()
	}
	if len(s.m) > maxSessions {
		t.Fatal("unbounded sessions")
	}
	s.DropAll()
	if s.Valid(b) {
		t.Fatal("drop all")
	}
}

func TestAttemptSlowsDown(t *testing.T) {
	h, _ := Hash("right password")
	s := NewSessions()
	for i := 0; i < 5; i++ {
		if ok, wait := s.Attempt(h, "wrong"); ok || wait != 0 {
			t.Fatal("early tries should just fail", i, wait)
		}
	}
	if ok, wait := s.Attempt(h, "right password"); ok || wait == 0 {
		t.Fatal("guessing isn't slowed down")
	}
}
