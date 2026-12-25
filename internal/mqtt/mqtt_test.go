package mqtt

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"keyhole/internal/config"
)

// broker is a pretend one that takes a single connection at a time.
type broker struct {
	mu     sync.Mutex
	kept   map[string]string
	conn   *client
	l      net.Listener
	refuse byte
	will   string
}

func newBroker(t *testing.T) *broker {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	b := &broker{kept: map[string]string{}, l: l}
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			c := &client{conn: conn, r: bufio.NewReader(conn)}
			kind, d, err := c.read()
			if err != nil || kind != 0x10 || string(d[2:6]) != "MQTT" || d[6] != 4 {
				t.Error("bad greeting")
				return
			}
			b.mu.Lock()
			b.conn = c
			conn.Write([]byte{0x20, 2, 0, b.refuse})
			b.mu.Unlock()
			go func() {
				_ = c.listen(func(topic, p string) { b.mu.Lock(); b.kept[topic] = p; b.mu.Unlock() })
			}()
		}
	}()
	t.Cleanup(func() { l.Close() })
	return b
}

func (b *broker) wait(t *testing.T, topic, want string) string {
	t.Helper()
	for range 300 {
		b.mu.Lock()
		v, ok := b.kept[topic]
		b.mu.Unlock()
		if ok && (want == "" || v == want) {
			return v
		}
		time.Sleep(10 * time.Millisecond)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	t.Fatalf("%s never became %q; have %v", topic, want, b.kept)
	return ""
}

func TestLink(t *testing.T) {
	b := newBroker(t)
	port := b.l.Addr().(*net.TCPAddr).Port
	var mu sync.Mutex
	conf := config.Config{Name: "Shed Pi", MQTT: config.MQTT{On: true, Host: "127.0.0.1", Port: port, User: "u", Password: "p"}}
	pins := []Pin{{17, true, false}, {27, false, true}}
	l := &Link{Conf: func() config.Config { mu.Lock(); defer mu.Unlock(); return conf }, Serial: "0000abcd", Version: "1", Model: "Pi",
		Pins:   func() []Pin { mu.Lock(); defer mu.Unlock(); return append([]Pin(nil), pins...) },
		Switch: func(n int, on bool) error { mu.Lock(); defer mu.Unlock(); pins[0].High = on; return nil }}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go l.Run(ctx)
	b.wait(t, "keyhole/shed-pi/status", "online")
	l.Send(Value{ID: "i2c-48-temperature", Name: "Temperature", Unit: "°C", Class: "temperature", Value: 21.0625})
	b.wait(t, "keyhole/shed-pi/i2c-48-temperature", "21.0625")
	var d map[string]any
	if err := json.Unmarshal([]byte(b.wait(t, "homeassistant/sensor/keyhole_0000abcd/i2c-48-temperature/config", "")), &d); err != nil {
		t.Fatal(err)
	}
	if d["unit_of_measurement"] != "°C" || d["device_class"] != "temperature" || d["state_topic"] != "keyhole/shed-pi/i2c-48-temperature" {
		t.Errorf("%v", d)
	}
	b.wait(t, "keyhole/shed-pi/gpio17", "OFF")
	b.wait(t, "keyhole/shed-pi/gpio27", "ON")
	if s := b.wait(t, "homeassistant/switch/keyhole_0000abcd/gpio17/config", ""); !strings.Contains(s, "gpio17/set") {
		t.Error(s)
	}
	b.mu.Lock()
	b.conn.publish("keyhole/shed-pi/gpio17/set", "ON", false)
	b.mu.Unlock()
	b.wait(t, "keyhole/shed-pi/gpio17", "ON")
	mu.Lock()
	pins = pins[:1]
	mu.Unlock()
	b.wait(t, "homeassistant/binary_sensor/keyhole_0000abcd/gpio27/config", "")
	for range 200 { // a pin that is let go disappears there too
		b.mu.Lock()
		gone := b.kept["homeassistant/binary_sensor/keyhole_0000abcd/gpio27/config"] == ""
		b.mu.Unlock()
		if gone {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if s, _ := l.State(); s != "on" {
		t.Error(s)
	}
	// It comes back when the broker restarts.
	b.mu.Lock()
	b.conn.conn.Close()
	b.kept = map[string]string{}
	b.mu.Unlock()
	b.wait(t, "keyhole/shed-pi/status", "online")
	// Switching it off says goodbye.
	mu.Lock()
	conf.MQTT.On = false
	mu.Unlock()
	l.Apply()
	b.wait(t, "keyhole/shed-pi/status", "offline")
	for range 100 {
		if s, _ := l.State(); s == "off" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("still on")
}

func TestLinkRefused(t *testing.T) {
	b := newBroker(t)
	b.refuse = 5
	_, err := dial(context.Background(), Options{Host: "127.0.0.1", Port: b.l.Addr().(*net.TCPAddr).Port, ID: "x"})
	if err != errAuth {
		t.Error(err)
	}
	b.l.Close()
	if _, err = dial(context.Background(), Options{Host: "127.0.0.1", Port: b.l.Addr().(*net.TCPAddr).Port, ID: "x"}); err != errNoBroker {
		t.Error(err)
	}
	web, _ := net.Listen("tcp4", "127.0.0.1:0")
	defer web.Close()
	go func() {
		c, _ := web.Accept()
		c.Write([]byte("HTTP/1.1 400 Bad Request\r\n\r\n"))
		c.Close()
	}()
	if _, err = dial(context.Background(), Options{Host: "127.0.0.1", Port: web.Addr().(*net.TCPAddr).Port, ID: "x"}); err != errProtocol {
		t.Error(err)
	}
}
