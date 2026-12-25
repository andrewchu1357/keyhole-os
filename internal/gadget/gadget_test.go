package gadget

import (
	"os"
	"path/filepath"
	"testing"

	"keyhole/internal/config"
)

func TestLayouts(t *testing.T) {
	for name, l := range layouts {
		for what, s := range map[string]string{"plain": l.plain, "shift": l.shift, "altgr": l.altgr} {
			if n := len([]rune(s)); n != len(places) && !(n == 0 && what == "altgr") {
				t.Errorf("%s %s has %d keys, not %d", name, what, n, len(places))
			}
		}
		// Everything a command line needs has to be there.
		const ascii = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789 \n\t!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~"
		if _, err := strokes(ascii, name); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	check := func(layout, text string, want ...stroke) {
		t.Helper()
		got, err := strokes(text, layout)
		if err != nil || len(got) != len(want) {
			t.Fatalf("%s %q: %v %v", layout, text, got, err)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Errorf("%s %q: %v, want %v", layout, text, got, want)
			}
		}
	}
	check("", "aA!\\", stroke{0, 4}, stroke{2, 4}, stroke{2, 0x1e}, stroke{0, 0x31})
	check("uk", "\"@#", stroke{2, 0x1f}, stroke{2, 0x34}, stroke{0, 0x32})
	check("de", "zy@", stroke{0, 0x1c}, stroke{0, 0x1d}, stroke{modAltGr, 0x14})
	check("de", "^", stroke{0, 0x35}, stroke{0, 0x2c})
	check("fr", "aq1", stroke{0, 0x14}, stroke{0, 4}, stroke{2, 0x1e})
	check("es", "ñ@", stroke{0, 0x33}, stroke{modAltGr, 0x1f})
	if _, err := strokes("日", "us"); err == nil {
		t.Error("typed what no key has")
	}
	if len(reportDesc) != 63 {
		t.Error("the keyboard's description should be 63 bytes, as in the specification")
	}
}

func TestCombo(t *testing.T) {
	for text, want := range map[string]stroke{
		"ctrl+alt+delete": {modCtrl | modAlt, 0x4c}, "Win+R": {modGUI, 0x15}, "enter": {0, 0x28}, "f12": {0, 0x45}, "cmd+space": {modGUI, 0x2c},
		"ctrl+shift+esc": {modCtrl | modShift, 0x29}, "ctrl++": {modCtrl | modShift, 0x2e}, "win": {modGUI, 0}, "?": {modShift, 0x38},
	} {
		if got, err := combo(text, "us"); err != nil || got != want {
			t.Errorf("%s: %v %v, want %v", text, got, err, want)
		}
	}
	for _, bad := range []string{"hello", "f13", "ctrl+hello", "a+b", "f1x"} {
		if _, err := combo(bad, "us"); err == nil {
			t.Errorf("took %q", bad)
		}
	}
}

func TestImages(t *testing.T) {
	d := t.TempDir()
	p := &Port{Files: filepath.Join(d, "files"), Data: d}
	os.Mkdir(p.Files, 0o755)
	put := func(name string, boot bool) {
		b := make([]byte, 8192)
		if boot {
			b[510], b[511] = 0x55, 0xaa
		}
		os.WriteFile(filepath.Join(p.Files, name), b, 0o644)
	}
	put("linux.iso", true)
	put("windows.ISO", false)
	put("disk.img", false)
	os.WriteFile(filepath.Join(p.Files, "tiny.img"), nil, 0o644)
	os.WriteFile(filepath.Join(d, "secret.img"), make([]byte, 8192), 0o644)
	os.Symlink("../secret.img", filepath.Join(p.Files, "link.img"))
	for name, cd := range map[string]bool{"linux.iso": false, "windows.ISO": true, "disk.img": false} {
		m := p.medium(config.USB{Drive: "image", Image: name})
		if m.path != filepath.Join(p.Files, name) || !m.ro || m.cd != cd {
			t.Errorf("%s: %+v", name, m)
		}
	}
	for _, bad := range []string{"tiny.img", "link.img", "../secret.img", "gone.img", ""} {
		if x, err := p.image(bad); err == nil {
			t.Errorf("%q gave %s", bad, x)
		}
	}
	if m := p.medium(config.USB{Drive: "drive"}); m.path != "" {
		t.Error("offered a drive that isn't there")
	}
}
