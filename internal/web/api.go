package web

import (
	"cmp"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"keyhole/internal/auth"
	"keyhole/internal/config"
	"keyhole/internal/gpio"
	"keyhole/internal/netmgr"
	"keyhole/internal/programs"
	"keyhole/internal/ws"
	"keyhole/internal/zones"
)

// later runs f after the reply has had time to reach the browser, for things
// that are about to cut the connection.
func later(f func()) { time.AfterFunc(1500*time.Millisecond, f) }

func (s *Server) hello(w http.ResponseWriter, r *http.Request) (any, error) {
	c := s.Store.Get()
	in := c.Claimed() && s.signedIn(r)
	out := map[string]any{
		"claimed": c.Claimed(), "signedIn": in, "name": c.Name, "tag": c.Tag, "tags": config.Tags,
		"host": c.Hostname() + ".local", "board": s.Board, "version": s.Version, "storage": s.Storage,
	}
	if !c.Claimed() {
		n := s.Net.Status().Wifi
		out["wifi"] = map[string]any{"present": n.Present, "networks": n.Networks, "hotspot": c.Hotspot.SSID}
		out["country"] = c.Country
	}
	return out, nil
}

func (s *Server) setupScan(w http.ResponseWriter, r *http.Request) (any, error) {
	c := s.Store.Get()
	if c.Claimed() {
		return nil, problem{http.StatusForbidden, "This Keyhole is already set up.", "claimed"}
	}
	return s.scan(w, r)
}

type homeRequest struct {
	SSID     string `json:"ssid"`
	Password string `json:"password"`
}

// home turns what the owner typed into a saved network.
func (h homeRequest) home() (*config.Home, error) {
	if err := config.CheckSSID(h.SSID); err != nil {
		return nil, err
	}
	n := &config.Home{SSID: h.SSID}
	if h.Password == "" {
		return n, nil
	}
	if len(h.Password) == 64 { // a ready-made key rather than a passphrase
		if _, err := hex.DecodeString(h.Password); err == nil {
			n.PSK = strings.ToLower(h.Password)
			return n, nil
		}
	}
	if err := config.CheckWifiPassword(h.Password); err != nil {
		return nil, err
	}
	var err error
	n.PSK, err = auth.WifiKey(h.SSID, h.Password)
	return n, err
}

func checkOwnerPassword(p string) error {
	if len([]rune(p)) < auth.MinPassword {
		return config.ErrInvalid("The owner password needs at least 8 characters.")
	}
	if len(p) > 256 {
		return config.ErrInvalid("The owner password is too long.")
	}
	return nil
}

