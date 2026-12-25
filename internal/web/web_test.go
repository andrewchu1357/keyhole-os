package web

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"keyhole/internal/apps"
	"keyhole/internal/config"
	"keyhole/internal/files"
	"keyhole/internal/gadget"
	"keyhole/internal/gpio"
	"keyhole/internal/logbuf"
	"keyhole/internal/mqtt"
	"keyhole/internal/netmgr"
	"keyhole/internal/netsrv"
	"keyhole/internal/notify"
	"keyhole/internal/programs"
	"keyhole/internal/sensors"
	"keyhole/internal/sys"
	"keyhole/internal/tailnet"
	"keyhole/internal/term"
	"keyhole/internal/update"
)

type fakeNet struct {
	refuse  atomic.Bool
	applied atomic.Int32
}

func (n *fakeNet) Status() netmgr.Status {
	return netmgr.Status{Wifi: netmgr.WifiStatus{Present: true, Hotspot: "on"}}
}
func (n *fakeNet) Apply()                              { n.applied.Add(1) }
func (n *fakeNet) Scan(context.Context) error          { return nil }
func (n *fakeNet) Allowed(netip.Addr, netip.Addr) bool { return !n.refuse.Load() }

type pins struct{ m map[int]config.Pin }

func (p *pins) Set(n int, v config.Pin) error {
	if n < 2 || n > 27 {
		return config.ErrInvalid("no such pin")
	}
	p.m[n] = v
	return nil
}
func (p *pins) Get(n int) (gpio.Pin, error) {
	return gpio.Pin{BCM: n, Mode: p.m[n].Mode, High: p.m[n].High}, nil
}
func (p *pins) All() ([]gpio.Pin, error) { return nil, nil }
func (p *pins) InUse() int               { return len(p.m) }

type fakeSSH struct{ applied atomic.Int32 }

func (f *fakeSSH) Apply(config.Config)     { f.applied.Add(1) }
func (f *fakeSSH) Running() (bool, string) { return true, "" }
func (f *fakeSSH) Fingerprint() string     { return "SHA256:x" }

type fakeTail struct{ applied, left atomic.Int32 }

func (f *fakeTail) Status() tailnet.Status { return tailnet.Status{State: "off"} }
func (f *fakeTail) Glance() tailnet.Status { return f.Status() }
func (f *fakeTail) Peers() []tailnet.Peer  { return nil }
func (f *fakeTail) Host() string           { return "attic-pi-1.tail1.ts.net" }
func (f *fakeTail) Apply()                 { f.applied.Add(1) }
func (f *fakeTail) Leave() error           { f.left.Add(1); return nil }

// noRun has the real rules for apps' settings, without starting anything.
type noRun struct{ *apps.Set }

func (noRun) Apply(map[string]config.App) {}

type power struct{ restarted, off atomic.Bool }

func (p *power) Off()       { p.off.Store(true) }
func (p *power) Restart()   { p.restarted.Store(true) }
func (p *power) TryUpdate() {}

type rig struct {
	*testing.T
	s   *Server
	net *fakeNet
	h   http.Handler
}

func newRig(t *testing.T) *rig {
	log.SetOutput(io.Discard)
	dir := t.TempDir()
	first, _ := config.FirstStart(nil, "BEEF")
	store, _, err := config.Open(filepath.Join(dir, "config.json"), first)
	if err != nil {
		t.Fatal(err)
	}
	fdir := filepath.Join(dir, "files")
	fs, err := files.Open(fdir, false)
	if err != nil {
		t.Fatal(err)
	}
	n := &fakeNet{}
	progs := &programs.Set{Dir: fdir, Name: func() string { return "x" }}
	t.Cleanup(progs.Close)
	progs.Load(nil, true)
	readings := &sensors.Store{Path: dir + "/readings"}
	adir := filepath.Join(dir, "apps")
	os.Mkdir(adir, 0o755)
	os.WriteFile(adir+"/broker.json", []byte(`{"id":"broker","name":"Broker","uid":3001,"settings":[{"key":"user","label":"User name"},{"key":"password","label":"Password","kind":"password"},{"key":"bridge","label":"Bridge","kind":"host"}]}`), 0o644)
	os.WriteFile(adir+"/broker.sqfs", []byte("x"), 0o644)
	addons := &apps.Set{Dir: adir, Data: dir + "/app-data"}
	addons.Open()
	conf := func() config.Sensors { c := store.Get(); return c.Sensors }
	s := &Server{SSH: &fakeSSH{}, Blocker: &netsrv.Blocker{Path: dir + "/blocklist"}, Tailnet: &fakeTail{}, Sensors: readings,
		Probes: &sensors.Poller{Store: readings, Conf: conf}, MQTT: &mqtt.Link{Conf: store.Get}, USB: &gadget.Port{Data: dir, Files: fdir}, Apps: noRun{addons},
		Notify: &notify.Sender{Conf: func() (string, string) { c := store.Get(); return c.Notify.URL, c.Name }}, Wake: func(m net.HardwareAddr) error { woken = append(woken, m.String()); return nil },
		Store: store, Net: n, Pins: &pins{map[int]config.Pin{}}, Power: &power{}, Files: fs, Programs: progs,
		Updates: &update.Updater{Boot: dir, Slot: "a", State: dir + "/update.json"}, Clock: &sys.Clock{Path: dir + "/clock"},
		Meter: &sys.Meter{Data: fdir}, Log: logbuf.New(""), Version: "1",
		History: &sys.History{Meter: &sys.Meter{Data: fdir}}, Terms: &term.Set{Dir: fdir, Env: func() []string { return nil }},
		Assets: fstest.MapFS{"index.html": {Data: []byte("<title>Keyhole</title>")}, "a.ttf": {Data: []byte("font")}},
		Erase:  func() error { return nil }, Report: func(w io.Writer) error { return nil }}
	return &rig{t, s, n, s.Handler()}
}

