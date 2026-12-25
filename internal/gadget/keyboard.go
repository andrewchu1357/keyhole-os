package gadget

import (
	"fmt"
	"slices"
	"strings"
	"syscall"
	"time"

	"keyhole/internal/config"
)

// reportDesc describes an ordinary keyboard, as in appendix B of the USB HID
// specification: a byte of modifiers, a spare byte, and six keys.
var reportDesc = []byte{
	0x05, 0x01, 0x09, 0x06, 0xa1, 0x01, 0x05, 0x07, 0x19, 0xe0, 0x29, 0xe7, 0x15, 0x00, 0x25, 0x01, 0x75, 0x01, 0x95, 0x08, 0x81, 0x02,
	0x95, 0x01, 0x75, 0x08, 0x81, 0x03, 0x95, 0x05, 0x75, 0x01, 0x05, 0x08, 0x19, 0x01, 0x29, 0x05, 0x91, 0x02, 0x95, 0x01, 0x75, 0x03,
	0x91, 0x03, 0x95, 0x06, 0x75, 0x08, 0x15, 0x00, 0x25, 0x65, 0x05, 0x07, 0x19, 0x00, 0x29, 0x65, 0x81, 0x00, 0xc0,
}

const (
	modCtrl  = 1
	modShift = 2
	modAlt   = 4
	modGUI   = 8
	modAltGr = 64
)

type stroke struct{ mod, key byte }

// A keyboard only says which key is pressed, not which letter is on it. So
// typing text needs to know how the computer thinks the keys are labelled.
// Each layout lists, for the keys in the order of places, what each gives by
// itself, with Shift, and with AltGr.
var places = []byte{
	0x35, 0x1e, 0x1f, 0x20, 0x21, 0x22, 0x23, 0x24, 0x25, 0x26, 0x27, 0x2d, 0x2e,
	0x14, 0x1a, 0x08, 0x15, 0x17, 0x1c, 0x18, 0x0c, 0x12, 0x13, 0x2f, 0x30,
	0x04, 0x16, 0x07, 0x09, 0x0a, 0x0b, 0x0d, 0x0e, 0x0f, 0x33, 0x34, 0x32,
	0x64, 0x1d, 0x1b, 0x06, 0x19, 0x05, 0x11, 0x10, 0x36, 0x37, 0x38,
}

type layout struct {
	plain, shift, altgr string // a space where there is nothing
	dead                string // keys that wait for the next one
}

// Layouts by name.
var layouts = map[string]layout{
	"us": {"`1234567890-=" + "qwertyuiop[]" + "asdfghjkl;'\\" + " zxcvbnm,./",
		"~!@#$%^&*()_+" + "QWERTYUIOP{}" + "ASDFGHJKL:\"|" + " ZXCVBNM<>?", "", ""},
	"uk": {"`1234567890-=" + "qwertyuiop[]" + "asdfghjkl;'#" + "\\zxcvbnm,./",
		"¬!\"£$%^&*()_+" + "QWERTYUIOP{}" + "ASDFGHJKL:@~" + "|ZXCVBNM<>?",
		"¦   €        " + "  é   úíó   " + "á           " + "           ", ""},
	"de": {"^1234567890ß´" + "qwertzuiopü+" + "asdfghjklöä#" + "<yxcvbnm,.-",
		"°!\"§$%&/()=?`" + "QWERTZUIOPÜ*" + "ASDFGHJKLÖÄ'" + ">YXCVBNM;:_",
		"  ²³   {[]}\\ " + "@ €        ~" + "            " + "|      µ   ", "^´`"},
	"fr": {"²&é\"'(-è_çà)=" + "azertyuiop^$" + "qsdfghjklmù*" + "<wxcvbn,;:!",
		" 1234567890°+" + "AZERTYUIOP¨£" + "QSDFGHJKLM%µ" + ">WXCVBN?./§",
		"  ~#{[|`\\^@]}" + "  €        ¤" + "            " + "           ", "^¨~`"},
	"es": {"º1234567890'¡" + "qwertyuiop`+" + "asdfghjklñ´ç" + "<zxcvbnm,.-",
		"ª!\"·$%&/()=?¿" + "QWERTYUIOP^*" + "ASDFGHJKLÑ¨Ç" + ">ZXCVBNM;:_",
		"\\|@#~€¬      " + "          []" + "          {}" + "           ", "`^´¨~"},
}

// GoodLayout reports whether a layout is known. "" means us.
func GoodLayout(name string) bool { _, ok := layouts[name]; return ok || name == "" }

// table turns a layout into the keys for each letter.
func table(name string) (keys map[rune]stroke, dead string) {
	l, ok := layouts[name]
	if !ok {
		l = layouts["us"]
	}
	m := map[rune]stroke{' ': {0, 0x2c}, '\n': {0, 0x28}, '\t': {0, 0x2b}}
	add := func(s string, mod byte) {
		for i, r := range []rune(s) {
			if _, have := m[r]; !have && r != ' ' {
				m[r] = stroke{mod, places[i]}
			}
		}
	}
	add(l.plain, 0)
	add(l.shift, modShift)
	add(l.altgr, modAltGr)
	if name == "" || name == "us" { // this key is somewhere else on a US keyboard
		m['\\'], m['|'] = stroke{0, 0x31}, stroke{modShift, 0x31}
	}
	return m, l.dead
}

