// Package programs keeps the owner's own commands running.
package programs

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"keyhole/internal/config"
)

const (
	pidDir  = "/run/keyhole/programs"
	logSize = 64 << 10
)

// UID and GID of the unprivileged account programs normally run as.
const (
	UID = 1000
	GID = 1000
)

// Groups give that account access to the pins and buses.
var Groups = []uint32{GID, 20 /* dialout */, 986 /* gpio */, 987 /* i2c */, 988 /* spi */}

// State is a program plus how it is doing.
type State struct {
	config.Program
	Running  bool   `json:"running"`
	Stopping bool   `json:"stopping"` // asked to stop, still finishing up
	Retrying bool   `json:"retrying"`
	Failed   bool   `json:"failed"` // the last run ended with an error
	Since    int64  `json:"since"`  // seconds in the current state
	Note     string `json:"note"`
	Starts   int    `json:"starts"`
	Next     int64  `json:"next"`    // seconds until the next timed run; -1 if none
	Problem  string `json:"problem"` // why it can't be triggered
	Tail     string `json:"tail"`    // last line it printed
}

type runner struct {
	prog   config.Program
	want   bool
	cmd    *exec.Cmd
	at     time.Time
	note   string
	starts int
	fails  int
	log    ring
	timer  *time.Timer
	failed bool
	ending chan struct{} // the previous run is still finishing up

	base  time.Time // when the current interval began
	fired string    // the minute a time of day last matched
	level int       // pin: 0 unknown, 1 low, 2 high
	maybe int       // pin: a new level that hasn't lasted long enough yet
	since time.Time // pin: when that began
	blind bool      // pin or reading: it can't be read
	back  time.Time // reading: since when it has been on the other side
	value string    // reading: what set it off
}

// Set manages all programs.
type Set struct {
	Dir  string // working directory
	Name func() string
	// Privileged is false in development, where we can't switch accounts.
	Privileged bool
	// Zone is where the owner is: its clock, and its rule for programs' TZ.
	Zone func() (*time.Location, string)
	// Pin reads a header pin. ok is false when it isn't in use.
	Pin func(n int) (high, ok bool)
	// Pins says which pins programs wait for. Look has to be called when one
	// of them changes.
	Pins func(list []int)
	// Reading is the latest value of a sensor. ok is false when it is old.
	Reading func(id string) (v float64, ok bool)
	// Failed, if set, hears about programs that end with an error.
	Failed func(name, how string)

	mu     sync.Mutex
	m      map[string]*runner
	closed bool
	nudge  chan struct{}
}

// NewID makes an identifier for a new program.
func NewID() string {
	b := make([]byte, 6)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// GoodID reports whether id looks like one NewID made.
func GoodID(id string) bool {
	b, err := hex.DecodeString(id)
	return err == nil && len(b) > 0 && len(b) <= 16
}

// Check validates what the owner typed.
func Check(p *config.Program) error {
	p.Name, p.Command = strings.TrimSpace(p.Name), strings.TrimSpace(p.Command)
	switch {
	case p.Name == "":
		return config.ErrInvalid("Give the program a name.")
	case len(p.Name) > 60:
		return config.ErrInvalid("That name is too long.")
	case p.Command == "":
		return config.ErrInvalid("Type the command to run.")
	case len(p.Command) > 2000 || strings.ContainsRune(p.Command, 0):
		return config.ErrInvalid("That command is too long. Put it in a script file and run the file instead.")
	}
	p.Settle()
	every, at, days, pin, edge, reading, limit := p.Every, p.At, p.Days, p.Pin, p.Edge, p.Reading, p.Limit
	p.Every, p.At, p.Days, p.Pin, p.Edge, p.Reading, p.Limit = 0, "", nil, 0, "", "", 0
	switch p.When {
	case "always", "manual":
	case "times":
		if at == "" {
			if every < 1 || every > 7*24*60 {
				return config.ErrInvalid("Pick how often to run it, from every minute to once a week.")
			}
			p.Every = every
			break
		}
		if _, err := time.Parse("15:04", at); err != nil || len(at) != 5 {
			return config.ErrInvalid("Pick a time of day to run it.")
		}
		p.At = at
		for d := 0; d < 7; d++ {
			if slices.Contains(days, d) {
				p.Days = append(p.Days, d)
			}
		}
		if len(p.Days) == 7 {
			p.Days = nil
		}
	case "pin":
		if pin < 2 || pin > 27 {
			return config.ErrInvalid("Pick which GPIO pin to watch.")
		}
		if edge != "high" && edge != "low" {
			return config.ErrInvalid("Pick whether to run it when the pin goes high or low.")
		}
		p.Pin, p.Edge = pin, edge
	case "reading":
		if reading == "" || len(reading) > 100 {
			return config.ErrInvalid("Pick which reading to watch.")
		}
		if edge != "above" && edge != "below" {
			return config.ErrInvalid("Pick whether to run it when the reading goes above or below.")
		}
		if math.IsNaN(limit) || math.IsInf(limit, 0) {
			return config.ErrInvalid("Type the value to watch for.")
		}
		p.Reading, p.Edge, p.Limit = reading, edge, limit
	default:
		return config.ErrInvalid("Pick when to run it.")
	}
	return nil
}

// Load brings the set in line with the saved list, starting what should start.
func (s *Set) Load(list []config.Program, boot bool) {
	defer s.Look() // there may be something new to wait for
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string]*runner{}
	}
	if boot && s.Privileged {
		cleanup()
	}
	keep := map[string]bool{}
	for _, p := range list {
		keep[p.ID] = true
		r := s.m[p.ID]
		if r == nil {
			r = &runner{at: time.Now(), base: time.Now()}
			s.m[p.ID] = r
		}
		p.Settle()
		changed := r.prog.Command != p.Command || r.prog.Admin != p.Admin
		if r.prog.When != p.When || r.prog.Every != p.Every || r.prog.At != p.At {
			r.base, r.fired = time.Now(), ""
		}
		if r.prog.Pin != p.Pin || r.prog.Edge != p.Edge || r.prog.Reading != p.Reading || r.prog.Limit != p.Limit || r.prog.When != p.When {
			r.level, r.maybe, r.blind = 0, 0, false
		}
		if r.timer != nil && p.When != "always" { // it no longer comes back by itself
			r.timer.Stop()
			r.timer, r.want, r.note = nil, false, ""
		}
		r.prog = p
		if boot && p.When == "always" {
			s.start(r)
		} else if changed && r.want {
			s.halt(r)
			s.start(r)
		}
	}
	for id, r := range s.m {
		if !keep[id] {
			s.halt(r)
			delete(s.m, id)
		}
	}
}

