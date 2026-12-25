// Package web serves the page that is Keyhole's only screen.
package web

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"keyhole/internal/auth"
	"keyhole/internal/config"
	"keyhole/internal/files"
	"keyhole/internal/gpio"
	"keyhole/internal/logbuf"
	"keyhole/internal/netmgr"
	"keyhole/internal/netsrv"
	"keyhole/internal/programs"
	"keyhole/internal/sensors"
	"keyhole/internal/sys"
	"keyhole/internal/term"
	"keyhole/internal/update"
)

// Network is the part of the network manager the page needs.
type Network interface {
	Status() netmgr.Status
	Apply()
	Scan(context.Context) error
	Allowed(from, to netip.Addr) bool
}

// Pins is the 40-pin header.
type Pins interface {
	Set(int, config.Pin) error
	Get(int) (gpio.Pin, error)
	All() ([]gpio.Pin, error)
	InUse() int
}

// Power turns the machine off and on.
type Power interface {
	Off()
	Restart()
	TryUpdate()
}

// Server is the web page and its API.
type Server struct {
	Store    *config.Store
	Net      Network
	Pins     Pins
	Power    Power
	Files    *files.Store
	Programs *programs.Set
	Updates  *update.Updater
	Clock    *sys.Clock
	Meter    *sys.Meter
	History  *sys.History
	Terms    *term.Set
	Log      *logbuf.Buffer
	Board    sys.Board
	Version  string
	Assets   fs.FS  // holds name.gz files, or plain files in development
	Storage  string // non-empty when the SD card's storage couldn't be used
	Erase    func() error
	Report   func(io.Writer) error

	SSH     SSH
	Blocker *netsrv.Blocker
	Tailnet Tailnet
	Sensors *sensors.Store
	Probes  Probes
	MQTT    MQTT
	USB     USB
	Apps    Apps
	Notify  Notifier
	Wake    func(net.HardwareAddr) error // turns a sleeping computer on

	sessions *auth.Sessions
	claim    sync.Mutex
}

