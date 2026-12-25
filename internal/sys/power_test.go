package sys

import (
	"testing"
	"time"
)

func TestWeakPower(t *testing.T) {
	m := &Meter{Data: t.TempDir()}
	fresh := func() Health {
		m.last = time.Time{}
		return m.Read()
	}
	m.Kernel("usb 1-1: new device")
	if h := fresh(); h.WeakPower || h.HadWeak {
		t.Error("a good supply was called weak")
	}
	m.Kernel("hwmon hwmon1: Undervoltage detected!")
	m.weak = m.weak.Add(-time.Minute)
	if h := fresh(); !h.WeakPower || !h.HadWeak {
		t.Errorf("a long dip: %+v", h)
	}
	m.Kernel("hwmon hwmon1: Voltage normalised")
	if h := fresh(); !h.WeakPower || !h.HadWeak {
		t.Errorf("a dip that only just ended: %+v", h)
	}
	m.weak = m.weak.Add(-10 * time.Second)
	if h := fresh(); h.WeakPower || !h.HadWeak {
		t.Errorf("a dip that is over: %+v", h)
	}
}

func TestKernelLine(t *testing.T) {
	at, text, ok := kernelLine("2,339,5140900,-;hwmon hwmon1: Undervoltage detected!\n SUBSYSTEM=hwmon\n")
	if !ok || at != 5140900*time.Microsecond || text != "hwmon hwmon1: Undervoltage detected!" {
		t.Error(at, text, ok)
	}
	for _, s := range []string{"", "6,1", "6,1,x,-;hi", "no marks at all"} {
		if _, _, ok := kernelLine(s); ok {
			t.Errorf("%q was accepted", s)
		}
	}
}

func TestMemory(t *testing.T) {
	const all = "MemTotal:         436684 kB\nMemFree:          391988 kB\nMemAvailable:     384000 kB\n"
	if a, b := memory(all, "MemTotal:"), memory(all, "MemAvailable:"); a != 436684*1024 || b != 384000*1024 {
		t.Error(a, b)
	}
	if memory(all, "SwapTotal:") != 0 {
		t.Error("made something up")
	}
}
