package mqtt

import (
	"context"
	"encoding/json"
	"log"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"keyhole/internal/config"
)

// Value is a reading to pass on.
type Value struct {
	ID, Name, Unit, Class string
	Value                 float64
}

// Pin is a header pin to pass on. Outputs can be switched from the other end.
type Pin struct {
	N    int
	Out  bool
	High bool
}

// Link keeps a broker up to date.
type Link struct {
	Conf    func() config.Config
	Version string
	Model   string
	Serial  string // tells two Keyholes with the same name apart
	Pins    func() []Pin
	Watch   func(on bool) // whether Look should be called when a pin changes
	Switch  func(pin int, on bool) error

	mu    sync.Mutex
	state string // off, connecting, on or trouble
	note  string
	kick  chan struct{}
	moved chan struct{}
	vals  chan Value
}

func (l *Link) setup() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.kick == nil {
		l.kick, l.moved, l.vals, l.state = make(chan struct{}, 1), make(chan struct{}, 1), make(chan Value, 64), "off"
	}
}

// Look passes on what the pins are at now.
func (l *Link) Look() {
	l.setup()
	select {
	case l.moved <- struct{}{}:
	default:
	}
}

// Apply notices changed settings.
func (l *Link) Apply() {
	l.setup()
	select {
	case l.kick <- struct{}{}:
	default:
	}
}

// Send passes on a new value, if there is a connection.
func (l *Link) Send(v Value) {
	l.setup()
	select {
	case l.vals <- v:
	default: // nobody is listening
	}
}

// State says how the connection is doing.
func (l *Link) State() (state, note string) {
	l.setup()
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.state, l.note
}

func (l *Link) set(state, note string) {
	l.mu.Lock()
	changed := l.state != state || l.note != note
	l.state, l.note = state, note
	l.mu.Unlock()
	if changed && state == "trouble" {
		log.Printf("mqtt: %s", note)
	} else if changed && state == "on" {
		log.Print("mqtt: connected")
	}
}

// Run keeps the connection up until ctx ends.
func (l *Link) Run(ctx context.Context) {
	l.setup()
	fails := 0
	for {
		c := l.Conf()
		wait := time.Hour
		if !c.MQTT.On || c.MQTT.Host == "" {
			l.set("off", "")
			fails = 0
		} else {
			if fails == 0 {
				l.set("connecting", "")
			}
			began := time.Now()
			err := l.serve(ctx, &c)
			switch {
			case ctx.Err() != nil:
				return
			case err == nil: // the settings changed
				fails = 0
				continue
			}
			if time.Since(began) > time.Minute {
				fails = 0
			}
			fails++
			wait = min(time.Duration(1<<min(fails, 6))*time.Second, time.Minute)
			l.set("trouble", err.Error())
		}
	again:
		for t := time.After(wait); ; {
			select {
			case <-ctx.Done():
				return
			case <-l.kick:
				fails = 0
				break again
			case <-t:
				break again
			case <-l.vals: // nowhere to send it
			}
		}
	}
}

var notTopic = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)

