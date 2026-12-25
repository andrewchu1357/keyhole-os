// Package update installs new versions of Keyhole OS.
//
// The SD card has room for two copies of the system, "a" and "b". An update
// goes into whichever isn't running, and the Pi is then started into it once,
// using the firmware's one-shot "tryboot" flag. Only after the new version
// has shown it works does it become the default. If it hangs, crashes or
// loses power before that, the next start is the old version again.
package update

import (
	"archive/tar"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"

	"keyhole/internal/config"
)

// PublicKey checks that updates are genuine. Set when the system is built.
var PublicKey string

// File is one file in an update.
type File struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Manifest lists what an update contains. It is what gets signed.
type Manifest struct {
	System  string `json:"system"` // always "keyhole"
	Version string `json:"version"`
	Built   string `json:"built"`
	Files   []File `json:"files"`
}

// Names inside an update file.
const (
	ManifestName  = "manifest.json"
	SignatureName = "manifest.sig"
	SlotMark      = "@SLOT@" // replaced in cmdline.txt when installed
	maxManifest   = 64 << 10
)

// Record remembers an update across the restart.
type Record struct {
	From  string `json:"from"`
	To    string `json:"to"`
	State string `json:"state"` // ready, trying, done or failed
}

// Updater installs updates.
type Updater struct {
	Boot   string // mounted boot partition
	Slot   string // running copy: "a" or "b"
	State  string // path of the saved Record
	WithRW func(func() error) error

	mu   sync.Mutex
	busy bool
	done int64
	all  int64
}

