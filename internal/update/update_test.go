package update

import (
	"archive/tar"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var pub, priv, _ = ed25519.GenerateKey(nil)

var content = map[string]string{"kernel.img": "k6", "kernel7.img": "k7", "initramfs": "i6", "initramfs7": "i7",
	"system.sqfs": strings.Repeat("sys", 9999), "cmdline.txt": "quiet keyhole.slot=@SLOT@\n", "overlays/README": "x"}

type opts struct {
	key    ed25519.PrivateKey
	change func(*Manifest)
	bodies map[string]string // differs from the manifest
	stop   int               // leave out files after this many
}

func pack(o opts) io.Reader {
	m := Manifest{System: "keyhole", Version: "9.9.9"}
	for _, n := range []string{"kernel.img", "kernel7.img", "initramfs", "initramfs7", "system.sqfs", "cmdline.txt", "overlays/README"} {
		h := sha256.Sum256([]byte(content[n]))
		m.Files = append(m.Files, File{n, int64(len(content[n])), hex.EncodeToString(h[:])})
	}
	if o.change != nil {
		o.change(&m)
	}
	if o.key == nil {
		o.key = priv
	}
	mb, _ := json.Marshal(m)
	var b bytes.Buffer
	t := tar.NewWriter(&b)
	add := func(n, c string) {
		t.WriteHeader(&tar.Header{Name: n, Size: int64(len(c)), Mode: 0o644})
		io.WriteString(t, c)
	}
	add(ManifestName, string(mb))
	add(SignatureName, string(ed25519.Sign(o.key, mb)))
	for i, f := range m.Files {
		if o.stop > 0 && i >= o.stop {
			break
		}
		c := content[f.Name]
		if v, ok := o.bodies[f.Name]; ok {
			c = v
		}
		add(f.Name, c)
	}
	if o.stop == 0 {
		t.Close()
	}
	return &b
}

func rig(t *testing.T) *Updater {
	PublicKey = base64.StdEncoding.EncodeToString(pub)
	d := t.TempDir()
	os.MkdirAll(d+"/boot/a", 0o755)
	os.WriteFile(d+"/boot/a/kernel.img", []byte("old"), 0o644)
	os.WriteFile(d+"/boot/config.txt", []byte("gpu_mem=16\r\nos_prefix=a/\r\nmy_setting=1\r\n"), 0o644)
	return &Updater{Boot: d + "/boot", Slot: "a", State: d + "/update.json", WithRW: func(f func() error) error { return f() }}
}

func (u *Updater) get(p string) string {
	b, _ := os.ReadFile(filepath.Join(u.Boot, p))
	return string(b)
}

func TestInstallTrialKeep(t *testing.T) {
	u := rig(t)
	if _, err := u.Install(pack(opts{}), "0.1.0"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(u.get("config.txt"), "os_prefix=a/") {
		t.Fatal("the default changed before the new version was tried")
	}
	if u.get("tryboot.txt") != "gpu_mem=16\r\nos_prefix=b/\r\nmy_setting=1\r\n" {
		t.Fatalf("%q", u.get("tryboot.txt"))
	}
	if u.get("b/cmdline.txt") != "quiet keyhole.slot=b\n" || u.get("b/system.sqfs") != content["system.sqfs"] || u.get("a/kernel.img") != "old" {
		t.Fatal("wrong files")
	}
	// An ordinary restart before the owner starts it changes nothing.
	u.Settle()
	if u.Last().State != "ready" || u.get("tryboot.txt") == "" {
		t.Fatal("the waiting update was forgotten", u.Last())
	}
	if err := u.Begin(); err != nil {
		t.Fatal(err)
	}
	if u.Begin() == nil {
		t.Fatal("started twice")
	}
	// The Pi starts into b.
	n := &Updater{Boot: u.Boot, Slot: "b", State: u.State, WithRW: u.WithRW}
	n.Settle()
	if !n.OnTrial() || n.Last().State != "trying" {
		t.Fatal("should be on trial")
	}
	if _, err := n.Install(pack(opts{}), "x"); err == nil {
		t.Fatal("overwrote the only known-good copy during a trial")
	}
	if err := n.Keep(); err != nil {
		t.Fatal(err)
	}
	if n.OnTrial() || n.Last().State != "done" || !strings.Contains(u.get("config.txt"), "os_prefix=b/\r\nmy_setting=1") || u.get("tryboot.txt") != "" {
		t.Fatal("not kept", u.get("config.txt"))
	}
}

func TestRollback(t *testing.T) {
	u := rig(t)
	if u.Begin() == nil {
		t.Fatal("started an update that isn't there")
	}
	u.Install(pack(opts{}), "0.1.0")
	u.Begin()
	u.Settle() // came back up on a
	if u.OnTrial() || u.Last().State != "failed" || u.get("tryboot.txt") != "" {
		t.Fatal("rollback not noticed", u.Last())
	}
}

func TestRefusals(t *testing.T) {
	_, otherKey, _ := ed25519.GenerateKey(nil)
	for name, r := range map[string]io.Reader{
		"someone else's key": pack(opts{key: otherKey}),
		"changed file":       pack(opts{bodies: map[string]string{"kernel.img": "K6"}}),
		"changed length":     pack(opts{bodies: map[string]string{"kernel.img": "k6!"}}),
		"cut short":          pack(opts{stop: 3}),
		"escape":             pack(opts{change: func(m *Manifest) { m.Files[6].Name = "../config.txt" }}),
		"absolute":           pack(opts{change: func(m *Manifest) { m.Files[6].Name = "/etc/passwd" }}),
		"missing kernel":     pack(opts{change: func(m *Manifest) { m.Files = m.Files[1:] }}),
		"another system":     pack(opts{change: func(m *Manifest) { m.System = "other" }}),
		"not a tar":          strings.NewReader("hello"),
		"empty":              strings.NewReader(""),
	} {
		u := rig(t)
		if _, err := u.Install(r, "0.1.0"); err == nil {
			t.Errorf("%s: installed", name)
		}
		if u.get("tryboot.txt") != "" || !strings.Contains(u.get("config.txt"), "os_prefix=a/") || u.get("a/kernel.img") != "old" {
			t.Errorf("%s: left the card changed", name)
		}
		if _, err := os.Stat(u.Boot + "/b"); err == nil {
			t.Errorf("%s: left files behind", name)
		}
	}
	PublicKey = ""
	if _, err := rig(t).Install(pack(opts{}), ""); err != nil {
		t.Error("rig resets the key; expected success", err)
	}
}

// A second upload replaces the first. If it then fails, the first is gone too.
func TestFailedReplacement(t *testing.T) {
	u := rig(t)
	if _, err := u.Install(pack(opts{}), "0.1.0"); err != nil {
		t.Fatal(err)
	}
	if _, err := u.Install(strings.NewReader("not an update"), "0.1.0"); err == nil || u.Last().State != "ready" {
		t.Fatal("a file that isn't an update should leave the waiting one alone", u.Last())
	}
	if _, err := u.Install(pack(opts{stop: 3}), "0.1.0"); err == nil {
		t.Fatal("installed half an update")
	}
	if u.Begin() == nil || u.Last().State != "" || u.get("tryboot.txt") != "" {
		t.Fatal("still offers an update whose files are gone", u.Last())
	}
}

func TestSlot(t *testing.T) {
	if RunningSlot("quiet keyhole.slot=b x") != "b" || RunningSlot("quiet") != "a" || RunningSlot("keyhole.slot=bb") != "a" {
		t.Error("slot parsing")
	}
}
