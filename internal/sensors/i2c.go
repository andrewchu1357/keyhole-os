package sensors

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"
	"unsafe"
)

// bus is an I2C bus. Tests use a pretend one.
type bus interface {
	// Tx writes w to addr, then reads into r without letting go of the bus.
	// Either may be empty.
	Tx(addr byte, w, r []byte) error
}

type i2cBus struct{ f *os.File }

func openI2C(path string) (*i2cBus, error) {
	f, err := os.OpenFile(path, os.O_RDWR|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return &i2cBus{f}, nil
}

// struct i2c_msg and struct i2c_rdwr_ioctl_data, for a 32-bit kernel.
type i2cMsg struct {
	addr, flags, len uint16
	_                uint16
	buf              uintptr
}

func (b *i2cBus) Tx(addr byte, w, r []byte) error {
	const rdwr, read = 0x0707, 1
	var m [2]i2cMsg
	n := 0
	if len(w) > 0 {
		m[n] = i2cMsg{addr: uint16(addr), len: uint16(len(w)), buf: uintptr(unsafe.Pointer(&w[0]))}
		n++
	}
	if len(r) > 0 {
		m[n] = i2cMsg{addr: uint16(addr), flags: read, len: uint16(len(r)), buf: uintptr(unsafe.Pointer(&r[0]))}
		n++
	}
	if n == 0 {
		return nil
	}
	data := struct {
		msgs uintptr
		n    uint32
	}{uintptr(unsafe.Pointer(&m[0])), uint32(n)}
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, b.f.Fd(), rdwr, uintptr(unsafe.Pointer(&data)))
	keep(w, r, &m)
	if e != 0 {
		return e
	}
	return nil
}

// keep stops the memory behind the numbers above from moving on too early.
//
//go:noinline
func keep(...any) {}

func (b *i2cBus) Close() { b.f.Close() }

// sample is one value from a sensor.
type sample struct {
	kind, unit string
	value      float64
	label      string // when a sensor has several of a kind
}

type reader func() ([]sample, error)

// chip is a kind of sensor. open returns nil if the thing at addr isn't one.
type chip struct {
	name  string
	addrs []byte
	open  func(b bus, addr byte) reader
}

var pause = time.Sleep // tests don't wait

var be, le = binary.BigEndian, binary.LittleEndian

func reg(b bus, addr, r byte, n int) ([]byte, error) {
	d := make([]byte, n)
	err := b.Tx(addr, []byte{r}, d)
	return d, err
}

// crc8 is the checksum Sensirion and others use.
func crc8(init byte, d []byte) byte {
	c := init
	for _, x := range d {
		c ^= x
		for range 8 {
			if c&0x80 != 0 {
				c = c<<1 ^ 0x31
			} else {
				c <<= 1
			}
		}
	}
	return c
}

var (
	errCRC     = errors.New("garbled reading")
	errWarming = errors.New("still warming up")
)

// chips are tried in this order, the ones that can prove what they are first.
var chips = []chip{
	{"BME280", []byte{0x76, 0x77}, bme280},
	{"BMP280", []byte{0x76, 0x77}, bmp280},
	{"SHT3x", []byte{0x44, 0x45}, sht3x},
	{"SHT4x", []byte{0x44, 0x45}, sht4x},
	{"SCD4x", []byte{0x62}, scd4x},
	{"AHT20", []byte{0x38}, aht20},
	{"INA219", []byte{0x40, 0x41, 0x44, 0x45}, ina219},
	{"Si7021", []byte{0x40}, si7021},
	{"MCP9808", []byte{0x18, 0x19, 0x1a, 0x1b, 0x1c, 0x1d, 0x1e, 0x1f}, mcp9808},
	{"ADS1115", []byte{0x48, 0x49, 0x4a, 0x4b}, ads1115},
	{"TMP102", []byte{0x48, 0x49, 0x4a, 0x4b, 0x4c, 0x4d, 0x4e, 0x4f}, tmp102},
	{"BH1750", []byte{0x23}, bh1750},
}

func temp(v float64) sample { return sample{kind: "temperature", unit: "°C", value: v} }
func humidity(v float64) sample {
	return sample{kind: "humidity", unit: "%", value: max(0, min(100, v))}
}
func pressure(v float64) sample { return sample{kind: "pressure", unit: "hPa", value: v} }

func bme280(b bus, a byte) reader { return bosch(b, a, 0x60) }
func bmp280(b bus, a byte) reader {
	for _, id := range []byte{0x58, 0x57, 0x56} {
		if r := bosch(b, a, id); r != nil {
			return r
		}
	}
	return nil
}