// cleanup ends programs left over from a daemon that died.
func cleanup() {
	files, _ := filepath.Glob(pidDir + "/*")
	for _, f := range files {
		b, _ := os.ReadFile(f)
		if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && pid > 1 {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		}
		os.Remove(f)
	}
	os.MkdirAll(pidDir, 0o755)
}

// Start runs a program now.
func (s *Set) Start(id string) error {
	return s.with(id, func(r *runner) { r.fails = 0; s.start(r) })
}

// Stop ends a program and leaves it stopped.
func (s *Set) Stop(id string) error {
	return s.with(id, func(r *runner) { s.halt(r); r.note, r.failed = "", false })
}

func (s *Set) with(id string, f func(*runner)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.m[id]
	if r == nil {
		return config.ErrInvalid("That program doesn't exist any more.")
	}
	f(r)
	return nil
}

func (s *Set) start(r *runner) {
	r.want = true
	if r.cmd != nil || r.ending != nil || s.closed { // one that is ending starts again by itself
		return
	}
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
	// Under memory pressure the kernel should pick these before Keyhole.
	script := "echo 500 >/proc/self/oom_score_adj 2>/dev/null\n" + r.prog.Command
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Dir = s.Dir
	cmd.Env = []string{
		"PATH=/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin",
		"HOME=" + s.Dir, "LANG=C.UTF-8", "TERM=dumb",
		"KEYHOLE_NAME=" + s.Name(),
	}
	if _, rule := s.zone(); rule != "" {
		cmd.Env = append(cmd.Env, "TZ="+rule)
	}
	if r.prog.When == "reading" && r.value != "" {
		cmd.Env = append(cmd.Env, "KEYHOLE_READING="+r.value)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if s.Privileged && !r.prog.Admin {
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: UID, Gid: GID, Groups: Groups}
	}
	cmd.Stdout, cmd.Stderr = &r.log, &r.log
	cmd.WaitDelay = 2 * time.Second
	r.at = time.Now()
	if err := cmd.Start(); err != nil {
		r.note, r.failed = "Couldn't start: "+err.Error(), true
		r.log.note(r.note)
		r.fails++
		s.again(r)
		return
	}
	pid := cmd.Process.Pid
	if s.Privileged {
		_ = syscall.Setpriority(syscall.PRIO_PGRP, pid, 5) // Keyhole itself goes first
		_ = os.WriteFile(filepath.Join(pidDir, r.prog.ID), []byte(strconv.Itoa(pid)), 0o644)
	}
	r.cmd, r.note, r.failed = cmd, "", false
	r.starts++
	log.Printf("programs: started %q", r.prog.Name)
	go func() {
		err := cmd.Wait()
		s.mu.Lock()
		defer s.mu.Unlock()
		if r.cmd != cmd { // being stopped; halt sees it out
			return
		}
		_ = syscall.Kill(-pid, syscall.SIGKILL) // anything it left behind
		r.cmd = nil
		ran := time.Since(r.at)
		r.at = time.Now()
		if s.Privileged {
			os.Remove(filepath.Join(pidDir, r.prog.ID))
		}
		if !r.want {
			return
		}
		how := "Finished."
		if err != nil {
			how = "Stopped with an error (" + err.Error() + ")."
			r.failed = true
			if s.Failed != nil {
				go s.Failed(r.prog.Name, how)
			}
		}
		if ran > time.Minute {
			r.fails = 0
		}
		r.fails++
		r.note = how
		r.log.note(how)
		if err == nil { // it did its job
			r.want = false
			return
		}
		s.again(r)
	}()
}

