// Package sshd looks after the SSH server, for people who would rather use
// their own terminal or copy files with scp and rsync-like tools. It only
// lets in keys the owner has added: there is no password to guess.
package sshd

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"keyhole/internal/config"
	"keyhole/internal/helper"
)

// MaxKeys is how many keys can be added.
const MaxKeys = 20

var kinds = []string{"ssh-ed25519", "ssh-rsa", "ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521",
	"sk-ssh-ed25519@openssh.com", "sk-ecdsa-sha2-nistp256@openssh.com"}

// Parse reads what somebody pasted from a .pub file.
func Parse(text string) (config.SSHKey, error) {
	var k config.SSHKey
	text = strings.TrimSpace(text)
	if strings.Contains(text, "PRIVATE KEY") {
		return k, config.ErrInvalid("That is the private half of the key, which should never leave your computer. Use the file whose name ends in .pub.")
	}
	f := strings.Fields(text)
	if len(f) < 2 || strings.ContainsAny(text, "\r\n") && len(strings.Split(text, "\n")) > 1 {
		return k, config.ErrInvalid("That doesn't look like a public key. It is one long line that starts with something like ssh-ed25519.")
	}
	if !slices.Contains(kinds, f[0]) {
		return k, config.ErrInvalid("Keyhole can't use that kind of key. It takes ed25519, RSA and ECDSA keys.")
	}
	raw, err := base64.StdEncoding.DecodeString(f[1])
	if err != nil || len(raw) < 4 {
		return k, config.ErrInvalid("That key is incomplete. Copy the whole line from the .pub file.")
	}
	n := binary.BigEndian.Uint32(raw)
	if int(n) > len(raw)-4 || string(raw[4:4+n]) != f[0] || len(raw) < 4+int(n)+4+32 {
		return k, config.ErrInvalid("That key is incomplete. Copy the whole line from the .pub file.")
	}
	k.Key = f[0] + " " + f[1]
	if len(f) > 2 {
		k.Name = strings.Join(f[2:], " ")
	}
	return k, nil
}

// Print is a key's fingerprint, the way ssh shows it.
func Print(key string) string {
	f := strings.Fields(key)
	if len(f) < 2 {
		return ""
	}
	raw, err := base64.StdEncoding.DecodeString(f[1])
	if err != nil {
		return ""
	}
	h := sha256.Sum256(raw)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(h[:])
}

// Server is the SSH server.
type Server struct {
	Dir string // where this device's own key is kept, so it survives restarts
	Run string // a folder in memory

	h     helper.Helper
	mu    sync.Mutex
	print string
}

func (s *Server) hostKey() string { return filepath.Join(s.Dir, "ssh_host_ed25519") }

// Apply brings the server in line with the settings.
func (s *Server) Apply(c config.Config) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.h.Name = "ssh"
	if !c.SSH || len(c.SSHKeys) == 0 || !c.Claimed() {
		s.h.Stop()
		os.Remove(filepath.Join(s.Run, "authorized_keys"))
		return
	}
	if err := s.prepare(c); err != nil {
		log.Printf("ssh: %v", err)
		return
	}
	s.h.Keep(helper.Cmd{Path: "/usr/sbin/dropbear", Args: []string{"-F", "-E", "-s", "-T", "4", "-r", s.hostKey(), "-D", s.Run, "-p", "22"}, Line: tell})
}

// tell logs what matters: who came in, and what went wrong.
func tell(l string) {
	// "[785] Dec 25 15:34:12 Pubkey auth succeeded for ..."
	if f := strings.SplitN(l, " ", 5); len(f) == 5 && strings.HasPrefix(l, "[") {
		l = f[4]
	}
	if l != "Not backgrounding" && !strings.HasPrefix(l, "Child connection from") {
		log.Printf("ssh: %s", l)
	}
}

func (s *Server) prepare(c config.Config) error {
	if err := os.MkdirAll(s.Run, 0o700); err != nil {
		return err
	}
	if _, err := os.Stat(s.hostKey()); err != nil {
		tmp := s.hostKey() + ".new"
		os.Remove(tmp)
		if out, err := exec.Command("dropbearkey", "-t", "ed25519", "-f", tmp).CombinedOutput(); err != nil {
			log.Printf("ssh: %s", out)
			return err
		}
		if err := os.Rename(tmp, s.hostKey()); err != nil {
			return err
		}
		s.print = ""
	}
	var b strings.Builder
	for _, k := range c.SSHKeys {
		b.WriteString(k.Key + "\n")
	}
	// The server reads this at every sign-in, so no restart is needed.
	return config.WriteFile(filepath.Join(s.Run, "authorized_keys"), []byte(b.String()), 0o600)
}

// Running reports whether it takes connections, and why not. A Zero needs a
// second or two for that after it starts.
func (s *Server) Running() (bool, string) {
	_, on, _, note := s.h.State()
	return on && helper.Listening(22), note
}

// Fingerprint identifies this device to people connecting for the first time.
func (s *Server) Fingerprint() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.print == "" {
		out, err := exec.Command("dropbearkey", "-y", "-f", s.hostKey()).Output()
		if err != nil {
			return ""
		}
		for _, l := range strings.Split(string(out), "\n") {
			if strings.HasPrefix(l, "ssh-ed25519 ") {
				s.print = Print(l)
			}
		}
	}
	return s.print
}

// Forget throws away this device's key, so a new owner starts afresh.
func (s *Server) Forget() { os.Remove(s.hostKey()) }

// Close stops the server.
func (s *Server) Close() { s.h.Stop() }