func bosch(b bus, a, id byte) reader {
	if d, err := reg(b, a, 0xd0, 1); err != nil || d[0] != id {
		return nil
	}
	c, err := reg(b, a, 0x88, 26)
	if err != nil {
		return nil
	}
	u := func(i int) float64 { return float64(le.Uint16(c[i:])) }
	s := func(i int) float64 { return float64(int16(le.Uint16(c[i:]))) }
	humid := id == 0x60
	var h1, h2, h3, h4, h5, h6 float64
	if humid {
		h, err := reg(b, a, 0xe1, 7)
		if err != nil {
			return nil
		}
		h1, h2, h3 = float64(c[25]), float64(int16(le.Uint16(h))), float64(h[2])
		h4 = float64(int16(int8(h[3]))<<4 | int16(h[4]&15))
		h5 = float64(int16(int8(h[5]))<<4 | int16(h[4]>>4))
		h6 = float64(int8(h[6]))
	}
	return func() ([]sample, error) {
		if humid {
			if err := b.Tx(a, []byte{0xf2, 1}, nil); err != nil {
				return nil, err
			}
		}
		if err := b.Tx(a, []byte{0xf4, 0x25}, nil); err != nil { // measure everything once
			return nil, err
		}
		pause(12 * time.Millisecond)
		n := 6
		if humid {
			n = 8
		}
		d, err := reg(b, a, 0xf7, n)
		if err != nil {
			return nil, err
		}
		rawP := float64(uint32(d[0])<<12 | uint32(d[1])<<4 | uint32(d[2])>>4)
		rawT := float64(uint32(d[3])<<12 | uint32(d[4])<<4 | uint32(d[5])>>4)
		if rawT == 0x80000 {
			return nil, errors.New("not ready")
		}
		// The formulas are from the maker's data sheet.
		v1 := (rawT/16384 - u(0)/1024) * s(2)
		v2 := (rawT/131072 - u(0)/8192) * (rawT/131072 - u(0)/8192) * s(4)
		fine := v1 + v2
		out := []sample{temp(fine / 5120)}
		v1 = fine/2 - 64000
		v2 = v1 * v1 * s(16) / 32768
		v2 += v1 * s(14) * 2
		v2 = v2/4 + s(12)*65536
		v1 = (s(10)*v1*v1/524288 + s(8)*v1) / 524288
		v1 = (1 + v1/32768) * u(6)
		if v1 != 0 {
			p := (1048576 - rawP - v2/4096) * 6250 / v1
			p += (s(22)*p*p/2147483648 + p*s(20)/32768 + s(18)) / 16
			out = append(out, pressure(p/100))
		}
		if humid {
			rawH := float64(uint16(d[6])<<8 | uint16(d[7]))
			h := fine - 76800
			h = (rawH - (h4*64 + h5/16384*h)) * (h2 / 65536 * (1 + h6/67108864*h*(1+h3/67108864*h)))
			out = append(out, humidity(h*(1-h1*h/524288)))
		}
		return out, nil
	}
}

func pairs(d []byte, init byte) error {
	for i := 0; i+2 < len(d); i += 3 {
		if crc8(init, d[i:i+2]) != d[i+2] {
			return errCRC
		}
	}
	return nil
}

func sht3x(b bus, a byte) reader {
	d := make([]byte, 3)
	if b.Tx(a, []byte{0xf3, 0x2d}, d) != nil || pairs(d, 0xff) != nil { // its status
		return nil
	}
	return func() ([]sample, error) {
		if err := b.Tx(a, []byte{0x24, 0x00}, nil); err != nil {
			return nil, err
		}
		pause(18 * time.Millisecond)
		d := make([]byte, 6)
		if err := b.Tx(a, nil, d); err != nil {
			return nil, err
		}
		if err := pairs(d, 0xff); err != nil {
			return nil, err
		}
		return []sample{temp(-45 + 175*float64(be.Uint16(d))/65535), humidity(100 * float64(be.Uint16(d[3:])) / 65535)}, nil
	}
}

func sht4x(b bus, a byte) reader {
	ask := func(cmd byte, wait time.Duration) ([]byte, error) {
		if err := b.Tx(a, []byte{cmd}, nil); err != nil {
			return nil, err
		}
		pause(wait)
		d := make([]byte, 6)
		if err := b.Tx(a, nil, d); err != nil {
			return nil, err
		}
		return d, pairs(d, 0xff)
	}
	if _, err := ask(0x89, 2*time.Millisecond); err != nil { // its serial number
		return nil
	}
	return func() ([]sample, error) {
		d, err := ask(0xfd, 12*time.Millisecond)
		if err != nil {
			return nil, err
		}
		return []sample{temp(-45 + 175*float64(be.Uint16(d))/65535), humidity(-6 + 125*float64(be.Uint16(d[3:]))/65535)}, nil
	}
}

