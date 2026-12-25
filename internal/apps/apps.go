// Package apps runs add-ons: bigger programs that not everybody wants, such
// as an ad blocker with its own page or an MQTT broker. They come inside the
// signed update files, next to the system, and take no memory until they are
// switched on. Each runs under an account of its own and keeps its data in a
// folder of its own.
package apps

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/crypto/bcrypt"

	"keyhole/internal/config"
	"keyhole/internal/helper"
)

// Setting is something the owner fills in before switching an app on.
type Setting struct {
	Key     string      `json:"key"`
	Label   string      `json:"label"`
	Hint    string      `json:"hint,omitempty"`
	Kind    string      `json:"kind,omitempty"` // text, password, host or choice
	Default string      `json:"default,omitempty"`
	Needed  bool        `json:"needed,omitempty"`
	Hash    bool        `json:"hash,omitempty"` // the app gets a bcrypt hash, not the password
	Group   string      `json:"group,omitempty"`
	Options [][2]string `json:"options,omitempty"` // choice: value and words
}

// App is the description that comes with an add-on.
type App struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Version  string    `json:"version"`
	About    string    `json:"about"`
	Site     string    `json:"site,omitempty"`
	Port     int       `json:"port,omitempty"` // where it answers
	Page     bool      `json:"page,omitempty"` // it has a web page there
	UID      int       `json:"uid"`
	Memory   int       `json:"memory,omitempty"` // roughly, in MB
	Filter   string    `json:"filter,omitempty"` // it checks name lookups, at this address
	Folder   string    `json:"folder,omitempty"` // it uses this folder in Files
	Settings []Setting `json:"settings,omitempty"`
	Tips     []string  `json:"tips,omitempty"`

	Size int64 `json:"size"`
}

// State is an app and how it is doing.
type State struct {
	App
	On      bool              `json:"on"`
	Running bool              `json:"running"`
	Ready   bool              `json:"ready"` // it answers; a big one needs a while on a small board
	Since   int64             `json:"since"`
	Note    string            `json:"note,omitempty"`
	Data    int64             `json:"data"`   // bytes it has stored
	Values  map[string]string `json:"values"` // its settings, without passwords
	Set     map[string]bool   `json:"set"`    // which passwords have been set
}

// Set is all of the apps.
type Set struct {
	Dir     string // where they come from, on the boot partition
	Run     string // mounted here
	Data    string // they store things here
	Files   string // the owner's files
	Changed func()

	op   sync.Mutex // one change at a time
	list []App      // these two stay the same once Open has read them
	m    map[string]*running
}

type running struct {
	h     helper.Helper
	mu    sync.Mutex
	lines []string
	note  string
}

func (r *running) line(s string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.lines = append(r.lines, s); len(r.lines) > 300 {
		r.lines = append([]string(nil), r.lines[100:]...)
	}
}

