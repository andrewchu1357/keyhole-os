package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"keyhole/internal/config"
	"keyhole/internal/gpio"
	"keyhole/internal/netmgr"
	"keyhole/internal/notify"
	"keyhole/internal/programs"
	"keyhole/internal/sensors"
	"keyhole/internal/wake"
	"keyhole/internal/web"
)

// scriptSocket lets scripts on the device use the pins without a password.
// Only accounts on the Pi itself can open it.
const scriptSocket = runDir + "/pins.sock"

type scripts struct {
	Net     *netmgr.Manager
	Pins    web.Pins
	Sensors *sensors.Store
	Conf    func() config.Config
	USB     web.USB
	Notify  *notify.Sender
}

// find looks a reading up by its id, its own name, or the owner's name for it.
func (s *scripts) find(name string) (sensors.Reading, bool) {
	names := s.Conf().Sensors.Names
	for _, r := range s.Sensors.List() {
		if r.ID == name || strings.EqualFold(r.Name, name) || strings.EqualFold(names[r.ID], name) {
			return r, true
		}
	}
	return sensors.Reading{}, false
}

func serveScripts(s *scripts) {
	n, pins := s.Net, s.Pins
	os.Remove(scriptSocket)
	l, err := net.Listen("unix", scriptSocket)
	if err != nil {
		log.Printf("command socket: %v", err)
		return
	}
	_ = os.Chown(scriptSocket, 0, programs.GID)
	_ = os.Chmod(scriptSocket, 0o660)
	m := http.NewServeMux()
	fail := func(w http.ResponseWriter, err error) { http.Error(w, err.Error(), http.StatusBadRequest) }
	m.HandleFunc("GET /pin/{n}", func(w http.ResponseWriter, r *http.Request) {
		i, _ := strconv.Atoi(r.PathValue("n"))
		p, err := pins.Get(i)
		if err != nil {
			fail(w, err)
			return
		}
		json.NewEncoder(w).Encode(p)
	})
	m.HandleFunc("POST /pin/{n}", func(w http.ResponseWriter, r *http.Request) {
		var c config.Pin
		i, _ := strconv.Atoi(r.PathValue("n"))
		if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
			fail(w, err)
			return
		}
		if err := pins.Set(i, c); err != nil {
			fail(w, err)
		}
	})
	m.HandleFunc("POST /reading", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Name, Unit string
			Value      float64
		}
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			fail(w, err)
			return
		}
		id := sensors.Slug(q.Name)
		if id == "" {
			fail(w, errors.New("a reading needs a name with letters in it"))
			return
		}
		if err := s.Sensors.Add(sensors.Reading{ID: "log-" + id, Name: strings.TrimSpace(q.Name), Unit: q.Unit, Kind: kindOf(q.Unit), Source: "Your programs", Value: q.Value}); err != nil {
			fail(w, err)
		}
	})
	m.HandleFunc("GET /readings", func(w http.ResponseWriter, r *http.Request) {
		names := s.Conf().Sensors.Names
		for _, x := range s.Sensors.List() {
			name := x.Name
			if n := names[x.ID]; n != "" {
				name = n
			}
			old := ""
			if x.Old {
				old = "  (old)"
			}
			fmt.Fprintf(w, "%-28s %s %s%s\n", name, strconv.FormatFloat(x.Value, 'f', -1, 64), x.Unit, old)
		}
	})
	m.HandleFunc("GET /reading", func(w http.ResponseWriter, r *http.Request) {
		x, ok := s.find(r.URL.Query().Get("name"))
		if !ok {
			fail(w, errors.New("there is no reading with that name; try: keyhole readings"))
			return
		}
		if x.Old {
			fail(w, errors.New("nothing new has come in from that sensor for a while"))
			return
		}
		fmt.Fprintln(w, strconv.FormatFloat(x.Value, 'f', -1, 64))
	})
	m.HandleFunc("POST /type", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Text, Keys string }
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			fail(w, err)
			return
		}
		c, err := s.Conf().USB, error(nil)
		if q.Keys != "" {
			err = s.USB.Press(q.Keys, c)
		} else {
			err = s.USB.Type(q.Text, c)
		}
		if err != nil {
			fail(w, err)
		}
	})
	m.HandleFunc("POST /notify", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Text string }
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			fail(w, err)
			return
		}
		if err := s.Notify.Send(q.Text); err != nil {
			fail(w, err)
		}
	})
	m.HandleFunc("POST /wake", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Name string }
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			fail(w, err)
			return
		}
		for _, x := range s.Conf().Machines {
			if strings.EqualFold(x.Name, q.Name) {
				q.Name = x.MAC
			}
		}
		mac, err := net.ParseMAC(q.Name)
		if err != nil || len(mac) != 6 {
			fail(w, errors.New("there is no computer with that name on the Network page"))
			return
		}
		if err := wake.Send(mac); err != nil {
			fail(w, err)
		}
	})
	m.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		s := n.Status()
		fmt.Fprintf(w, "version   %s\nhotspot   %s\n", Version, s.Wifi.Hotspot)
		if s.Wifi.HomeSSID != "" {
			fmt.Fprintf(w, "home      %s (%s) %s\n", s.Wifi.HomeSSID, s.Wifi.Home, s.Wifi.HomeIP)
		}
		fmt.Fprintf(w, "internet  %v\n", s.Online)
	})
	_ = (&http.Server{Handler: m, ReadTimeout: 5 * time.Second}).Serve(l)
}