type opt func(*http.Request)

func cookie(c string) opt    { return func(r *http.Request) { r.Header.Set("Cookie", c) } }
func header(k, v string) opt { return func(r *http.Request) { r.Header.Set(k, v) } }
func host(h string) opt      { return func(r *http.Request) { r.Host = h } }

func (r *rig) do(method, path, body string, opts ...opt) *httptest.ResponseRecorder {
	r.Helper()
	q := httptest.NewRequest(method, path, strings.NewReader(body))
	q.Host, q.RemoteAddr = "10.55.0.1", "10.55.0.20:4000"
	for _, o := range opts {
		o(q)
	}
	w := httptest.NewRecorder()
	r.h.ServeHTTP(w, q)
	return w
}

func session(w *httptest.ResponseRecorder) string {
	c, _, _ := strings.Cut(w.Header().Get("Set-Cookie"), ";")
	return c
}

const claim = `{"name":"Attic Pi","tag":"blue","country":"NL","ssid":"Attic Pi","wifiPassword":"green-kettles","ownerPassword":"open-sesame"}`

func (r *rig) claim() string {
	r.Helper()
	w := r.do("POST", "/api/setup", claim)
	if w.Code != 200 {
		r.Fatal(w.Code, w.Body)
	}
	return session(w)
}

var woken []string // by the pretend network

