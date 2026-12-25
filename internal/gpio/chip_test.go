package gpio

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"keyhole/internal/config"
)

// TestReports checks the kernel's reports of changes with a make-believe pin
// controller. It needs Linux's gpio-mockup driver, so tests/pins.py runs it on
// an emulated board.
func TestReports(t *testing.T) {
	chip, levels := os.Getenv("PINS_CHIP"), os.Getenv("PINS_LEVELS")
	if chip == "" {
		t.Skip("run by tests/pins.py")
	}
	h, err := open(chip)
	if err != nil {
		t.Fatal(err)
	}
	put := func(bcm int, v string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(levels, strconv.Itoa(bcm)), []byte(v), 0); err != nil {
			t.Fatal(err)
		}
	}
	for _, bcm := range []int{17, 22} {
		put(bcm, "1")
		if err := h.Set(bcm, config.Pin{Mode: "in"}); err != nil {
			t.Fatal(err)
		}
	}
	var told atomic.Int32
	heard := func(what string, limit time.Duration) {
		t.Helper()
		began := time.Now()
		for told.Load() == 0 {
			if time.Since(began) > limit {
				t.Errorf("%s: not noticed within %v", what, limit)
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Logf("%s: noticed after %v", what, time.Since(began))
		time.Sleep(60 * time.Millisecond)
		told.Store(0)
	}
	state := func() (edges, reports int, loud bool) {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.edges, h.reports, time.Now().Before(h.held[17].loud)
	}
	h.Watch("test", []int{17}, Quick, func() { told.Add(1) })
	time.Sleep(100 * time.Millisecond)
	told.Store(0)
	put(17, "0")
	heard("a push", 50*time.Millisecond)
	if e, n, _ := state(); e != works || n == 0 {
		t.Errorf("the kernel didn't report it: %d, %d reports", e, n)
	}
	if high, ok := h.Level(17); high || !ok {
		t.Error("still high")
	}
	put(17, "1")
	put(17, "0")
	heard("a flick", 50*time.Millisecond)
	put(22, "0") // nobody waits for this one
	time.Sleep(100 * time.Millisecond)
	if told.Load() != 0 {
		t.Error("told about a pin nobody asked about")
	}
	_, before, _ := state()
	time.Sleep(3 * time.Second)
	if _, n, _ := state(); n != before || told.Load() != 0 {
		t.Error("something came in while nothing changed")
	}

	// A loose wire: Keyhole stops listening to it, but still notices changes.
	wire, err := os.OpenFile(filepath.Join(levels, "17"), os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer wire.Close()
	began, i := time.Now(), 0
	for ; time.Since(began) < 5*time.Second; i++ {
		if _, err := wire.Write([]byte{'0' + byte(i&1)}); err != nil {
			t.Fatal(err)
		}
		if _, _, loud := state(); loud {
			t.Logf("called too busy after %d changes in %v", i, time.Since(began))
			break
		}
	}
	if _, n, loud := state(); !loud && runtime.NumCPU() > 1 { // with one, the make-believe controller only reports now and then
		t.Errorf("kept listening to a flood: %d changes, %d reports more", i, n-before)
	}
	put(17, "0")
	time.Sleep(100 * time.Millisecond)
	told.Store(0)
	put(17, "1")
	heard("a push on a busy pin", 200*time.Millisecond)

	// Another use of the pin, and back.
	if err := h.Set(17, config.Pin{Mode: "out"}); err != nil {
		t.Fatal(err)
	}
	if err := h.Set(17, config.Pin{Mode: "in"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	told.Store(0)
	_, before, _ = state()
	put(17, "0")
	put(17, "1")
	put(17, "0")
	heard("a push after the pin was something else", 50*time.Millisecond)
	if _, n, _ := state(); n == before {
		t.Error("not from the kernel")
	}
	h.Watch("test", nil, Quick, func() { told.Add(1) })
	put(17, "1")
	time.Sleep(100 * time.Millisecond)
	if told.Load() != 0 {
		t.Error("told although nobody waits any more")
	}
	if h.glancing != nil || h.held[17].events != nil {
		t.Error("still listening")
	}
}
