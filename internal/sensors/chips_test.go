package sensors

import (
	"errors"
	"math"
	"syscall"
	"testing"
	"time"
)

// fakeBus holds pretend chips that answer like the data sheets say.
type fakeBus map[byte]func(w, r []byte) error

func (f fakeBus) Tx(a byte, w, r []byte) error {
	d := f[a]
	if d == nil {
		return errors.New("nobody there")
	}
	return d(w, r)
}

// registers is a chip that is just memory. Each register holds a run of bytes.
func registers(m map[byte][]byte) func(w, r []byte) error {
	return func(w, r []byte) error {
		if len(w) == 1 {
			copy(r, m[w[0]])
		}
		return nil
	}
}

func words(v ...uint16) (out []byte) {
	for _, x := range v {
		out = le.AppendUint16(out, x)
	}
	return out
}

func near(t *testing.T, what string, got, want, by float64) {
	t.Helper()
	if math.Abs(got-want) > by {
		t.Errorf("%s: got %v, want %v", what, got, want)
	}
}

func find(b bus, a byte) (string, []sample) {
	for _, c := range chips {
		for _, x := range c.addrs {
			if x == a {
				if r := c.open(b, a); r != nil {
					s, err := r()
					if err != nil {
						return c.name + ": " + err.Error(), nil
					}
					return c.name, s
				}
			}
		}
	}
	return "", nil
}