// Handler builds the HTTP handler.
func (s *Server) Handler() http.Handler {
	s.sessions = auth.NewSessions()
	m := http.NewServeMux()

	m.Handle("GET /api/hello", s.open(s.hello))
	m.Handle("POST /api/setup", s.open(s.setup))
	m.Handle("POST /api/setup/scan", s.open(s.setupScan))
	m.Handle("POST /api/signin", s.open(s.signIn))
	m.Handle("POST /api/signout", s.owner(s.signOut))
	m.Handle("GET /api/status", s.owner(s.status))

	m.Handle("GET /api/network/hotspot", s.owner(s.getHotspot))
	m.Handle("POST /api/network/hotspot", s.owner(s.setHotspot))
	m.Handle("POST /api/network/home", s.owner(s.setHome))
	m.Handle("DELETE /api/network/home", s.owner(s.dropHome))
	m.Handle("POST /api/network/options", s.owner(s.netOptions))
	m.Handle("POST /api/network/scan", s.owner(s.scan))

	m.Handle("GET /api/files", s.owner(s.listFiles))
	m.Handle("POST /api/files/folder", s.owner(s.makeFolder))
	m.Handle("POST /api/files/move", s.owner(s.moveFile))
	m.Handle("POST /api/files/delete", s.owner(s.deleteFiles))
	m.Handle("POST /api/files/exec", s.owner(s.execFile))
	m.Handle("PUT /api/files/upload", s.owner(s.upload))
	m.Handle("GET /api/files/text", s.owner(s.getText))
	m.Handle("POST /api/files/copy", s.owner(s.copyFile))
	m.Handle("GET /api/files/search", s.owner(s.searchFiles))
	m.Handle("GET /api/files/get", s.owner(s.download))

	m.Handle("GET /api/programs", s.owner(s.listPrograms))
	m.Handle("POST /api/programs", s.owner(s.saveProgram))
	m.Handle("DELETE /api/programs/{id}", s.owner(s.deleteProgram))
	m.Handle("POST /api/programs/{id}/{do}", s.owner(s.runProgram))
	m.Handle("GET /api/programs/{id}/log", s.owner(s.programLog))

	m.Handle("GET /api/pins", s.owner(s.getPins))
	m.Handle("POST /api/pins/{bcm}", s.owner(s.setPin))

	m.Handle("GET /api/terminal", s.owner(s.terminal))
	m.Handle("GET /api/terminals", s.owner(s.listTerminals))
	m.Handle("DELETE /api/terminals/{id}", s.owner(s.closeTerminal))
	m.Handle("GET /api/history", s.owner(s.getHistory))

	m.Handle("GET /api/ssh", s.owner(s.getSSH))
	m.Handle("POST /api/ssh", s.owner(s.setSSH))
	m.Handle("POST /api/ssh/add", s.owner(s.addKey))
	m.Handle("POST /api/ssh/remove", s.owner(s.dropKey))
	m.Handle("GET /api/network/blocking", s.owner(s.getBlocking))
	m.Handle("POST /api/network/blocking", s.owner(s.setBlocking))
	m.Handle("GET /api/tailnet", s.owner(s.getTailnet))
	m.Handle("POST /api/tailnet", s.owner(s.setTailnet))
	m.Handle("POST /api/tailnet/leave", s.owner(s.leaveTailnet))

	m.Handle("GET /api/sensors", s.owner(s.getSensors))
	m.Handle("GET /api/sensors/day", s.owner(s.sensorsDay))
	m.Handle("POST /api/sensors", s.owner(s.setSensors))
	m.Handle("POST /api/sensors/look", s.owner(s.lookForSensors))
	m.Handle("POST /api/sensors/mqtt", s.owner(s.setMQTT))
	m.Handle("POST /api/readings/{id}", s.owner(s.changeReading))
	m.Handle("DELETE /api/readings/{id}", s.owner(s.forgetReading))
	m.Handle("GET /api/readings/{id}", s.owner(s.readingHistory))
	m.Handle("GET /api/readings/{id}/file", s.owner(s.readingFile))

	m.Handle("GET /api/usb", s.owner(s.getUSB))
	m.Handle("GET /api/notify", s.owner(s.getNotify))
	m.Handle("POST /api/notify", s.owner(s.setNotify))
	m.Handle("POST /api/notify/test", s.owner(s.testNotify))
	m.Handle("GET /api/machines", s.owner(s.getMachines))
	m.Handle("POST /api/machines", s.owner(s.addMachine))
	m.Handle("POST /api/machines/wake", s.owner(s.wakeMachine))
	m.Handle("POST /api/machines/remove", s.owner(s.dropMachine))
	m.Handle("POST /api/devices", s.owner(s.nameDevice))
	m.Handle("POST /api/usb", s.owner(s.setUSB))
	m.Handle("POST /api/usb/type", s.owner(s.typeUSB))
	m.Handle("POST /api/usb/drive", s.owner(s.makeDrive))
	m.Handle("DELETE /api/usb/drive", s.owner(s.deleteDrive))

	m.Handle("GET /api/apps", s.owner(s.getApps))
	m.Handle("POST /api/apps/{id}", s.owner(s.setApp))
	m.Handle("GET /api/apps/{id}/log", s.owner(s.appLog))
	m.Handle("DELETE /api/apps/{id}", s.owner(s.wipeApp))

	m.Handle("POST /api/system/name", s.owner(s.rename))
	m.Handle("POST /api/system/password", s.owner(s.changePassword))
	m.Handle("POST /api/system/light", s.owner(s.light))
	m.Handle("POST /api/system/zone", s.owner(s.setZone))
	m.Handle("GET /api/system/backup", s.owner(s.backup))
	m.Handle("POST /api/system/restore", s.owner(s.restore))
	m.Handle("POST /api/system/restart", s.owner(s.restart))
	m.Handle("POST /api/system/off", s.owner(s.off))
	m.Handle("POST /api/system/erase", s.owner(s.erase))
	m.Handle("GET /api/system/log", s.owner(s.getLog))
	m.Handle("GET /api/system/report", s.owner(s.getReport))
	m.Handle("PUT /api/system/update", s.owner(s.putUpdate))
	m.Handle("POST /api/system/update/start", s.owner(s.startUpdate))
	m.Handle("POST /api/system/update/seen", s.owner(s.updateSeen))

	m.HandleFunc("GET /", s.asset)

	return s.door(http.NewCrossOriginProtection().Handler(m))
}

// door runs first on every request: it checks where the visitor is coming
// from, and catches lookups of other sites that were redirected here.
func (s *Server) door(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; media-src 'self' blob:; "+
			"connect-src 'self' ws:; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")

		var to netip.AddrPort
		if a, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok {
			to, _ = netip.ParseAddrPort(a.String())
		}
		from, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil || !s.Net.Allowed(from.Addr(), to.Addr()) {
			http.Error(w, "This Keyhole only answers on its own network.", http.StatusForbidden)
			return
		}
		if !s.ourName(r.Host) {
			// A phone checking for internet, or a browser sent here by our DNS.
			h.Set("Cache-Control", "no-store")
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				http.Error(w, "unknown host", http.StatusMisdirectedRequest)
				return
			}
			here := "10.55.0.1"
			if to.IsValid() {
				here = to.Addr().Unmap().String()
			}
			http.Redirect(w, r, "http://"+here+"/", http.StatusFound)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// ourName accepts plain addresses and this device's names. Refusing any other
