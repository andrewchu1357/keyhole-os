package sys

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func card(t *testing.T, sectors int64, first [2]uint32, edit func([]byte)) string {
	p := filepath.Join(t.TempDir(), "card")
	b := make([]byte, 512)
	b[446+4] = 0x0c
	binary.LittleEndian.PutUint32(b[446+8:], first[0])
	binary.LittleEndian.PutUint32(b[446+12:], first[1])
	b[510], b[511] = 0x55, 0xaa
	if edit != nil {
		edit(b)
	}
	os.WriteFile(p, b, 0o600)
	os.Truncate(p, sectors*512)
	return p
}

// table reads just the partition table; the rest is gigabytes of nothing.
func table(p string) string {
	f, err := os.Open(p)
	if err != nil {
		return ""
	}
	defer f.Close()
	b := make([]byte, 512)
	f.Read(b)
	return string(b)
}

func TestAddStorage(t *testing.T) {
	const gib = 1 << 21
	p := card(t, 8*gib-100, [2]uint32{8192, 524288}, nil)
	if err := AddStorage(p); err != nil {
		t.Fatal(err)
	}
	b := []byte(table(p))
	start, size := binary.LittleEndian.Uint32(b[446+24:]), binary.LittleEndian.Uint32(b[446+28:])
	if start != 532480 || start+size > 8*gib-100 || size < 7*gib || b[446+20] != 0x83 {
		t.Errorf("start %d size %d type %x", start, size, b[446+20])
	}
	if binary.LittleEndian.Uint32(b[446+8:]) != 8192 {
		t.Error("the boot partition changed")
	}
	if AddStorage(p) == nil {
		t.Error("replaced an existing storage partition")
	}
}

func TestAddStorageRefuses(t *testing.T) {
	for name, p := range map[string]string{
		"no table":  card(t, 1<<21, [2]uint32{8192, 524288}, func(b []byte) { b[510] = 0 }),
		"full":      card(t, 532480+100, [2]uint32{8192, 524288}, nil),
		"truncated": card(t, 1000, [2]uint32{8192, 524288}, nil),
		"other use": card(t, 1<<22, [2]uint32{8192, 524288}, func(b []byte) { b[446+16*3+4] = 0x83 }),
	} {
		before := table(p)
		if AddStorage(p) == nil {
			t.Error("accepted:", name)
		}
		if table(p) != before {
			t.Error("changed the card anyway:", name)
		}
	}
}

func TestKind(t *testing.T) {
	for m, k := range map[string]string{"Raspberry Pi Zero Rev 1.3": "zero", "Raspberry Pi Zero W Rev 1.1": "zero-w",
		"Raspberry Pi Zero 2 W Rev 1.0": "zero-2-w"} {
		if kindOf(m) != k {
			t.Error(m, kindOf(m))
		}
	}
}

func TestHistory(t *testing.T) {
	h := &History{Meter: &Meter{Data: "/"}}
	if len(h.Points()) != 0 {
		t.Error("starts empty")
	}
	for i := 0; i < historySize+5; i++ {
		h.Add()
		h.points[i%historySize].Temp = int8(i % 100)
	}
	p := h.Points()
	if len(p) != historySize || p[0].Temp != 5 || p[len(p)-1].Temp != int8((historySize+4)%100) || p[0].Mem == 0 {
		t.Error(len(p), p[0], p[len(p)-1])
	}
}