var (
	safeName   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*(/[A-Za-z0-9][A-Za-z0-9._+-]*)?$`)
	prefixLine = regexp.MustCompile(`(?m)^os_prefix=[^\r\n]*`)

	errNotOurs = config.ErrInvalid("That isn't a Keyhole OS update, or it has been changed since it was made. Nothing was installed.")
)

// RunningSlot reads which copy the kernel was started from.
func RunningSlot(cmdline string) string {
	for _, f := range strings.Fields(cmdline) {
		if f == "keyhole.slot=b" {
			return "b"
		}
	}
	return "a"
}

func other(slot string) string {
	if slot == "a" {
		return "b"
	}
	return "a"
}

// Verify checks a manifest's signature and contents.
func Verify(manifest, sig []byte, publicKey string) (*Manifest, error) {
	key, err := base64.StdEncoding.DecodeString(publicKey)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return nil, config.ErrInvalid("This build of Keyhole OS has no update key, so it can't check updates.")
	}
	if !ed25519.Verify(key, manifest, sig) {
		return nil, errNotOurs
	}
	var m Manifest
	if err := json.Unmarshal(manifest, &m); err != nil || m.System != "keyhole" || m.Version == "" || len(m.Files) == 0 {
		return nil, errNotOurs
	}
	need := map[string]bool{"kernel.img": true, "kernel7.img": true, "initramfs": true, "initramfs7": true, "system.sqfs": true, "cmdline.txt": true}
	seen := map[string]bool{}
	for _, f := range m.Files {
		if !safeName.MatchString(f.Name) || f.Size < 0 || len(f.SHA256) != 64 || seen[f.Name] {
			return nil, errNotOurs
		}
		seen[f.Name] = true
		delete(need, f.Name)
	}
	if len(need) > 0 {
		return nil, errNotOurs
	}
	return &m, nil
}

// Progress reports bytes written so far and in total, while installing.
func (u *Updater) Progress() (busy bool, done, all int64) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.busy, u.done, u.all
}

// Install reads an update and puts it in the spare slot, ready for a trial
// restart. The running system isn't touched.
func (u *Updater) Install(r io.Reader, from string) (*Manifest, error) {
	u.mu.Lock()
	if u.busy {
		u.mu.Unlock()
		return nil, config.ErrInvalid("An update is already being installed.")
	}
	u.busy, u.done, u.all = true, 0, 0
	u.mu.Unlock()
	defer func() { u.mu.Lock(); u.busy = false; u.mu.Unlock() }()

	var m *Manifest
	err := u.WithRW(func() (err error) {
		m, err = u.install(r)
		return err
	})
	if err != nil {
		if errors.Is(err, syscall.ENOSPC) {
			err = config.ErrInvalid("There isn't room for the update.")
		}
		return nil, err
	}
	u.save(Record{From: from, To: m.Version, State: "ready"})
	log.Printf("update: %s is ready in slot %s", m.Version, other(u.Slot))
	return m, nil
}

func (u *Updater) install(r io.Reader) (*Manifest, error) {
	if u.OnTrial() {
		return nil, config.ErrInvalid("Keyhole is still checking the last update. Try again in a couple of minutes.")
	}
	t := tar.NewReader(r)
	small := func(name string, limit int64) ([]byte, error) {
		h, err := t.Next()
		if err != nil || h.Name != name || h.Size > limit {
			return nil, errNotOurs
		}
		b, err := io.ReadAll(t)
		if err != nil {
			return nil, errNotOurs
		}
		return b, nil
	}
	mb, err := small(ManifestName, maxManifest)
	if err != nil {
		return nil, err
	}
	sig, err := small(SignatureName, 128)
	if err != nil {
		return nil, err
	}
	m, err := Verify(mb, sig, PublicKey)
	if err != nil {
		return nil, err
	}
	var total int64
	for _, f := range m.Files {
		total += f.Size
	}
	u.mu.Lock()
	u.all = total
	u.mu.Unlock()

	slot := other(u.Slot)
	dir := filepath.Join(u.Boot, slot)
	u.Forget() // whatever was waiting there is about to be replaced
	os.Remove(filepath.Join(u.Boot, "tryboot.txt"))
	if err := os.RemoveAll(dir); err != nil {
		return nil, err
	}
	var fs syscall.Statfs_t
	if err := syscall.Statfs(u.Boot, &fs); err == nil && int64(fs.Bavail)*int64(fs.Bsize) < total+(4<<20) {
		return nil, config.ErrInvalid("There isn't room for the update.")
	}
	ok := false
	defer func() {
		if !ok {
			os.RemoveAll(dir)
		}
	}()
	for _, f := range m.Files {
		h, err := t.Next()
		if err != nil {
			return nil, config.ErrInvalid("The update file is incomplete. Nothing was installed.")
		}
		if h.Name != f.Name || h.Size != f.Size {
			return nil, errNotOurs
		}
		if err := u.writeFile(filepath.Join(dir, filepath.FromSlash(f.Name)), t, f); err != nil {
			return nil, err
		}
	}
	// Read everything back from the card itself, in case it is wearing out.
	syscall.Sync()
	_ = os.WriteFile("/proc/sys/vm/drop_caches", []byte("1"), 0o200)
	for _, f := range m.Files {
		sum, err := hashFile(filepath.Join(dir, filepath.FromSlash(f.Name)))
		if err != nil || sum != f.SHA256 {
			return nil, config.ErrInvalid("The SD card didn't store the update correctly. It may be wearing out. Nothing was installed.")
		}
	}
	cl := filepath.Join(dir, "cmdline.txt")
	b, err := os.ReadFile(cl)
	if err != nil || !bytes.Contains(b, []byte(SlotMark)) {
		return nil, errNotOurs
	}
	if err := config.WriteFile(cl, bytes.ReplaceAll(b, []byte(SlotMark), []byte(slot)), 0o644); err != nil {
		return nil, err
	}
	conf, err := os.ReadFile(filepath.Join(u.Boot, "config.txt"))
	if err != nil {
		return nil, err
	}
	next, err := pointAt(conf, slot)
	if err != nil {
		return nil, err
	}
	if err := config.WriteFile(filepath.Join(u.Boot, "tryboot.txt"), next, 0o644); err != nil {
		return nil, err
	}
	ok = true
	return m, nil
}

func (u *Updater) writeFile(path string, r io.Reader, f File) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	w, err := os.Create(path)
	if err != nil {
		return err
	}
	defer w.Close()
	h := sha256.New()
	buf := make([]byte, 128<<10)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			h.Write(buf[:n])
			if _, werr := w.Write(buf[:n]); werr != nil {
				return werr
			}
			u.mu.Lock()
			u.done += int64(n)
			u.mu.Unlock()
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return config.ErrInvalid("The update file is incomplete. Nothing was installed.")
		}
	}
	if hex.EncodeToString(h.Sum(nil)) != f.SHA256 {
		return errNotOurs
	}
	return w.Sync()
}

func hashFile(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.CopyBuffer(struct{ io.Writer }{h}, struct{ io.Reader }{f}, make([]byte, 128<<10)); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// pointAt rewrites config.txt to start a given slot, keeping any changes the
// owner has made to the rest of it.
func pointAt(conf []byte, slot string) ([]byte, error) {
	if !prefixLine.Match(conf) {
		return nil, errors.New("config.txt has no os_prefix line")
	}
	return prefixLine.ReplaceAll(conf, []byte("os_prefix="+slot+"/")), nil
}

// configured returns the slot config.txt starts by default.
func (u *Updater) configured() string {
	b, err := os.ReadFile(filepath.Join(u.Boot, "config.txt"))
	if err != nil {
		return u.Slot
	}
	l := prefixLine.Find(b)
	if s := strings.TrimSuffix(strings.TrimPrefix(string(l), "os_prefix="), "/"); s == "a" || s == "b" {
		return s
	}
	return u.Slot
}

// OnTrial reports whether the running system hasn't been made the default yet.
func (u *Updater) OnTrial() bool { return u.configured() != u.Slot }

// Begin notes that the next restart is into the waiting update.
func (u *Updater) Begin() error {
	r := u.Last()
	if r.State != "ready" || u.OnTrial() {
		return config.ErrInvalid("There is no update waiting.")
	}
	r.State = "trying"
	u.save(r)
	return nil
}

// Settle is called at start-up. It notices when an update was abandoned and
// the old version came back.
func (u *Updater) Settle() {
	r := u.Last()
	if r.State != "trying" || u.OnTrial() {
		return
	}
	r.State = "failed"
	log.Printf("update: %s didn't start properly; still on %s", r.To, r.From)
	u.save(r)
	_ = u.WithRW(func() error { return os.Remove(filepath.Join(u.Boot, "tryboot.txt")) })
}

// Keep makes the running system the default. Call it once things look good.
func (u *Updater) Keep() error {
	if !u.OnTrial() {
		return nil
	}
	err := u.WithRW(func() error {
		p := filepath.Join(u.Boot, "config.txt")
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if b, err = pointAt(b, u.Slot); err != nil {
			return err
		}
		if err := config.WriteFile(p, b, 0o644); err != nil {
			return err
		}
		os.Remove(filepath.Join(u.Boot, "tryboot.txt"))
		return nil
	})
	if err != nil {
		return fmt.Errorf("keeping the update: %w", err)
	}
	r := u.Last()
	r.State = "done"
	u.save(r)
	log.Printf("update: %s works and is now the default", r.To)
	return nil
}

// Last returns the most recent update, if any.
func (u *Updater) Last() Record {
	var r Record
	if b, err := os.ReadFile(u.State); err == nil {
		_ = json.Unmarshal(b, &r)
	}
	return r
}

func (u *Updater) save(r Record) {
	b, _ := json.Marshal(r)
	if err := config.WriteFile(u.State, b, 0o600); err != nil {
		log.Printf("update: %v", err)
	}
}

// Forget clears the record once the owner has seen it.
func (u *Updater) Forget() { os.Remove(u.State) }