// again schedules a restart, waiting longer each time it fails quickly. Only
// programs that should always be running get one.
func (s *Set) again(r *runner) {
	if r.prog.When != "always" {
		r.want = false
		return
	}
	d := time.Duration(1<<min(r.fails, 6)) * time.Second
	r.note = strings.TrimSuffix(r.note, ".") + fmt.Sprintf(". Trying again in %d s.", int(d.Seconds()))
	r.timer = time.AfterFunc(d, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		r.timer = nil
		if r.want && r.cmd == nil {
			s.start(r)
		}
	})
}

// halt stops a program, politely at first. Until it has really gone, start
// only makes a note, so two copies never run at once.
func (s *Set) halt(r *runner) {
	r.want = false
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
	if r.cmd == nil {
		return
	}
	pid := r.cmd.Process.Pid
	end := make(chan struct{})
	r.cmd, r.at, r.ending = nil, time.Now(), end
	if s.Privileged {
		os.Remove(filepath.Join(pidDir, r.prog.ID))
	}
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	go func() {
		for i := 0; i < 30 && syscall.Kill(-pid, 0) == nil; i++ {
			time.Sleep(100 * time.Millisecond)
		}
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		s.mu.Lock()
		defer s.mu.Unlock()
		close(end)
		r.ending, r.at = nil, time.Now()
		r.log.note("Stopped.")
		if r.want {
			s.start(r)
		}
	}()
}

// Close stops everything and waits briefly for it to finish.
func (s *Set) Close() {
	s.mu.Lock()
	s.closed = true
	var pids []int
	for _, r := range s.m {
		if r.cmd != nil {
			pids = append(pids, r.cmd.Process.Pid)
		}
		s.halt(r)
	}
	s.mu.Unlock()
	for i := 0; i < 35; i++ {
		alive := false
		for _, p := range pids {
			alive = alive || syscall.Kill(-p, 0) == nil
		}
		if !alive {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// List describes every program, in the order given.
func (s *Set) List(order []config.Program) []State {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]State, 0, len(order))
	for _, p := range order {
		st := State{Program: p}
		if r := s.m[p.ID]; r != nil {
			st.Running, st.Note, st.Starts = r.cmd != nil, r.note, r.starts
			st.Stopping, st.Retrying, st.Failed = r.ending != nil, r.timer != nil && r.want && r.cmd == nil, r.failed
			st.Since = int64(time.Since(r.at).Seconds())
			st.Next, st.Problem = s.next(r, time.Now())
			st.Tail = r.log.tail()
		}
		out = append(out, st)
	}
	return out
}

// Log returns a program's recent output.
func (s *Set) Log(id string) (string, error) {
	var out string
	err := s.with(id, func(r *runner) { out = r.log.String() })
	return out, err
}

// ring keeps the last logSize bytes written to it.
type ring struct {
	mu  sync.Mutex
	buf []byte
}

func (r *ring) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.buf = append(r.buf, p...)
	if len(r.buf) > logSize*3/2 {
		cut := r.buf[len(r.buf)-logSize:]
		if i := bytes.IndexByte(cut, '\n'); i >= 0 {
			cut = cut[i+1:]
		}
		r.buf = append(make([]byte, 0, logSize*2), cut...)
	}
	return len(p), nil
}

func (r *ring) note(s string) {
	r.mu.Lock()
	pre := ""
	if n := len(r.buf); n > 0 && r.buf[n-1] != '\n' {
		pre = "\n"
	}
	r.mu.Unlock()
	fmt.Fprintf(r, "%s— %s\n", pre, s)
}

var colours = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

// tail is the last line with something on it, cut to a readable length.
func (r *ring) tail() string {
	r.mu.Lock()
	b := bytes.Clone(r.buf[max(0, len(r.buf)-600):])
	r.mu.Unlock()
	lines := bytes.FieldsFunc(b, func(r rune) bool { return r == '\n' || r == '\r' })
	for _, l := range slices.Backward(lines) {
		if s := strings.TrimSpace(colours.ReplaceAllString(strings.ToValidUTF8(string(l), ""), "")); s != "" && !strings.HasPrefix(s, "— ") { // not our own notes
			r := []rune(s)
			return string(r[:min(len(r), 120)])
		}
	}
	return ""
}

func (r *ring) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.ToValidUTF8(string(r.buf), "?")
}