func TestChips(t *testing.T) {
	pause = func(time.Duration) {}
	defer func() { pause = time.Sleep }()

	// The worked example in the BMP280 data sheet: 25.08 °C, 1006.53 hPa.
	neg := func(v int16) uint16 { return uint16(v) }
	cal := words(27504, 26435, neg(-1000), 36477, neg(-10685), 3024, 2855, 140, neg(-7), 15500, neg(-14600), 6000, 0)
	raw := []byte{0x65, 0x5a, 0xc0, 0x7e, 0xed, 0x00}
	b := fakeBus{0x76: registers(map[byte][]byte{0xd0: {0x58}, 0x88: cal, 0xf7: raw})}
	name, s := find(b, 0x76)
	if name != "BMP280" || len(s) != 2 {
		t.Fatal(name, s)
	}
	near(t, "BMP280 temperature", s[0].value, 25.08, 0.01)
	near(t, "BMP280 pressure", s[1].value, 1006.53, 0.02)

	// The same with humidity: calibration from a real BME280.
	cal[25] = 75
	b = fakeBus{0x77: registers(map[byte][]byte{0xd0: {0x60}, 0x88: cal, 0xe1: {0x6a, 0x01, 0x00, 0x14, 0x2e, 0x03, 0x1e}, 0xf7: append(raw, 0x6e, 0x8f)})}
	name, s = find(b, 0x77)
	if name != "BME280" || len(s) != 3 || s[2].value < 20 || s[2].value > 80 {
		t.Fatal(name, s)
	}

	crc := func(init byte, hi, lo byte) []byte { return []byte{hi, lo, crc8(init, []byte{hi, lo})} }
	if c := crc8(0xff, []byte{0xbe, 0xef}); c != 0x92 { // the example in Sensirion's data sheets
		t.Fatalf("crc %x", c)
	}
	var last []byte
	b = fakeBus{0x44: func(w, r []byte) error {
		if len(w) > 0 {
			last = w
		}
		if len(w) == 2 && w[0] == 0xf3 {
			copy(r, crc(0xff, 0x80, 0x10))
		} else if len(w) == 0 && last[0] == 0x24 {
			copy(r, append(crc(0xff, 0x66, 0x66), crc(0xff, 0x80, 0x00)...))
		}
		return nil
	}}
	name, s = find(b, 0x44)
	if name != "SHT3x" {
		t.Fatal(name)
	}
	near(t, "SHT3x temperature", s[0].value, 25, 0.01)
	near(t, "SHT3x humidity", s[1].value, 50, 0.01)

	b = fakeBus{0x45: func(w, r []byte) error {
		if len(w) == 2 {
			return errors.New("refused")
		}
		if len(w) == 0 {
			copy(r, append(crc(0xff, 0x66, 0x66), crc(0xff, 0x80, 0x00)...))
		}
		return nil
	}}
	if name, s = find(b, 0x45); name != "SHT4x" {
		t.Fatal(name)
	}
	near(t, "SHT4x humidity", s[1].value, 56.5, 0.01)

	aht := []byte{0x1c, 0x80, 0x00, 0x06, 0x00, 0x00, 0}
	aht[6] = crc8(0xff, aht[:6])
	b = fakeBus{0x38: func(w, r []byte) error { copy(r, aht); return nil }}
	if name, s = find(b, 0x38); name != "AHT20" {
		t.Fatal(name)
	}
	near(t, "AHT20 temperature", s[0].value, 25, 0.01)
	near(t, "AHT20 humidity", s[1].value, 50, 0.01)

	b = fakeBus{0x40: func(w, r []byte) error { copy(r, crc(0, 0x68, 0x3a)); return nil }} // the CRC example in the data sheet is 7C
	if x := crc(0, 0x68, 0x3a); x[2] != 0x7c {
		t.Fatalf("crc %x", x[2])
	}
	if name, s = find(b, 0x40); name != "Si7021" {
		t.Fatal(name)
	}
	near(t, "Si7021 temperature", s[0].value, 24.69, 0.02)

	b = fakeBus{0x18: registers(map[byte][]byte{6: {0, 0x54}, 7: {4, 0}, 5: {0xc1, 0x94}})}
	if name, s = find(b, 0x18); name != "MCP9808" {
		t.Fatal(name)
	}
	near(t, "MCP9808", s[0].value, 25.25, 0.001)
	b = fakeBus{0x18: registers(map[byte][]byte{6: {0, 0x54}, 7: {4, 0}, 5: {0x1f, 0xf0}})}
	_, s = find(b, 0x18)
	near(t, "MCP9808 below zero", s[0].value, -1, 0.001)

	b = fakeBus{0x48: registers(map[byte][]byte{0: {0x40, 0x00}, 1: {0x85, 0x83}, 2: {0x80, 0}, 3: {0x7f, 0xff}})}
	if name, s = find(b, 0x48); name != "ADS1115" || len(s) != 4 || s[3].label != "A3" {
		t.Fatal(name, s)
	}
	near(t, "ADS1115", s[0].value, 2.048, 0.001)

	b = fakeBus{0x48: registers(map[byte][]byte{0: {0x19, 0x00}, 1: {0x60, 0xa0}, 2: {0x4b, 0}, 3: {0x50, 0}})}
	if name, s = find(b, 0x48); name != "TMP102" {
		t.Fatal(name)
	}
	near(t, "TMP102", s[0].value, 25, 0.001)
	b = fakeBus{0x48: registers(map[byte][]byte{0: {0xe7, 0x00}, 2: {0x4b, 0}, 3: {0x50, 0}})}
	_, s = find(b, 0x48)
	near(t, "TMP102 below zero", s[0].value, -25, 0.001)

	// The example in the SCD4x data sheet: 500 ppm, 25 °C, 37 %.
	var asked uint16
	b = fakeBus{0x62: func(w, r []byte) error {
		if len(w) == 2 {
			asked = be.Uint16(w)
			return nil
		}
		switch asked {
		case 0x3682:
			copy(r, append(append(crc(0xff, 0xf8, 0x96), crc(0xff, 0x9f, 0x07)...), crc(0xff, 0x3b, 0xbe)...))
		case 0xe4b8:
			copy(r, crc(0xff, 0x80, 0x06))
		case 0xec05:
			copy(r, []byte{0x01, 0xf4, 0x33, 0x66, 0x67, 0xa2, 0x5e, 0xb9, 0x3c})
		}
		return nil
	}}
	if name, s = find(b, 0x62); name != "SCD4x" || len(s) != 3 {
		t.Fatal(name, s)
	}
	near(t, "SCD4x", s[0].value, 500, 0.001)
	near(t, "SCD4x temperature", s[1].value, 25, 0.01)
	near(t, "SCD4x humidity", s[2].value, 37, 0.01)

	b = fakeBus{0x40: registers(map[byte][]byte{0: {0x39, 0x9f}, 1: {0xff, 0x38}, 2: {0x5d, 0x9a}})} // charging: 0.02 A the other way
	if name, s = find(b, 0x40); name != "INA219" || len(s) != 2 {
		t.Fatal(name, s)
	}
	near(t, "INA219 voltage", s[0].value, 11.98, 0.005)
	near(t, "INA219 current", s[1].value, -0.02, 0.0001)

	b = fakeBus{0x23: func(w, r []byte) error { copy(r, []byte{0x83, 0x90}); return nil }} // the data sheet's example
	if name, s = find(b, 0x23); name != "BH1750" {
		t.Fatal(name)
	}
	near(t, "BH1750", s[0].value, 28067, 1)

	if name, _ = find(fakeBus{}, 0x76); name != "" {
		t.Error("found", name, "on an empty bus")
	}
}

