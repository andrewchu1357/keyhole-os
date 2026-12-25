package sshd

import (
	"strings"
	"testing"
)

const good = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIMHk0kSjD0yW3Yc0x3m9Vn2M6b8m0k1zqGzWm9c5rYtJ"

func TestParse(t *testing.T) {
	k, err := Parse("  " + good + " me@desk at home \n")
	if err != nil || k.Key != good || k.Name != "me@desk at home" {
		t.Fatalf("%+v, %v", k, err)
	}
	if p := Print(k.Key); !strings.HasPrefix(p, "SHA256:") || len(p) != 50 {
		t.Errorf("fingerprint %q", p)
	}
	for what, bad := range map[string]string{
		"nothing":                "",
		"a word":                 "hello",
		"half a key":             good[:50],
		"two keys":               good + "\n" + good,
		"another kind":           strings.Replace(good, "ssh-ed25519", "ssh-dss", 1),
		"a kind that isn't it":   strings.Replace(good, "ssh-ed25519", "ssh-rsa", 1),
		"options in front":       `command="rm" ` + good,
		"not base64":             "ssh-ed25519 !!!!",
		"the private half":       "-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n-----END OPENSSH PRIVATE KEY-----",
		"a second line smuggled": good + " me\ncommand=\"x\" ssh-rsa AAAA",
	} {
		if k, err := Parse(bad); err == nil {
			t.Errorf("%s was accepted: %+v", what, k)
		}
	}
	if _, err := Parse("-----BEGIN OPENSSH PRIVATE KEY-----"); !strings.Contains(err.Error(), "never leave") {
		t.Errorf("no warning about a private key: %v", err)
	}
}