// kindOf guesses what is being measured from its unit.
func kindOf(unit string) string {
	switch strings.TrimSpace(unit) {
	case "°C", "°F", "C", "F", "K":
		return "temperature"
	case "hPa", "mbar", "kPa":
		return "pressure"
	case "lx":
		return "light"
	case "V", "mV":
		return "voltage"
	}
	return ""
}

const usage = `Usage:
  keyhole status              how this Keyhole is doing
  keyhole pin 17              read GPIO 17 (prints 1 or 0)
  keyhole pin 17 on           make it an output, switched on
  keyhole pin 17 off          make it an output, switched off
  keyhole pin 17 in [up|down] make it an input, with an optional pull
  keyhole pin 17 free         stop using it
  keyhole readings            the latest from every sensor
  keyhole read NAME           just the number from one of them
  keyhole log NAME 21.5 °C    record a number, to chart it on the Sensors page
  keyhole type "some text"    type on the computer at the end of the USB cable
  keyhole key ctrl+alt+del    press keys on it
  keyhole notify "some text"  send yourself a notification
  keyhole wake NAME           turn on a computer from the Network page
`

// command is the "keyhole" tool for scripts and the terminal.
func command(args []string) int {
	c := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", scriptSocket)
		}}}
	say := func(r *http.Response, err error) (string, bool) {
		if err != nil {
			fmt.Fprintln(os.Stderr, "keyhole: the Keyhole service isn't answering")
			return "", false
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		if r.StatusCode != http.StatusOK {
			fmt.Fprintln(os.Stderr, "keyhole: "+strings.TrimSpace(string(b)))
			return "", false
		}
		return string(b), true
	}
	if len(args) == 1 && args[0] == "status" {
		s, ok := say(c.Get("http://keyhole/status"))
		if !ok {
			return 1
		}
		fmt.Print(s)
		return 0
	}
	post := func(path string, v any) int {
		b, _ := json.Marshal(v)
		if _, ok := say(c.Post("http://keyhole"+path, "application/json", bytes.NewReader(b))); !ok {
			return 1
		}
		return 0
	}
	get := func(path string) int {
		s, ok := say(c.Get("http://keyhole" + path))
		if !ok {
			return 1
		}
		fmt.Print(s)
		return 0
	}
	switch {
	case len(args) == 1 && args[0] == "readings":
		return get("/readings")
	case len(args) > 1 && args[0] == "read":
		return get("/reading?name=" + url.QueryEscape(strings.Join(args[1:], " ")))
	case (len(args) == 3 || len(args) == 4) && args[0] == "log":
		v, err := strconv.ParseFloat(strings.TrimSpace(args[2]), 64)
		if err != nil {
			fmt.Fprintf(os.Stderr, "keyhole: %q isn't a number\n", args[2])
			return 1
		}
		unit := ""
		if len(args) == 4 {
			unit = args[3]
		}
		return post("/reading", map[string]any{"name": args[1], "value": v, "unit": unit})
	case len(args) > 1 && args[0] == "type":
		c.Timeout = 2 * time.Minute
		text := strings.Join(args[1:], " ")
		if text == "-" {
			b, _ := io.ReadAll(io.LimitReader(os.Stdin, 64<<10))
			text = string(b)
		}
		return post("/type", map[string]string{"text": text})
	case len(args) > 1 && args[0] == "notify":
		text := strings.Join(args[1:], " ")
		if text == "-" {
			b, _ := io.ReadAll(io.LimitReader(os.Stdin, 16<<10))
			text = string(b)
		}
		return post("/notify", map[string]string{"text": text})
	case len(args) > 1 && args[0] == "wake":
		return post("/wake", map[string]string{"name": strings.Join(args[1:], " ")})
	case len(args) > 1 && args[0] == "key":
		return post("/type", map[string]string{"keys": strings.Join(args[1:], " ")})
	}
	if len(args) < 2 || args[0] != "pin" {
		fmt.Fprint(os.Stderr, usage)
		return 2
	}
	n, err := strconv.Atoi(strings.TrimPrefix(strings.ToUpper(args[1]), "GPIO"))
	if err != nil {
		fmt.Fprint(os.Stderr, usage)
		return 2
	}
	at := fmt.Sprintf("http://keyhole/pin/%d", n)
	if len(args) == 2 {
		s, ok := say(c.Get(at))
		var p gpio.Pin
		if !ok || json.Unmarshal([]byte(s), &p) != nil {
			return 1
		}
		if p.Mode != "in" && p.Mode != "out" {
			fmt.Fprintf(os.Stderr, "keyhole: GPIO %d isn't in use. Try: keyhole pin %d in\n", n, n)
			return 1
		}
		fmt.Println(map[bool]int{true: 1}[p.High])
		return 0
	}
	var p config.Pin
	switch args[2] {
	case "on", "1", "high":
		p = config.Pin{Mode: "out", High: true}
	case "off", "0", "low":
		p = config.Pin{Mode: "out"}
	case "in":
		p.Mode = "in"
		if len(args) > 3 {
			p.Pull = args[3]
		}
	case "free":
	default:
		fmt.Fprint(os.Stderr, usage)
		return 2
	}
	b, _ := json.Marshal(p)
	if _, ok := say(c.Post(at, "application/json", bytes.NewReader(b))); !ok {
		return 1
	}
	return 0
}