func (l *Link) serve(ctx context.Context, cfg *config.Config) error {
	m := cfg.MQTT
	port := m.Port
	if port == 0 {
		port = 1883
	}
	top := m.Topic
	if top == "" {
		top = "keyhole"
	}
	host := cfg.Hostname()
	base := top + "/" + host
	node := "keyhole_" + notTopic.ReplaceAllString(l.Serial, "")
	c, err := dial(ctx, Options{Host: m.Host, Port: port, User: m.User, Password: m.Password, ID: node, WillTopic: base + "/status", Will: "offline"})
	if err != nil {
		return err
	}
	defer c.conn.Close()
	lost := make(chan error, 1)
	orders := make(chan [2]string, 8)
	go func() {
		lost <- c.listen(func(t, p string) {
			select {
			case orders <- [2]string{t, p}:
			default:
			}
		})
	}()
	if err := c.publish(base+"/status", "online", true); err != nil {
		return err
	}
	if err := c.subscribe(base + "/+/set"); err != nil {
		return err
	}
	l.set("on", "")

	// Home Assistant learns about each reading from a description sent once.
	described := map[string]string{}
	describe := func(kind, id string, more map[string]any) {
		d := map[string]any{"unique_id": node + "_" + id, "state_topic": base + "/" + id, "availability_topic": base + "/status",
			"device": map[string]any{"identifiers": []string{node}, "name": cfg.Name, "manufacturer": "Keyhole OS", "model": l.Model, "sw_version": l.Version}}
		for k, v := range more {
			d[k] = v
		}
		b, _ := json.Marshal(d)
		topic := "homeassistant/" + kind + "/" + node + "/" + notTopic.ReplaceAllString(id, "_") + "/config"
		if described[topic] != string(b) {
			if c.publish(topic, string(b), true) == nil {
				described[topic] = string(b)
			}
		}
	}
	level := map[bool]string{true: "ON", false: "OFF"}
	pins := map[string]string{}
	var looked time.Time
	look := func() {
		if l.Pins == nil {
			return
		}
		looked = time.Now()
		now := map[string]bool{}
		for _, p := range l.Pins() {
			id := "gpio" + strconv.Itoa(p.N)
			kind, more := "binary_sensor", map[string]any{"name": "GPIO " + strconv.Itoa(p.N)}
			if p.Out {
				kind, more["command_topic"] = "switch", base+"/"+id+"/set"
			}
			now["homeassistant/"+kind+"/"+node+"/"+id+"/config"] = true
			describe(kind, id, more)
			if pins[id] != level[p.High] && c.publish(base+"/"+id, level[p.High], true) == nil {
				pins[id] = level[p.High]
			}
		}
		for t := range described { // pins no longer in use
			if strings.Contains(t, "/gpio") && !now[t] {
				_ = c.publish(t, "", true)
				delete(described, t)
			}
		}
	}
	if l.Watch != nil {
		l.Watch(true)
		defer l.Watch(false)
	}
	look()
	var soon <-chan time.Time // the next look, if one is due
	ping := time.NewTicker(keepAlive / 2)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			_ = c.publish(base+"/status", "offline", true)
			c.bye()
			return ctx.Err()
		case <-l.kick:
			if n := l.Conf(); n.MQTT == cfg.MQTT && n.Name == cfg.Name {
				continue
			}
			_ = c.publish(base+"/status", "offline", true)
			c.bye()
			return nil
		case <-lost:
			return errLost
		case v := <-l.vals:
			more := map[string]any{"name": v.Name, "state_class": "measurement"}
			if v.Unit != "" {
				more["unit_of_measurement"] = v.Unit
			}
			if v.Class != "" {
				more["device_class"] = v.Class
			}
			switch v.Class { // what Home Assistant calls them
			case "light":
				more["device_class"] = "illuminance"
			case "co2":
				more["device_class"] = "carbon_dioxide"
			}
			describe("sensor", v.ID, more)
			if err := c.publish(base+"/"+v.ID, strconv.FormatFloat(v.Value, 'g', 7, 64), true); err != nil {
				return errLost
			}
		case o := <-orders:
			id := strings.TrimSuffix(strings.TrimPrefix(o[0], base+"/"), "/set")
			n, err := strconv.Atoi(strings.TrimPrefix(id, "gpio"))
			on := strings.EqualFold(o[1], "ON") || o[1] == "1"
			if err != nil || l.Switch == nil || !on && !strings.EqualFold(o[1], "OFF") && o[1] != "0" {
				continue
			}
			if err := l.Switch(n, on); err != nil {
				log.Printf("mqtt: GPIO %d: %v", n, err)
			}
			look()
		case <-l.moved:
			if soon == nil { // a loose wire shouldn't keep the broker busy
				soon = time.After(time.Until(looked.Add(200 * time.Millisecond)))
			}
		case <-soon:
			soon = nil
			look()
		case <-ping.C:
			if c.ping() != nil {
				return errLost
			}
		}
	}
}

var errLost = errString("The connection to the broker was lost.")

type errString string

func (e errString) Error() string { return string(e) }