// scd4x is Sensirion's carbon dioxide sensor. It measures by itself every five
// seconds once it is told to.
func scd4x(b bus, a byte) reader {
	ask := func(cmd uint16, wait time.Duration, words int) ([]byte, error) {
		if err := b.Tx(a, be.AppendUint16(nil, cmd), nil); err != nil {
			return nil, err
		}
		pause(wait)
		d := make([]byte, 3*words)
		if err := b.Tx(a, nil, d); err != nil {
			return nil, err
		}
		return d, pairs(d, 0xff)
	}
	const ready, serial, start, measured = 0xe4b8, 0x3682, 0x21b1, 0xec05
	// While it is measuring it only answers some questions, so a Keyhole that
	// has just restarted may have to do without its serial number.
	if _, err := ask(serial, 2*time.Millisecond, 3); err == nil {
		if b.Tx(a, be.AppendUint16(nil, start), nil) != nil {
			return nil
		}
	} else if _, err := ask(ready, 2*time.Millisecond, 1); err != nil {
		return nil
	}
	var last []sample
	var at time.Time
	return func() ([]sample, error) {
		d, err := ask(ready, 2*time.Millisecond, 1)
		if err != nil {
			return nil, err
		}
		if be.Uint16(d)&0x7ff == 0 { // nothing new yet
			if last != nil && time.Since(at) < 30*time.Second {
				return last, nil
			}
			if at.IsZero() {
				at = time.Now()
			} else if time.Since(at) > time.Minute { // it lost power for a moment, and forgot
				at = time.Now()
				_ = b.Tx(a, be.AppendUint16(nil, start), nil)
			}
			return nil, errWarming
		}
		if d, err = ask(measured, 2*time.Millisecond, 3); err != nil {
			return nil, err
		}
		v := func(i int) float64 { return float64(be.Uint16(d[3*i:])) }
		last, at = []sample{{kind: "co2", unit: "ppm", value: v(0)}, temp(-45 + 175*v(1)/65535), humidity(100 * v(2) / 65535)}, time.Now()
		return last, nil
	}
}

// ina219 measures the voltage of a supply or battery and the current taken
// from it, through the 0.1 ohm resistor nearly every board with it has.
func ina219(b bus, a byte) reader {
	// Its settings start at a value nothing else at these addresses has, and
	// Keyhole leaves them like that.
	if d, err := reg(b, a, 0, 2); err != nil || be.Uint16(d) != 0x399f {
		return nil
	}
	return func() ([]sample, error) {
		v, err := reg(b, a, 2, 2)
		if err != nil {
			return nil, err
		}
		i, err := reg(b, a, 1, 2)
		if err != nil {
			return nil, err
		}
		return []sample{{kind: "voltage", unit: "V", value: float64(be.Uint16(v)>>3) * 0.004},
			{kind: "current", unit: "A", value: float64(int16(be.Uint16(i))) * 1e-4}}, nil
	}
}

func aht20(b bus, a byte) reader {
	read := func() ([]sample, error) {
		if err := b.Tx(a, []byte{0xac, 0x33, 0x00}, nil); err != nil {
			return nil, err
		}
		pause(85 * time.Millisecond)
		d := make([]byte, 7)
		if err := b.Tx(a, nil, d); err != nil {
			return nil, err
		}
		if d[0]&0x80 != 0 {
			return nil, errors.New("not ready")
		}
		if d[6] != 0 && crc8(0xff, d[:6]) != d[6] { // the older AHT10 has no checksum
			return nil, errCRC
		}
		h := float64(uint32(d[1])<<12 | uint32(d[2])<<4 | uint32(d[3])>>4)
		t := float64(uint32(d[3]&15)<<16 | uint32(d[4])<<8 | uint32(d[5]))
		return []sample{temp(t/1048576*200 - 50), humidity(h / 1048576 * 100)}, nil
	}
	d := make([]byte, 1)
	if b.Tx(a, nil, d) != nil {
		return nil
	}
	if d[0]&8 == 0 && b.Tx(a, []byte{0xbe, 0x08, 0x00}, nil) != nil { // set it up once
		return nil
	}
	pause(12 * time.Millisecond)
	if s, err := read(); err != nil || s[0].value < -45 || s[0].value > 125 {
		return nil
	}
	return read
}