var (
	goodID   = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}$`)
	goodPort = regexp.MustCompile(`^\d{1,5}$`)
)

// Open reads which apps this version comes with.
func (s *Set) Open() {
	s.m, s.list = map[string]*running{}, nil
	files, _ := filepath.Glob(filepath.Join(s.Dir, "*.json"))
	for _, f := range files {
		var a App
		b, err := os.ReadFile(f)
		if err == nil {
			err = json.Unmarshal(b, &a)
		}
		st, err2 := os.Stat(strings.TrimSuffix(f, ".json") + ".sqfs")
		if err != nil || err2 != nil || !goodID.MatchString(a.ID) || a.ID+".json" != filepath.Base(f) || a.UID < 3000 || a.UID > 3999 {
			log.Printf("apps: %s can't be used", filepath.Base(f))
			continue
		}
		a.Size = st.Size()
		s.list = append(s.list, a)
		s.m[a.ID] = &running{h: helper.Helper{Name: "app-" + a.ID}}
	}
	slices.SortFunc(s.list, func(a, b App) int { return strings.Compare(a.Name, b.Name) })
}

func (s *Set) find(id string) *App {
	for i := range s.list {
		if s.list[i].ID == id {
			return &s.list[i]
		}
	}
	return nil
}

// Check prepares settings somebody typed for an app. old holds the ones it
// had, for passwords that were left as they are. Checking settings again that
// have been checked before changes nothing.
func (s *Set) Check(id string, typed, old map[string]string) (map[string]string, error) {
	a := s.find(id)
	if a == nil {
		return nil, config.ErrInvalid("This version of Keyhole OS doesn't come with that app.")
	}
	out := map[string]string{}
	for _, x := range a.Settings {
		v := typed[x.Key]
		if x.Kind != "password" {
			v = strings.TrimSpace(v)
		} else if o := old[x.Key]; o != "" && (v == "" || v == o) { // left as it is, and maybe hashed already
			out[x.Key] = o
			continue
		}
		if v == "" {
			if x.Needed {
				return nil, config.ErrInvalid(x.Label + " is missing.")
			}
			continue
		}
		if len(v) > 200 || strings.ContainsFunc(v, func(r rune) bool { return r < ' ' || r == 127 }) {
			return nil, config.ErrInvalid(x.Label + " is too long, or has characters that can't be used.")
		}
		switch x.Kind {
		case "host":
			h, port, more := strings.Cut(v, ":")
			if !config.GoodHost(h) || more && !goodPort.MatchString(port) {
				return nil, config.ErrInvalid(x.Label + " has to be a name or address, such as 192.168.1.20.")
			}
		case "choice":
			if !slices.ContainsFunc(x.Options, func(o [2]string) bool { return o[0] == v }) {
				return nil, config.ErrInvalid("Pick one of the choices for " + x.Label + ".")
			}
		case "password":
			if x.Hash {
				if len([]rune(v)) < 8 || len(v) > 72 {
					return nil, config.ErrInvalid(x.Label + " needs 8 to 72 characters.")
				}
				h, err := bcrypt.GenerateFromPassword([]byte(v), 8) // the board is slow
				if err != nil {
					return nil, err
				}
				v = string(h)
			}
		}
		out[x.Key] = v
	}
	return out, nil
}

// Apply starts and stops apps to match the settings.
func (s *Set) Apply(conf map[string]config.App) {
	s.op.Lock()
	for i := range s.list {
		a := &s.list[i]
		r, c := s.m[a.ID], conf[a.ID]
		if !c.On {
			if on, _, _, _ := r.h.State(); on {
				r.h.Stop()
				log.Printf("apps: stopped %s", a.Name)
			}
			if d := filepath.Join(s.Run, a.ID); mounted(d) {
				if err := exec.Command("umount", d).Run(); err != nil {
					log.Printf("apps: %s: %v", a.Name, err)
				}
			}
			continue
		}
		cmd, err := s.prepare(a, c)
		r.mu.Lock()
		r.note = ""
		if err != nil {
			r.note = "It couldn't be opened."
			log.Printf("apps: %s: %v", a.Name, err)
		}
		r.mu.Unlock()
		if err != nil {
			continue
		}
		cmd.Line = r.line
		if on, _, _, _ := r.h.State(); !on {
			log.Printf("apps: starting %s", a.Name)
		}
		r.h.Keep(cmd)
	}
	s.op.Unlock()
	if s.Changed != nil {
		s.Changed()
	}
}

func mounted(dir string) bool {
	b, _ := os.ReadFile("/proc/mounts")
	return strings.Contains(string(b), " "+dir+" ")
}

func (s *Set) prepare(a *App, c config.App) (helper.Cmd, error) {
	var cmd helper.Cmd
	dir, data := filepath.Join(s.Run, a.ID), filepath.Join(s.Data, a.ID)
	if !mounted(dir) {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return cmd, err
		}
		if out, err := exec.Command("mount", "-t", "squashfs", "-o", "loop,ro,nosuid,nodev", filepath.Join(s.Dir, a.ID+".sqfs"), dir).CombinedOutput(); err != nil {
			return cmd, fmt.Errorf("%w: %s", err, out)
		}
	}
	if err := os.MkdirAll(data, 0o700); err != nil {
		return cmd, err
	}
	_ = os.Chmod(s.Data, 0o755)
	_ = os.Chown(data, a.UID, a.UID)
	if a.Folder != "" {
		f := filepath.Join(s.Files, a.Folder)
		if os.Mkdir(f, 0o755) == nil {
			_ = os.Chown(f, 1000, 1000)
		}
	}
	cmd = helper.Cmd{Path: "/bin/sh", Args: []string{filepath.Join(dir, "start")}, Dir: data, Score: 500,
		Cred: &syscall.Credential{Uid: uint32(a.UID), Gid: uint32(a.UID), Groups: []uint32{uint32(a.UID)}},
		Env:  []string{"HOME=" + data, "APP=" + dir, "DATA=" + data, "FILES=" + s.Files, "LD_LIBRARY_PATH=" + dir + "/lib"}}
	for _, x := range a.Settings {
		v := c.Settings[x.Key]
		if v == "" {
			v = x.Default
		}
		cmd.Env = append(cmd.Env, "SET_"+strings.ToUpper(x.Key)+"="+v)
	}
	return cmd, nil
}

// List describes every app.
func (s *Set) List(conf map[string]config.App) []State {
	out := []State{}
	for _, a := range s.list {
		c, r := conf[a.ID], s.m[a.ID]
		st := State{App: a, On: c.On, Values: map[string]string{}, Set: map[string]bool{}, Data: usage(filepath.Join(s.Data, a.ID))}
		for _, x := range a.Settings {
			if x.Kind == "password" {
				st.Set[x.Key] = c.Settings[x.Key] != ""
			} else {
				st.Values[x.Key] = c.Settings[x.Key]
			}
		}
		_, running, since, note := r.h.State()
		st.Running = running
		st.Ready = running && (a.Port == 0 || helper.Listening(a.Port))
		if !since.IsZero() {
			st.Since = int64(time.Since(since).Seconds())
		}
		r.mu.Lock()
		st.Note = r.note
		r.mu.Unlock()
		if c.On && !running && note != "" {
			st.Note = note
		}
		out = append(out, st)
	}
	return out
}

// Count says how many are switched on, and how many of those are running.
func (s *Set) Count(conf map[string]config.App) (on, up int) {
	for _, a := range s.list {
		if !conf[a.ID].On {
			continue
		}
		on++
		if _, running, _, _ := s.m[a.ID].h.State(); running {
			up++
		}
	}
	return on, up
}

func usage(dir string) (n int64) {
	_ = filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if i, err := d.Info(); err == nil && i.Mode().IsRegular() {
			n += i.Size()
		}
		return nil
	})
	return n
}

// Filter is where name lookups should be checked, or "" when no running app
// wants to.
func (s *Set) Filter() string {
	for _, a := range s.list {
		if a.Filter == "" {
			continue
		}
		if _, running, since, _ := s.m[a.ID].h.State(); running && time.Since(since) > 5*time.Second {
			return a.Filter
		}
	}
	return ""
}

// Log returns what an app has printed lately.
func (s *Set) Log(id string) (string, error) {
	r := s.m[id]
	if r == nil {
		return "", config.ErrInvalid("That app isn't here.")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.lines, "\n"), nil
}

// Wipe deletes everything an app has stored. It has to be off.
func (s *Set) Wipe(id string) error {
	s.op.Lock()
	defer s.op.Unlock()
	if !goodID.MatchString(id) || s.find(id) == nil {
		return config.ErrInvalid("That app isn't here.")
	}
	if on, _, _, _ := s.m[id].h.State(); on {
		return config.ErrInvalid("Turn the app off first.")
	}
	return os.RemoveAll(filepath.Join(s.Data, id))
}

// Close stops them all.
func (s *Set) Close() {
	s.op.Lock()
	defer s.op.Unlock()
	var wg sync.WaitGroup
	for _, r := range s.m {
		wg.Add(1)
		go func() { defer wg.Done(); r.h.Stop() }()
	}
	wg.Wait()
}