// strokes works out how to type text.
func strokes(text, layout string) ([]stroke, error) {
	m, dead := table(layout)
	var out []stroke
	for _, r := range strings.ReplaceAll(text, "\r\n", "\n") {
		s, ok := m[r]
		if !ok {
			return nil, config.ErrInvalid(fmt.Sprintf("“%c” isn't on that keyboard.", r))
		}
		out = append(out, s)
		if strings.ContainsRune(dead, r) {
			out = append(out, stroke{0, 0x2c})
		}
	}
	return out, nil
}

var named = map[string]byte{
	"enter": 0x28, "return": 0x28, "esc": 0x29, "escape": 0x29, "backspace": 0x2a, "tab": 0x2b, "space": 0x2c, "capslock": 0x39,
	"printscreen": 0x46, "scrolllock": 0x47, "pause": 0x48, "insert": 0x49, "home": 0x4a, "pageup": 0x4b, "delete": 0x4c, "del": 0x4c, "end": 0x4d,
	"pagedown": 0x4e, "right": 0x4f, "left": 0x50, "down": 0x51, "up": 0x52, "menu": 0x65,
}

var mods = map[string]byte{"ctrl": modCtrl, "control": modCtrl, "shift": modShift, "alt": modAlt, "option": modAlt, "altgr": modAltGr,
	"win": modGUI, "windows": modGUI, "gui": modGUI, "super": modGUI, "cmd": modGUI, "command": modGUI, "meta": modGUI}

// combo reads something like ctrl+alt+delete.
func combo(text, layout string) (stroke, error) {
	var s stroke
	parts := strings.Split(strings.ToLower(strings.TrimSpace(text)), "+")
	if strings.HasSuffix(text, "++") || text == "+" { // the plus key itself
		parts = append(slices.DeleteFunc(parts, func(p string) bool { return p == "" }), "+")
	}
	m, _ := table(layout)
	for i, p := range parts {
		p = strings.TrimSpace(p)
		if b, ok := mods[p]; ok {
			s.mod |= b
			continue
		}
		if i != len(parts)-1 {
			return s, config.ErrInvalid(fmt.Sprintf("Keyhole doesn't know the key “%s”.", p))
		}
		if k, ok := named[p]; ok {
			s.key = k
			continue
		}
		var f int
		if n, _ := fmt.Sscanf(p, "f%d", &f); n == 1 && f >= 1 && f <= 12 && p == fmt.Sprintf("f%d", f) {
			s.key = 0x3a + byte(f) - 1
			continue
		}
		if r := []rune(p); len(r) == 1 {
			if k, ok := m[r[0]]; ok {
				s.mod |= k.mod
				s.key = k.key
				continue
			}
		}
		return s, config.ErrInvalid(fmt.Sprintf("Keyhole doesn't know the key “%s”.", p))
	}
	return s, nil
}

// Longest is how much can be typed at once.
const Longest = 10_000

var (
	errNoKeyboard = config.ErrInvalid("The USB keyboard is switched off. Turn it on under Network first.")
	errNobody     = config.ErrInvalid("No computer is listening. Check the USB cable, and that the computer is awake.")
)

// Type types text on the computer.
func (p *Port) Type(text string, c config.USB) error {
	if len(text) > Longest {
		return config.ErrInvalid("That's too much to type at once.")
	}
	s, err := strokes(text, c.Layout)
	if err != nil {
		return err
	}
	return p.press(s, c)
}

// Press presses keys together, such as ctrl+alt+delete. Several, separated by
// spaces, are pressed one after another.
func (p *Port) Press(text string, c config.USB) error {
	var all []stroke
	for _, t := range strings.Fields(text) {
		s, err := combo(t, c.Layout)
		if err != nil {
			return err
		}
		all = append(all, s)
	}
	if len(all) == 0 || len(all) > 100 {
		return config.ErrInvalid("Say which keys to press, such as ctrl+alt+delete.")
	}
	return p.press(all, c)
}

func (p *Port) press(all []stroke, c config.USB) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !c.Keyboard || !strings.Contains(p.parts, keys) {
		return errNoKeyboard
	}
	if p.kbd == 0 {
		fd, err := syscall.Open("/dev/hidg0", syscall.O_RDWR|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
		if err != nil {
			return errNoKeyboard
		}
		p.kbd = fd
	}
	send := func(mod, key byte) error {
		b := []byte{mod, 0, key, 0, 0, 0, 0, 0}
		for end := time.Now().Add(1500 * time.Millisecond); ; time.Sleep(2 * time.Millisecond) {
			_, err := syscall.Write(p.kbd, b)
			if err == nil {
				return nil
			}
			if err != syscall.EAGAIN || time.Now().After(end) {
				syscall.Close(p.kbd)
				p.kbd = 0
				return errNobody
			}
		}
	}
	for _, s := range all {
		if err := send(s.mod, s.key); err != nil {
			return err
		}
		if err := send(0, 0); err != nil { // let go, or the letter repeats
			return err
		}
	}
	return nil
}

// Check reports what would be wrong with typing text, without typing it.
func (p *Port) Check(text string, c config.USB) error {
	if !c.Keyboard {
		return errNoKeyboard
	}
	_, err := strokes(text, c.Layout)
	return err
}

// CheckKeys does the same for key combinations.
func (p *Port) CheckKeys(text string, c config.USB) error {
	if !c.Keyboard {
		return errNoKeyboard
	}
	for _, t := range strings.Fields(text) {
		if _, err := combo(t, c.Layout); err != nil {
			return err
		}
	}
	return nil
}