func si7021(b bus, a byte) reader {
	ask := func(cmd byte) (float64, error) {
		if err := b.Tx(a, []byte{cmd}, nil); err != nil {
			return 0, err
		}
		pause(55 * time.Millisecond)
		d := make([]byte, 3)
		if err := b.Tx(a, nil, d); err != nil {
			return 0, err
		}
		if err := pairs(d, 0); err != nil || d[0]|d[1]|d[2] == 0 { // nothing at all adds up too
			return 0, errCRC
		}
		return float64(be.Uint16(d)&^3) / 65536, nil
	}
	read := func() ([]sample, error) {
		t, err := ask(0xf3)
		if err != nil {
			return nil, err
		}
		h, err := ask(0xf5)
		if err != nil {
			return nil, err
		}
		return []sample{temp(175.72*t - 46.85), humidity(125*h - 6)}, nil
	}
	if _, err := read(); err != nil {
		return nil
	}
	return read
}

func mcp9808(b bus, a byte) reader {
	if d, err := reg(b, a, 6, 2); err != nil || be.Uint16(d) != 0x0054 {
		return nil
	}
	if d, err := reg(b, a, 7, 2); err != nil || d[0] != 4 {
		return nil
	}
	return func() ([]sample, error) {
		d, err := reg(b, a, 5, 2)
		if err != nil {
			return nil, err
		}
		v := int(be.Uint16(d) & 0x1fff)
		if v&0x1000 != 0 {
			v -= 0x2000
		}
		return []sample{temp(float64(v) / 16)}, nil
	}
}

func ads1115(b bus, a byte) reader {
	// Its two limits, which Keyhole never touches, start at values nothing
	// else has.
	if d, err := reg(b, a, 2, 2); err != nil || be.Uint16(d) != 0x8000 {
		return nil
	}
	if d, err := reg(b, a, 3, 2); err != nil || be.Uint16(d) != 0x7fff {
		return nil
	}
	return func() ([]sample, error) {
		var out []sample
		for ch := range 4 {
			cfg := uint16(1<<15 | (4+ch)<<12 | 1<<9 | 1<<8 | 4<<5 | 3) // once, against ground, up to 4.096 V
			if err := b.Tx(a, []byte{1, byte(cfg >> 8), byte(cfg)}, nil); err != nil {
				return nil, err
			}
			pause(10 * time.Millisecond)
			d, err := reg(b, a, 0, 2)
			if err != nil {
				return nil, err
			}
			out = append(out, sample{kind: "voltage", unit: "V", value: float64(int16(be.Uint16(d))) * 4.096 / 32768, label: fmt.Sprintf("A%d", ch)})
		}
		return out, nil
	}
}

// tmp102 covers a family of thermometers that all answer the same way: TMP102,
// TMP105, TMP75, LM75 and others. They don't say what they are, but their
// alarm limits start at 75 and 80 °C, and Keyhole never touches those.
func tmp102(b bus, a byte) reader {
	if b.Tx(a, []byte{2}, nil) != nil {
		return nil
	}
	if d, err := reg(b, a, 2, 2); err != nil || be.Uint16(d) != 75<<8 {
		return nil
	}
	if d, err := reg(b, a, 3, 2); err != nil || be.Uint16(d) != 80<<8 {
		return nil
	}
	return func() ([]sample, error) {
		d, err := reg(b, a, 0, 2)
		if err != nil {
			return nil, err
		}
		return []sample{temp(float64(int16(be.Uint16(d)&0xfff0)) / 256)}, nil
	}
}

// wires reports what is wrong with the two wires themselves, or "".
func wires(b bus) string {
	// Nothing is ever allowed to have this address. When it answers all the
	// same, the data wire is being held down, which looks like a yes from
	// every address there is.
	const nobody = 0x7e
	switch err := b.Tx(nobody, nil, make([]byte, 1)); {
	case err == nil:
		return "The data wire (GPIO 2) is stuck. It may be touching ground, or a sensor on it may have no power."
	case errors.Is(err, syscall.ETIMEDOUT):
		return "The clock wire (GPIO 3) is stuck. It may be touching ground, or a sensor on it may have no power."
	}
	return ""
}

func bh1750(b bus, a byte) reader {
	read := func() ([]sample, error) {
		if err := b.Tx(a, []byte{0x20}, nil); err != nil {
			return nil, err
		}
		pause(185 * time.Millisecond)
		d := make([]byte, 2)
		if err := b.Tx(a, nil, d); err != nil {
			return nil, err
		}
		return []sample{{kind: "light", unit: "lx", value: float64(be.Uint16(d)) / 1.2}}, nil
	}
	if _, err := read(); err != nil {
		return nil
	}
	return read
}