func (s *Server) setup(w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct {
		Name     string       `json:"name"`
		Tag      string       `json:"tag"`
		Country  string       `json:"country"`
		SSID     string       `json:"ssid"`
		Password string       `json:"wifiPassword"`
		Owner    string       `json:"ownerPassword"`
		Home     *homeRequest `json:"home"`
		Now      int64        `json:"now"`
		Zone     string       `json:"zone"`
		Tailnet  *struct {
			AuthKey string `json:"authKey"`
			Server  string `json:"server"`
		} `json:"tailnet"`
	}
	if err := body(w, r, &q); err != nil {
		return nil, err
	}
	s.claim.Lock()
	defer s.claim.Unlock()
	cur := s.Store.Get()
	if cur.Claimed() {
		return nil, problem{http.StatusConflict, "Someone has already set up this Keyhole.", "claimed"}
	}
	if err := checkOwnerPassword(q.Owner); err != nil {
		return nil, err
	}
	radio := s.Net.Status().Wifi.Present
	var home *config.Home
	if q.Home != nil && radio {
		var err error
		if home, err = q.Home.home(); err != nil {
			return nil, err
		}
	}
	hash, err := auth.Hash(q.Owner)
	if err != nil {
		return nil, err
	}
	if q.Now > 0 {
		s.Clock.FromBrowser(time.UnixMilli(q.Now))
	}
	err = s.Store.Update(func(c *config.Config) error {
		c.Name, c.Tag, c.OwnerHash, c.Home, c.ShareInternet = q.Name, q.Tag, hash, home, true
		if zones.Rule(q.Zone) != "" {
			c.Zone = q.Zone
		}
		if t := q.Tailnet; t != nil {
			c.Tailnet = config.Tailnet{On: true, AuthKey: strings.TrimSpace(t.AuthKey), Server: strings.TrimSpace(t.Server)}
		}
		if radio {
			if q.Country == "" {
				return config.ErrInvalid("Pick your country. Wi-Fi rules differ between places.")
			}
			if q.Password == "keyhole-setup" {
				return config.ErrInvalid("Pick a new Wi-Fi password. Everyone knows that one.")
			}
			c.Country, c.Hotspot.SSID, c.Hotspot.Password = q.Country, q.SSID, q.Password
		} else {
			// Wi-Fi may still turn up, on another board or after a hiccup. Never
			// leave the well-known password behind for it.
			c.Hotspot.Password = programs.NewID()
			if config.CheckSSID(q.Name) == nil {
				c.Hotspot.SSID = q.Name
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	log.Printf("setup: claimed as %q", q.Name)
	s.startSession(w)
	later(func() { s.Net.Apply(); s.Tailnet.Apply() })
	c := s.Store.Get()
	return map[string]any{"ssid": c.Hotspot.SSID, "host": c.Hostname() + ".local"}, nil
}

func (s *Server) signIn(w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct {
		Password string `json:"password"`
		Now      int64  `json:"now"`
		Zone     string `json:"zone"`
	}
	if err := body(w, r, &q); err != nil {
		return nil, err
	}
	c := s.Store.Get()
	if !c.Claimed() {
		return nil, problem{http.StatusConflict, "This Keyhole hasn't been set up yet.", "unclaimed"}
	}
	ok, wait := s.sessions.Attempt(c.OwnerHash, q.Password)
	if wait > 0 {
		return nil, problem{http.StatusTooManyRequests, "Too many tries. Wait " + strconv.Itoa(int(wait.Seconds())+1) + " seconds.", "wait"}
	}
	if !ok {
		log.Printf("web: wrong owner password from %s", r.RemoteAddr)
		return nil, problem{http.StatusForbidden, "That isn't the owner password.", "password"}
	}
	if q.Now > 0 {
		s.Clock.FromBrowser(time.UnixMilli(q.Now))
	}
	if c.Zone == "" && zones.Rule(q.Zone) != "" { // set up by a version that didn't ask
		_ = s.Store.Update(func(c *config.Config) error { c.Zone = q.Zone; return nil })
	}
	s.startSession(w)
	return nil, nil
}

func (s *Server) signOut(w http.ResponseWriter, r *http.Request) (any, error) {
	if c, err := r.Cookie(cookieName); err == nil {
		s.sessions.Drop(c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Path: "/", MaxAge: -1})
	return nil, nil
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) (any, error) {
	c := s.Store.Get()
	running := 0
	for _, p := range s.Programs.List(c.Programs) {
		if p.Running {
			running++
		}
	}
	busy, done, all := s.Updates.Progress()
	net := s.Net.Status()
	for i, x := range net.Clients {
		net.Clients[i].Name = cmp.Or(c.Devices[x.MAC], x.Name)
	}
	out := map[string]any{
		"name": c.Name, "tag": c.Tag, "host": c.Hostname() + ".local", "version": s.Version,
		"board": s.Board, "storage": s.Storage, "now": time.Now().UnixMilli(),
		"health": s.Meter.Read(), "net": net,
		"settings": map[string]any{
			"ssid": c.Hotspot.SSID, "channel": c.Hotspot.Channel, "country": c.Country,
			"zone": c.Zone, "shareInternet": c.ShareInternet, "allowLAN": c.AllowLAN, "lightOff": c.LightOff, "home": c.Home != nil,
		},
		"programs": map[string]int{"total": len(c.Programs), "running": running},
		"pins":     s.Pins.InUse(),
		"update": map[string]any{"last": s.Updates.Last(), "busy": busy, "done": done, "all": all,
			"trial": s.Updates.OnTrial()},
	}
	s.extras(&c, out)
	// What the open page would ask for next can come along.
	if names := r.URL.Query().Get("with"); names != "" {
		also := map[string]handler{"programs": s.listPrograms, "pins": s.getPins, "sensors": s.getSensors, "apps": s.getApps,
			"tailnet": s.getTailnet, "ssh": s.getSSH, "network/blocking": s.getBlocking}
		with := map[string]any{}
		for _, name := range strings.Split(names, ",") {
			if f := also[name]; f != nil {
				if v, err := f(w, r); err == nil {
					with["/api/"+name] = v
				}
			}
		}
		out["with"] = with
	}
	return out, nil
}

// Network

func (s *Server) getHotspot(w http.ResponseWriter, r *http.Request) (any, error) {
	return s.Store.Get().Hotspot, nil
}

func (s *Server) setHotspot(w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct {
		config.Hotspot
		Country string `json:"country"`
	}
	if err := body(w, r, &q); err != nil {
		return nil, err
	}
	err := s.Store.Update(func(c *config.Config) error {
		c.Hotspot, c.Country = q.Hotspot, q.Country
		return nil
	})
	if err == nil {
		later(s.Net.Apply)
	}
	return nil, err
}

func (s *Server) setHome(w http.ResponseWriter, r *http.Request) (any, error) {
	var q homeRequest
	if err := body(w, r, &q); err != nil {
		return nil, err
	}
	h, err := q.home()
	if err != nil {
		return nil, err
	}
	err = s.Store.Update(func(c *config.Config) error { c.Home = h; return nil })
	if err == nil {
		later(s.Net.Apply)
	}
	return nil, err
}

func (s *Server) dropHome(w http.ResponseWriter, r *http.Request) (any, error) {
	err := s.Store.Update(func(c *config.Config) error { c.Home = nil; return nil })
	if err == nil {
		later(s.Net.Apply)
	}
	return nil, err
}

func (s *Server) netOptions(w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct {
		ShareInternet *bool `json:"shareInternet"`
		AllowLAN      *bool `json:"allowLAN"`
	}
	if err := body(w, r, &q); err != nil {
		return nil, err
	}
	err := s.Store.Update(func(c *config.Config) error {
		if q.ShareInternet != nil {
			c.ShareInternet = *q.ShareInternet
		}
		if q.AllowLAN != nil {
			c.AllowLAN = *q.AllowLAN
		}
		return nil
	})
	if err == nil {
		s.Net.Apply()
	}
	return nil, err
}

func (s *Server) scan(w http.ResponseWriter, r *http.Request) (any, error) {
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	if err := s.Net.Scan(ctx); err != nil {
		if errors.Is(err, netmgr.ErrScan) {
			return nil, problem{http.StatusServiceUnavailable, "Keyhole can't look for networks right now. The list shows what it saw earlier.", "scan"}
		}
		return nil, err
	}
	n := s.Net.Status().Wifi
	return map[string]any{"networks": n.Networks, "scanAge": n.ScanAge}, nil
}

// Files

func (s *Server) listFiles(w http.ResponseWriter, r *http.Request) (any, error) {
	l, err := s.Files.List(r.URL.Query().Get("path"))
	return map[string]any{"items": l}, err
}

func (s *Server) makeFolder(w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct{ Path string }
	if err := body(w, r, &q); err != nil {
		return nil, err
	}
	return nil, s.Files.Mkdir(q.Path)
}

func (s *Server) moveFile(w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct{ From, To string }
	if err := body(w, r, &q); err != nil {
		return nil, err
	}
	return nil, s.Files.Move(q.From, q.To)
}

func (s *Server) deleteFiles(w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct{ Paths []string }
	if err := body(w, r, &q); err != nil {
		return nil, err
	}
	for _, p := range q.Paths {
		if err := s.Files.Delete(p); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func (s *Server) copyFile(w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct{ From, To string }
	if err := body(w, r, &q); err != nil {
		return nil, err
	}
	_ = http.NewResponseController(w).SetReadDeadline(time.Time{}) // a big file takes a while
	return nil, s.Files.Copy(q.From, q.To)
}

func (s *Server) searchFiles(w http.ResponseWriter, r *http.Request) (any, error) {
	q := r.URL.Query()
	if strings.TrimSpace(q.Get("q")) == "" {
		return nil, config.ErrInvalid("Type part of a name to look for.")
	}
	l, all, err := s.Files.Search(q.Get("path"), strings.TrimSpace(q.Get("q")))
	return map[string]any{"items": l, "all": all}, err
}

func (s *Server) execFile(w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct {
		Path string
		On   bool
	}
	if err := body(w, r, &q); err != nil {
		return nil, err
	}
	return nil, s.Files.SetExec(q.Path, q.On)
}

func (s *Server) upload(w http.ResponseWriter, r *http.Request) (any, error) {
	q := r.URL.Query()
	err := s.Files.Save(q.Get("path"), r.Body, r.ContentLength, q.Get("replace") == "1")
	if errors.Is(err, fs.ErrExist) {
		return nil, problem{http.StatusConflict, "There is already a file with that name.", "exists"}
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, problem{http.StatusBadRequest, "The upload was cut off.", ""}
	}
	return nil, err
}

func (s *Server) getText(w http.ResponseWriter, r *http.Request) (any, error) {
	t, err := s.Files.Text(r.URL.Query().Get("path"))
	return map[string]string{"text": t}, err
}

func (s *Server) download(w http.ResponseWriter, r *http.Request) (any, error) {
	p := r.URL.Query().Get("path")
	f, fi, err := s.Files.OpenFile(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	name := path.Base(path.Clean("/" + p))
	if name == "/" {
		name = "keyhole-files"
	}
	// Always a download, never shown in the page's own origin.
	attach := func(n string) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": n}))
	}
	if !fi.IsDir() {
		attach(name)
		http.ServeContent(w, r, "", fi.ModTime(), f)
		return nil, handled
	}
	attach(name + ".zip")
	if err := s.Files.Zip(p, w); err != nil {
		log.Printf("web: zip %s: %v", p, err)
		panic(http.ErrAbortHandler) // so the browser doesn't mistake it for a whole file
	}
	return nil, handled
}

// Programs

func (s *Server) listPrograms(w http.ResponseWriter, r *http.Request) (any, error) {
	return map[string]any{"items": s.Programs.List(s.Store.Get().Programs)}, nil
}

func (s *Server) saveProgram(w http.ResponseWriter, r *http.Request) (any, error) {
	var p config.Program
	if err := body(w, r, &p); err != nil {
		return nil, err
	}
	if err := programs.Check(&p); err != nil {
		return nil, err
	}
	err := s.Store.Update(func(c *config.Config) error {
		if p.ID == "" {
			if len(c.Programs) >= 50 {
				return config.ErrInvalid("That's as many programs as Keyhole can keep track of.")
			}
			p.ID = programs.NewID()
			c.Programs = append(c.Programs, p)
			return nil
		}
		for i := range c.Programs {
			if c.Programs[i].ID == p.ID {
				c.Programs[i] = p
				return nil
			}
		}
		return config.ErrInvalid("That program doesn't exist any more.")
	})
	if err != nil {
		return nil, err
	}
	s.Programs.Load(s.Store.Get().Programs, false)
	if p.When == "pin" {
		s.listenOn(p.Pin, p.Edge)
	}
	return map[string]string{"id": p.ID}, nil
}

// listenOn sets a pin up as an input if nothing is using it, resting at the
// opposite level, so a button wired between the pin and ground (or 3.3 V) works
// without any other parts.
func (s *Server) listenOn(n int, edge string) {
	if g, err := s.Pins.Get(n); err != nil || g.Mode != "" {
		return
	}
	p := config.Pin{Mode: "in", Pull: "down"}
	if edge == "low" {
		p.Pull = "up"
	}
	if err := s.Pins.Set(n, p); err != nil {
		log.Printf("pins: GPIO %d: %v", n, err)
		return
	}
	_ = s.Store.Update(func(c *config.Config) error { c.Pins[n] = p; return nil })
}

func (s *Server) deleteProgram(w http.ResponseWriter, r *http.Request) (any, error) {
	id := r.PathValue("id")
	err := s.Store.Update(func(c *config.Config) error {
		for i := range c.Programs {
			if c.Programs[i].ID == id {
				c.Programs = append(c.Programs[:i], c.Programs[i+1:]...)
				return nil
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.Programs.Load(s.Store.Get().Programs, false)
	return nil, nil
}

func (s *Server) runProgram(w http.ResponseWriter, r *http.Request) (any, error) {
	switch id := r.PathValue("id"); r.PathValue("do") {
	case "start":
		return nil, s.Programs.Start(id)
	case "stop":
		return nil, s.Programs.Stop(id)
	}
	return nil, problem{http.StatusNotFound, "Programs can only be started or stopped.", ""}
}

func (s *Server) programLog(w http.ResponseWriter, r *http.Request) (any, error) {
	t, err := s.Programs.Log(r.PathValue("id"))
	return map[string]string{"text": t}, err
}

// Pins

func (s *Server) getPins(w http.ResponseWriter, r *http.Request) (any, error) {
	p, err := s.Pins.All()
	return map[string]any{"pins": p}, err
}

func (s *Server) setPin(w http.ResponseWriter, r *http.Request) (any, error) {
	n, err := strconv.Atoi(r.PathValue("bcm"))
	if err != nil {
		return nil, problem{http.StatusNotFound, "No such pin.", ""}
	}
	var p config.Pin
	if err := body(w, r, &p); err != nil {
		return nil, err
	}
	if err := s.Pins.Set(n, p); err != nil {
		return nil, err
	}
	err = s.Store.Update(func(c *config.Config) error {
		if p.Mode == "" {
			delete(c.Pins, n)
		} else {
			c.Pins[n] = p
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.Pins.Get(n)
}

// Terminal

func (s *Server) terminal(w http.ResponseWriter, r *http.Request) (any, error) {
	if !sameOrigin(r) {
		return nil, problem{http.StatusForbidden, "The terminal can only be opened from Keyhole's own page.", ""}
	}
	id, _ := strconv.Atoi(r.URL.Query().Get("id"))
	c, err := ws.Upgrade(w, r)
	if err != nil {
		return nil, handled
	}
	if id == 0 {
		log.Printf("terminal: opened from %s", r.RemoteAddr)
	}
	if err := s.Terms.Serve(c, id); err != nil {
		log.Printf("terminal: %v", err)
	}
	return nil, handled
}

func (s *Server) listTerminals(w http.ResponseWriter, r *http.Request) (any, error) {
	return map[string]any{"items": s.Terms.List()}, nil
}

func (s *Server) closeTerminal(w http.ResponseWriter, r *http.Request) (any, error) {
	id, _ := strconv.Atoi(r.PathValue("id"))
	s.Terms.Close(id)
	return nil, nil
}

func (s *Server) getHistory(w http.ResponseWriter, r *http.Request) (any, error) {
	p := s.History.Points()
	temp, cpu, mem := make([]int, len(p)), make([]int, len(p)), make([]int, len(p))
	for i, x := range p {
		temp[i], cpu[i], mem[i] = int(x.Temp), int(x.CPU), int(x.Mem)
	}
	return map[string]any{"temp": temp, "cpu": cpu, "mem": mem}, nil
}

// System

func (s *Server) rename(w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct{ Name, Tag string }
	if err := body(w, r, &q); err != nil {
		return nil, err
	}
	err := s.Store.Update(func(c *config.Config) error { c.Name, c.Tag = q.Name, q.Tag; return nil })
	c := s.Store.Get()
	return map[string]string{"host": c.Hostname() + ".local"}, err
}

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct{ Old, New string }
	if err := body(w, r, &q); err != nil {
		return nil, err
	}
	if err := s.confirm(q.Old); err != nil {
		return nil, err
	}
	if err := checkOwnerPassword(q.New); err != nil {
		return nil, err
	}
	h, err := auth.Hash(q.New)
	if err != nil {
		return nil, err
	}
	if err := s.Store.Update(func(c *config.Config) error { c.OwnerHash = h; return nil }); err != nil {
		return nil, err
	}
	s.sessions.DropAll() // sign out everyone else
	s.Terms.LetGo()
	s.startSession(w)
	return nil, nil
}

func (s *Server) confirm(password string) error {
	ok, wait := s.sessions.Attempt(s.Store.Get().OwnerHash, password)
	if wait > 0 {
		return problem{http.StatusTooManyRequests, "Too many tries. Wait " + strconv.Itoa(int(wait.Seconds())+1) + " seconds.", "wait"}
	}
	if !ok {
		return problem{http.StatusForbidden, "That isn't the owner password.", "password"}
	}
	return nil
}

func (s *Server) light(w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct{ Off bool }
	if err := body(w, r, &q); err != nil {
		return nil, err
	}
	defer s.Net.Apply()
	return nil, s.Store.Update(func(c *config.Config) error { c.LightOff = q.Off; return nil })
}

func (s *Server) setZone(w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct{ Zone string }
	if err := body(w, r, &q); err != nil {
		return nil, err
	}
	if zones.Rule(q.Zone) == "" {
		return nil, config.ErrInvalid("Keyhole doesn't know that time zone.")
	}
	return nil, s.Store.Update(func(c *config.Config) error { c.Zone = q.Zone; return nil })
}

// backupFile is what the owner downloads to be able to rebuild this Keyhole on
// another card or board. The owner password stays out of it.
type backupFile struct {
	Keyhole  string        `json:"keyhole"` // version that made it
	Made     string        `json:"made"`
	Settings config.Config `json:"settings"`
}

func (s *Server) backup(w http.ResponseWriter, r *http.Request) (any, error) {
	c := s.Store.Get()
	c.OwnerHash, c.Tailnet.AuthKey = "", ""
	b, err := json.MarshalIndent(backupFile{s.Version, time.Now().UTC().Format(time.RFC3339), c}, "", "  ")
	if err != nil {
		return nil, err
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": c.Hostname() + "-settings.json"}))
	w.Write(b)
	return nil, handled
}

func (s *Server) restore(w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct {
		Password string     `json:"password"`
		Backup   backupFile `json:"backup"`
	}
	if err := bigBody(w, r, &q, 1<<20); err != nil {
		return nil, config.ErrInvalid("That isn't a settings backup from Keyhole.")
	}
	if err := s.confirm(q.Password); err != nil {
		return nil, err
	}
	n := q.Backup.Settings
	if q.Backup.Keyhole == "" || n.Name == "" {
		return nil, config.ErrInvalid("That isn't a settings backup from Keyhole.")
	}
	if len(n.Programs) > 50 {
		return nil, config.ErrInvalid("That backup has more programs than Keyhole can look after.")
	}
	seen := map[string]bool{}
	for i := range n.Programs {
		p := &n.Programs[i]
		if err := programs.Check(p); err != nil {
			return nil, err
		}
		if !programs.GoodID(p.ID) || seen[p.ID] { // it becomes a file name
			p.ID = programs.NewID()
		}
		seen[p.ID] = true
	}
	for k, p := range n.Pins {
		if k < gpio.First || k > gpio.Last || p.Mode != "in" && p.Mode != "out" {
			delete(n.Pins, k)
		}
	}
	if n.Pins == nil {
		n.Pins = map[int]config.Pin{}
	}
	if err := s.checkExtras(&n); err != nil {
		return nil, err
	}
	if zones.Rule(n.Zone) == "" {
		n.Zone = ""
	}
	old := s.Store.Get()
	err := s.Store.Update(func(c *config.Config) error {
		n.OwnerHash = c.OwnerHash
		*c = n
		return nil
	})
	if err != nil {
		return nil, err
	}
	for k := range old.Pins {
		if _, ok := n.Pins[k]; !ok {
			_ = s.Pins.Set(k, config.Pin{})
		}
	}
	for k, p := range n.Pins {
		if err := s.Pins.Set(k, p); err != nil {
			log.Printf("pins: GPIO %d: %v", k, err)
		}
	}
	c := s.Store.Get()
	s.Programs.Load(c.Programs, false)
	log.Print("settings: restored from a backup")
	later(func() { s.Net.Apply(); s.applyExtras() })
	return map[string]any{"ssid": c.Hotspot.SSID, "host": c.Hostname() + ".local",
		"moved": old.Hotspot.SSID != c.Hotspot.SSID || old.Hotspot.Password != c.Hotspot.Password}, nil
}

func (s *Server) restart(w http.ResponseWriter, r *http.Request) (any, error) {
	later(s.Power.Restart)
	return nil, nil
}

func (s *Server) off(w http.ResponseWriter, r *http.Request) (any, error) {
	later(s.Power.Off)
	return nil, nil
}

func (s *Server) erase(w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct{ Password string }
	if err := body(w, r, &q); err != nil {
		return nil, err
	}
	if err := s.confirm(q.Password); err != nil {
		return nil, err
	}
	if err := s.Erase(); err != nil {
		return nil, err
	}
	later(s.Power.Restart)
	return nil, nil
}

func (s *Server) getLog(w http.ResponseWriter, r *http.Request) (any, error) {
	return map[string]any{"lines": s.Log.Lines(400)}, nil
}

func (s *Server) getReport(w http.ResponseWriter, r *http.Request) (any, error) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="keyhole-report.txt"`)
	if err := s.Report(w); err != nil {
		log.Printf("web: report: %v", err)
	}
	return nil, handled
}

func (s *Server) putUpdate(w http.ResponseWriter, r *http.Request) (any, error) {
	if r.ContentLength > 200<<20 {
		return nil, config.ErrInvalid("That file is too big to be a Keyhole OS update.")
	}
	m, err := s.Updates.Install(http.MaxBytesReader(w, r.Body, 200<<20), s.Version)
	if err != nil {
		return nil, err
	}
	return map[string]string{"version": m.Version, "built": m.Built}, nil
}

func (s *Server) startUpdate(w http.ResponseWriter, r *http.Request) (any, error) {
	if err := s.Updates.Begin(); err != nil {
		return nil, err
	}
	later(s.Power.TryUpdate)
	return nil, nil
}

func (s *Server) updateSeen(w http.ResponseWriter, r *http.Request) (any, error) {
	if st := s.Updates.Last().State; st == "done" || st == "failed" {
		s.Updates.Forget()
	}
	return nil, nil
}
