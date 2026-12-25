package apps

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"keyhole/internal/config"
)

func set(t *testing.T) *Set {
	t.Helper()
	d := t.TempDir()
	for name, text := range map[string]string{
		"good.json": `{"id":"good","name":"Good","uid":3001,"settings":[
			{"key":"user","label":"User name"},
			{"key":"password","label":"Password","kind":"password","hash":true,"needed":true},
			{"key":"token","label":"Token","kind":"password"},
			{"key":"bridge","label":"Other broker","kind":"host"},
			{"key":"mode","label":"Mode","kind":"choice","options":[["a","One"],["b","Two"]]}]}`,
		"good.sqfs":  "x",
		"root.json":  `{"id":"root","name":"Root","uid":0}`, // no app gets to be the administrator
		"root.sqfs":  "x",
		"alone.json": `{"id":"alone","name":"Alone","uid":3002}`, // its files are missing
		"other.json": `{"id":"../good","name":"Other","uid":3003}`,
		"other.sqfs": "x",
		"bad.json":   `{`,
	} {
		if err := os.WriteFile(filepath.Join(d, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s := &Set{Dir: d, Run: t.TempDir(), Data: t.TempDir(), Files: t.TempDir()}
	s.Open()
	return s
}

func TestOnlyProperApps(t *testing.T) {
	s := set(t)
	if l := s.List(nil); len(l) != 1 || l[0].ID != "good" || l[0].On || l[0].Running {
		t.Fatalf("%+v", l)
	}
	if err := s.Wipe("../../etc"); err == nil {
		t.Error("wiped something that isn't an app")
	}
}

func TestSettings(t *testing.T) {
	s := set(t)
	typed := map[string]string{"user": " me ", "password": "long enough", "token": "abc", "bridge": "192.168.1.20:1883", "mode": "b", "extra": "dropped"}
	got, err := s.Check("good", typed, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got["user"] != "me" || got["token"] != "abc" || got["mode"] != "b" || got["extra"] != "" {
		t.Errorf("%v", got)
	}
	if bcrypt.CompareHashAndPassword([]byte(got["password"]), []byte("long enough")) != nil {
		t.Error("the password isn't what was typed")
	}
	// Switching it off and on again, or restoring a backup, sends the stored
	// settings through here once more.
	again, err := s.Check("good", got, got)
	if err != nil || !maps.Equal(again, got) {
		t.Errorf("checking twice changed them: %v, %v", again, err)
	}
	kept, err := s.Check("good", map[string]string{"user": "you"}, got)
	if err != nil || kept["password"] != got["password"] || kept["token"] != "abc" || kept["user"] != "you" || kept["bridge"] != "" {
		t.Errorf("an empty password box should leave it as it was: %v, %v", kept, err)
	}
	for what, change := range map[string][2]string{
		"no password":       {"password", ""},
		"a short password":  {"password", "short"},
		"a very long one":   {"password", strings.Repeat("x", 73)},
		"two lines":         {"user", "me\nlistener 1884"},
		"a strange address": {"bridge", "host name; rm"},
		"a strange port":    {"bridge", "host:port"},
		"no such choice":    {"mode", "c"},
	} {
		m := maps.Clone(typed)
		m[change[0]] = change[1]
		if _, err := s.Check("good", m, nil); err == nil {
			t.Errorf("%s was accepted", what)
		}
	}
	if _, err := s.Check("root", nil, nil); err == nil {
		t.Error("an app that isn't here was accepted")
	}
	if l := s.List(map[string]config.App{"good": {Settings: got}}); l[0].Values["password"] != "" || !l[0].Set["password"] || l[0].Values["user"] != "me" {
		t.Errorf("the page is told too much or too little: %+v", l[0])
	}
}