func TestSetup(t *testing.T) {
	r := newRig(t)
	for name, edit := range map[string][2]string{
		"short owner password":     {"open-sesame", "short"},
		"short Wi-Fi password":     {"green-kettles", "short"},
		"well-known password":      {"green-kettles", "keyhole-setup"},
		"no country":               {`"NL"`, `""`},
		"no name":                  {`"name":"Attic Pi"`, `"name":" "`},
		"home and hotspot clash":   {`}`, `,"home":{"ssid":"Attic Pi","password":"whatever-1"}}`},
		"home password impossible": {`}`, `,"home":{"ssid":"Maple","password":"short"}}`},
		"not JSON":                 {`{`, `<`},
	} {
		if w := r.do("POST", "/api/setup", strings.Replace(claim, edit[0], edit[1], 1)); w.Code != 400 {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if c := r.s.Store.Get(); c.Claimed() {
		t.Fatal("a refused setup still claimed it")
	}
	c := r.claim()
	if c == "" || r.do("GET", "/api/status", "", cookie(c)).Code != 200 {
		t.Error("not signed in after setup")
	}
	for _, p := range []string{"/api/setup", "/api/setup/scan"} {
		if w := r.do("POST", p, claim); w.Code != 409 && w.Code != 403 {
			t.Errorf("%s worked twice: %d", p, w.Code)
		}
	}
	if b := r.do("GET", "/api/hello", "").Body.String(); strings.Contains(b, "networks") || strings.Contains(b, "green-kettles") {
		t.Error("says too much to strangers:", b)
	}
}

// Every address the page uses, apart from the three open ones, needs the owner.
func TestOwnerOnly(t *testing.T) {
	src, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	r := newRig(t)
	check := func(when string) {
		n := 0
		for _, m := range regexp.MustCompile(`m\.Handle\("(\w+) (/api/[^"]+)"`).FindAllStringSubmatch(string(src), -1) {
			p := strings.NewReplacer("{id}", "x", "{do}", "start", "{bcm}", "5").Replace(m[2])
			if p == "/api/hello" || p == "/api/setup" || p == "/api/setup/scan" || p == "/api/signin" {
				continue
			}
			n++
			for _, o := range []opt{func(*http.Request) {}, cookie("keyhole="), cookie("keyhole=0000")} {
				if w := r.do(m[1], p, "{}", o); w.Code != 401 {
					t.Errorf("%s: %s %s answered %d", when, m[1], p, w.Code)
				}
			}
		}
		if n < 72 {
			t.Errorf("only found %d addresses", n)
		}
	}
	check("before setup")
	c := r.claim()
	check("after setup")
	if w := r.do("POST", "/api/signout", "{}", cookie(c)); w.Code != 200 {
		t.Error(w.Code)
	}
	if w := r.do("GET", "/api/status", "", cookie(c)); w.Code != 401 {
		t.Error("still signed in after signing out")
	}
}

func TestDoor(t *testing.T) {
	r := newRig(t)
	c := r.claim()
	if w := r.do("GET", "/generate_204", "", host("connectivitycheck.gstatic.com")); w.Code != 302 || !strings.HasPrefix(w.Header().Get("Location"), "http://10.55.0.1/") {
		t.Error("phones wouldn't pop up the page:", w.Code, w.Header())
	}
	// A hostile site can point its own name at us. It must learn nothing.
	for _, p := range []string{"/api/hello", "/api/status", "/"} {
		if w := r.do("GET", p, "", host("evil.example"), cookie(c)); w.Code != 302 || strings.Contains(w.Body.String(), "Attic") {
			t.Error(p, w.Code, w.Body)
		}
	}
	if w := r.do("POST", "/api/system/off", "{}", host("evil.example"), cookie(c)); w.Code != 421 {
		t.Error(w.Code)
	}
	for _, h := range []string{"attic-pi-1.tail1.ts.net", "attic-pi-1", "attic-pi", "attic-pi.local", "ATTIC-PI.local.", "keyhole.local", "10.55.1.1", "192.168.1.7:80"} {
		if w := r.do("GET", "/api/hello", "", host(h)); w.Code != 200 {
			t.Error(h, w.Code)
		}
	}
	// Another site the owner has open can't press buttons here.
	for _, o := range []opt{header("Sec-Fetch-Site", "cross-site"), header("Origin", "http://evil.example")} {
		if w := r.do("POST", "/api/system/off", "{}", cookie(c), o); w.Code != 403 {
			t.Error("cross-site:", w.Code)
		}
	}
	if w := r.do("GET", "/api/terminal", "", cookie(c), header("Origin", "http://evil.example")); w.Code != 403 {
		t.Error("terminal from another site:", w.Code)
	}
	if w := r.do("GET", "/api/terminal", "", cookie(c)); w.Code != 403 {
		t.Error("terminal without an origin:", w.Code)
	}
	if p := r.s.Power.(*power); p.off.Load() {
		t.Error("it was switched off")
	}
	r.net.refuse.Store(true)
	for _, p := range []string{"/", "/api/hello", "/api/status"} {
		if w := r.do("GET", p, "", cookie(c)); w.Code != 403 {
			t.Error("home network:", p, w.Code)
		}
	}
}

func TestSignIn(t *testing.T) {
	r := newRig(t)
	old := r.claim()
	if w := r.do("POST", "/api/signin", `{"password":"nope"}`); w.Code != 403 || session(w) != "" {
		t.Error(w.Code, w.Header())
	}
	w := r.do("POST", "/api/signin", `{"password":"open-sesame"}`)
	h := w.Header().Get("Set-Cookie")
	if w.Code != 200 || !strings.Contains(h, "HttpOnly") || !strings.Contains(h, "SameSite=Strict") {
		t.Error(w.Code, h)
	}
	if w := r.do("POST", "/api/system/password", `{"old":"nope","new":"another-one"}`, cookie(old)); w.Code != 403 {
		t.Error(w.Code)
	}
	w = r.do("POST", "/api/system/password", `{"old":"open-sesame","new":"another-one"}`, cookie(old))
	if w.Code != 200 || r.do("GET", "/api/status", "", cookie(session(w))).Code != 200 {
		t.Error("the browser that changed it should stay signed in:", w.Code, w.Body)
	}
	if r.do("GET", "/api/status", "", cookie(old)).Code != 401 {
		t.Error("other browsers should be signed out")
	}
	for i := 0; i < 12; i++ {
		w = r.do("POST", "/api/signin", `{"password":"guess"}`)
	}
	if w.Code != 429 {
		t.Error("guessing isn't slowed down:", w.Code)
	}
}

func TestFilesAndPins(t *testing.T) {
	r := newRig(t)
	c := cookie(r.claim())
	if w := r.do("PUT", "/api/files/upload?path=a.html", "<script>", c); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if w := r.do("PUT", "/api/files/upload?path=a.html", "other", c); w.Code != 409 {
		t.Error("overwrote without asking:", w.Code)
	}
	w := r.do("GET", "/api/files/get?path=a.html", "", c)
	if w.Body.String() != "<script>" || w.Header().Get("Content-Type") != "application/octet-stream" || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment") {
		t.Error("uploaded pages must never run here:", w.Header())
	}
	for _, p := range []string{"../config.json", "/../config.json", "a/../../config.json"} {
		if w := r.do("GET", "/api/files/get?path="+p, "", c); strings.Contains(w.Body.String(), "ownerHash") {
			t.Error("escaped the files folder with", p)
		}
	}
	if w := r.do("POST", "/api/pins/17", `{"mode":"out","high":true}`, c); w.Code != 200 || !strings.Contains(w.Body.String(), `"high":true`) {
		t.Error(w.Code, w.Body)
	}
	if got := r.s.Store.Get().Pins[17]; !got.High {
		t.Error("the pin wasn't remembered")
	}
	if w := r.do("POST", "/api/pins/99", `{"mode":"out"}`, c); w.Code != 400 || len(r.s.Store.Get().Pins) != 1 {
		t.Error(w.Code)
	}
}

func TestHotspotChange(t *testing.T) {
	r := newRig(t)
	c := cookie(r.claim())
	time.Sleep(1700 * time.Millisecond) // the restart after setup
	n := r.net.applied.Load()
	if w := r.do("POST", "/api/network/hotspot", `{"ssid":"New","password":"short","channel":0,"country":"NL"}`, c); w.Code != 400 {
		t.Error(w.Code)
	}
	if w := r.do("POST", "/api/network/hotspot", `{"ssid":"New","password":"long-enough","channel":0,"country":"NL"}`, c); w.Code != 200 {
		t.Error(w.Code, w.Body)
	}
	if r.net.applied.Load() != n {
		t.Error("the network restarted before the reply could get out")
	}
	time.Sleep(1700 * time.Millisecond)
	if r.net.applied.Load() != n+1 || r.s.Store.Get().Hotspot.SSID != "New" {
		t.Error("not applied")
	}
}

func TestAssets(t *testing.T) {
	r := newRig(t)
	w := r.do("GET", "/", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Keyhole") || !strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'self'") {
		t.Error(w.Code, w.Header())
	}
	if w := r.do("GET", "/a.ttf", ""); w.Header().Get("Content-Type") != "font/ttf" {
		t.Error(w.Header())
	}
	if w := r.do("GET", "/../server.go", ""); w.Code == 200 {
		t.Error("escaped the page's folder")
	}
	var v map[string]any
	if w := r.do("GET", "/api/hello", ""); json.Unmarshal(w.Body.Bytes(), &v) != nil || v["claimed"] != false {
		t.Error(w.Body)
	}
}

// What the build puts into the program: packed files, and what they are called
// together.
func TestBuiltAssets(t *testing.T) {
	r := newRig(t)
	pack := func(s string) *fstest.MapFile {
		var b bytes.Buffer
		z := gzip.NewWriter(&b)
		z.Write([]byte(s))
		z.Close()
		return &fstest.MapFile{Data: b.Bytes()}
	}
	r.s.Assets = fstest.MapFS{"edition": {Data: []byte("abc123")}, "index.html.gz": pack("<title>Keyhole</title>"), "pages/home.js.gz": pack("export {}")}
	w := r.do("GET", "/", "")
	if w.Code != 200 || w.Body.String() != "<title>Keyhole</title>" || w.Header().Get("Cache-Control") != "no-cache" {
		t.Error(w.Code, w.Header(), w.Body)
	}
	if w := r.do("GET", "/", "", header("If-None-Match", w.Header().Get("ETag"))); w.Code != 304 || w.Body.Len() != 0 {
		t.Error(w.Code)
	}
	w = r.do("GET", "/v/abc123/pages/home.js", "", header("Accept-Encoding", "gzip, br"))
	if z, err := gzip.NewReader(w.Body); err != nil || w.Header().Get("Content-Encoding") != "gzip" || !strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
		t.Error(err, w.Header())
	} else if b, _ := io.ReadAll(z); string(b) != "export {}" {
		t.Errorf("%q", b)
	}
	// A page from before an update still gets its files, but won't keep them.
	if w := r.do("GET", "/v/older/pages/home.js", ""); w.Code != 200 || w.Body.String() != "export {}" || w.Header().Get("Cache-Control") != "no-cache" {
		t.Error(w.Code, w.Header())
	}
	for _, p := range []string{"/v/abc123/pages", "/v/abc123/nothing.js", "/edition", "/pages", "/v/abc123/v/abc123/index.html"} {
		if w := r.do("GET", p, ""); w.Code != 404 {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
}

func TestStatusBringsMore(t *testing.T) {
	r := newRig(t)
	c := cookie(r.claim())
	var v struct{ With map[string]map[string]any }
	w := r.do("GET", "/api/status?with=programs,pins,network/blocking,hello,system/backup,", "", c)
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || w.Code != 200 {
		t.Fatal(w.Code, err)
	}
	if len(v.With) != 3 || v.With["/api/programs"]["items"] == nil || v.With["/api/pins"] == nil || v.With["/api/network/blocking"]["status"] == nil {
		t.Errorf("%v", v.With)
	}
	if b := r.do("GET", "/api/status", "", c).Body.String(); strings.Contains(b, `"with"`) {
		t.Error("brought something nobody asked for")
	}
	if w := r.do("GET", "/api/status?with=programs", ""); w.Code != 401 {
		t.Error(w.Code)
	}
}

func TestBackupAndRestore(t *testing.T) {
	r := newRig(t)
	c := r.claim()
	ok := func(method, path, body string) string {
		t.Helper()
		w := r.do(method, path, body, cookie(c))
		if w.Code != 200 {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		return w.Body.String()
	}
	ok("POST", "/api/system/zone", `{"zone":"Europe/Amsterdam"}`)
	if r.do("POST", "/api/system/zone", `{"zone":"Mars/Base"}`, cookie(c)).Code != 400 {
		t.Error("took a made-up time zone")
	}
	ok("POST", "/api/programs", `{"name":"Bell","command":"echo ding","when":"pin","pin":5,"edge":"low"}`)
	if p := r.s.Store.Get().Pins[5]; p.Mode != "in" || p.Pull != "up" {
		t.Errorf("the pin to watch wasn't set up: %+v", p)
	}
	saved := ok("GET", "/api/system/backup", "")
	if strings.Contains(saved, "pbkdf2") || !strings.Contains(saved, "green-kettles") {
		t.Error("wrong contents:", saved)
	}
	ok("POST", "/api/system/name", `{"name":"Other","tag":"red"}`)
	ok("POST", "/api/pins/5", `{"mode":""}`)
	ok("POST", "/api/pins/6", `{"mode":"out","high":true}`)
	id := r.s.Store.Get().Programs[0].ID
	ok("DELETE", "/api/programs/"+id, "")
	hash := r.s.Store.Get().OwnerHash

	send := func(pw, b string) int {
		return r.do("POST", "/api/system/restore", `{"password":"`+pw+`","backup":`+b+`}`, cookie(c)).Code
	}
	if send("wrong-one", saved) != 403 {
		t.Error("restored without the password")
	}
	for _, junk := range []string{`{}`, `[]`, `{"keyhole":"1","settings":{"name":"x"}}`, strings.Replace(saved, `"ding"`, ``, 1)[:40]} {
		if n := send("open-sesame", junk); n != 400 {
			t.Errorf("junk %q gave %d", junk, n)
		}
	}
	nasty := strings.Replace(saved, id, "../../etc/passwd", 1)
	if n := send("open-sesame", nasty); n != 200 {
		t.Fatal(n)
	}
	got := r.s.Store.Get()
	if got.Name != "Attic Pi" || got.Tag != "blue" || got.Zone != "Europe/Amsterdam" || got.OwnerHash != hash || len(got.Programs) != 1 || strings.Contains(got.Programs[0].ID, "/") {
		t.Errorf("%+v", got)
	}
	m := r.s.Pins.(*pins).m
	if m[5].Mode != "in" || m[6].Mode != "" {
		t.Errorf("pins weren't put back: %+v", m)
	}
	if !strings.Contains(ok("GET", "/api/history", ""), `"temp":[]`) || !strings.Contains(ok("GET", "/api/terminals", ""), `"items":[]`) {
		t.Error("history and terminals should start empty")
	}
}