// name stops a hostile site from pointing its own domain at us.
func (s *Server) ourName(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if _, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		return true
	}
	c := s.Store.Get()
	n := c.Hostname()
	if t := s.Tailnet.Host(); t != "" {
		short, _, _ := strings.Cut(t, ".") // the tailnet may have had to pick another name
		if host == t || host == short {
			return true
		}
	}
	return host == n || host == n+".local" || host == "keyhole" || host == "keyhole.local" || host == "localhost"
}

type handler func(w http.ResponseWriter, r *http.Request) (any, error)

// problem is an error with a specific HTTP status.
type problem struct {
	code int
	msg  string
	kind string
}

func (p problem) Error() string { return p.msg }

// handled is returned by handlers that wrote their own response.
var handled = errors.New("handled")

func (s *Server) open(f handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		v, err := f(w, r)
		var bad config.ErrInvalid
		var p problem
		switch {
		case err == nil:
			if v == nil {
				v = struct{}{}
			}
			reply(w, http.StatusOK, v)
		case errors.Is(err, handled):
		case errors.As(err, &p):
			reply(w, p.code, map[string]string{"error": p.msg, "kind": p.kind})
		case errors.As(err, &bad):
			reply(w, http.StatusBadRequest, map[string]string{"error": bad.Error()})
		default:
			log.Printf("web: %s %s: %v", r.Method, r.URL.Path, err)
			reply(w, http.StatusInternalServerError, map[string]string{"error": "Something went wrong inside Keyhole. The log under System has the details."})
		}
	})
}

func (s *Server) signedIn(r *http.Request) bool {
	c, err := r.Cookie(cookieName)
	return err == nil && s.sessions.Valid(c.Value)
}

func (s *Server) owner(f handler) http.Handler {
	return s.open(func(w http.ResponseWriter, r *http.Request) (any, error) {
		c := s.Store.Get()
		if !c.Claimed() || !s.signedIn(r) {
			return nil, problem{http.StatusUnauthorized, "Sign in first.", "signin"}
		}
		return f(w, r)
	})
}

func reply(w http.ResponseWriter, code int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		log.Printf("web: %v", err)
		code, b = http.StatusInternalServerError, []byte(`{"error":"internal error"}`)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	w.Write(b)
}

// body reads a JSON request.
func body(w http.ResponseWriter, r *http.Request, v any) error { return bigBody(w, r, v, 64<<10) }

func bigBody(w http.ResponseWriter, r *http.Request, v any, limit int64) error {
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(20 * time.Second))
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	if err := d.Decode(v); err != nil {
		return problem{http.StatusBadRequest, "That request didn't make sense.", ""}
	}
	return nil
}

const cookieName = "keyhole"

func (s *Server) startSession(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: s.sessions.New(), Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, MaxAge: 30 * 24 * 3600})
}

func kindOf(name string) string {
	switch path.Ext(name) { // this system has no MIME database
	case ".js":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".html":
		return "text/html; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".ttf":
		return "font/ttf"
	}
	return "text/plain; charset=utf-8"
}

// asset sends one of the page's files, straight from where it lies in the
// program. The build also puts them under /v/<a fingerprint of them all>/,
// which is where index.html points. A browser never has to ask about those
// again, so opening the page a second time takes a single request.
func (s *Server) asset(w http.ResponseWriter, r *http.Request) {
	name, keep := strings.TrimPrefix(path.Clean(r.URL.Path), "/"), "no-cache"
	edition, _ := fs.ReadFile(s.Assets, "edition") // none in development
	if rest, ok := strings.CutPrefix(name, "v/"); ok {
		var of string
		of, name, _ = strings.Cut(rest, "/")
		if of == string(edition) {
			keep = "max-age=31536000, immutable"
		}
	}
	if name == "" || name == "." {
		name = "index.html"
	}
	f, err := s.Assets.Open(name + ".gz")
	packed := err == nil
	if !packed && len(edition) == 0 {
		f, err = s.Assets.Open(name)
	}
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", kindOf(name))
	h.Set("Cache-Control", keep)
	h.Set("Vary", "Accept-Encoding")
	if len(edition) > 0 {
		tag := `"` + string(edition) + `"`
		h.Set("ETag", tag)
		if r.Header.Get("If-None-Match") == tag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	var from io.Reader = f
	switch {
	case packed && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip"):
		h.Set("Content-Encoding", "gzip")
		h.Set("Content-Length", strconv.FormatInt(st.Size(), 10))
	case packed:
		g, err := gzip.NewReader(f)
		if err != nil {
			http.Error(w, "damaged asset", http.StatusInternalServerError)
			return
		}
		from = g
	}
	io.Copy(w, from)
}

// sameOrigin guards WebSockets, which the cross-origin check doesn't cover
// because they start as a GET.
func sameOrigin(r *http.Request) bool {
	u, err := url.Parse(r.Header.Get("Origin"))
	return err == nil && u.Host != "" && u.Host == r.Host
}