func dhtPulses(d [5]byte) (ups []time.Duration) {
	ups = append(ups, 80*time.Microsecond) // its greeting
	for _, x := range d {
		for i := 7; i >= 0; i-- {
			if x>>i&1 != 0 {
				ups = append(ups, 71*time.Microsecond)
			} else {
				ups = append(ups, 27*time.Microsecond)
			}
		}
	}
	return ups
}

func TestDHT(t *testing.T) {
	// 65.2 % and 35.1 °C, the example in the DHT22 data sheet.
	s, err := decodeDHT("dht22", dhtPulses([5]byte{0x02, 0x8c, 0x01, 0x5f, 0xee}))
	if err != nil {
		t.Fatal(err)
	}
	near(t, "temperature", s[0].value, 35.1, 0.001)
	near(t, "humidity", s[1].value, 65.2, 0.001)
	s, err = decodeDHT("dht22", dhtPulses([5]byte{0x02, 0x8c, 0x80, 0x65, 0x73}))
	if err != nil {
		t.Fatal(err)
	}
	near(t, "below zero", s[0].value, -10.1, 0.001)
	s, err = decodeDHT("dht11", dhtPulses([5]byte{53, 0, 24, 4, 81}))
	if err != nil {
		t.Fatal(err)
	}
	near(t, "DHT11", s[0].value, 24.4, 0.001)
	if _, err = decodeDHT("dht22", dhtPulses([5]byte{0x02, 0x8c, 0x01, 0x5f, 0xef})); err != errCRC {
		t.Error("took a bad checksum")
	}
	if _, err = decodeDHT("dht22", nil); err != errQuiet {
		t.Error(err)
	}
	if _, err = decodeDHT("dht22", dhtPulses([5]byte{})); err == nil {
		t.Error("took all zeros")
	}
}

// A wire that touches ground reads as zero and as "yes, I'm here", from every
// address. That mustn't look like a room full of sensors at zero degrees.
func TestStuckWire(t *testing.T) {
	pause = func(time.Duration) {}
	defer func() { pause = time.Sleep }()
	zero := func(w, r []byte) error { clear(r); return nil }
	low := fakeBus{}
	for a := range 128 {
		low[byte(a)] = zero
	}
	if why := wires(low); why == "" {
		t.Error("a stuck data wire wasn't noticed")
	}
	if why := wires(fakeBus{0x48: zero}); why != "" {
		t.Error("a good wire was called stuck:", why)
	}
	if why := wires(fakeBus{0x7e: func(w, r []byte) error { return syscall.ETIMEDOUT }}); why == "" {
		t.Error("a stuck clock wire wasn't noticed")
	}
	for _, c := range chips {
		if c.name == "BH1750" { // zero is a proper answer in the dark
			continue
		}
		for _, a := range c.addrs {
			if c.open(low, a) != nil {
				t.Errorf("%s at %#x is made of nothing", c.name, a)
			}
			if c.open(fakeBus{a: func(w, r []byte) error {
				for i := range r {
					r[i] = 0xff
				}
				return nil
			}}, a) != nil {
				t.Errorf("%s at %#x is made of ones", c.name, a)
			}
		}
	}
}
