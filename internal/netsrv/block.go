package netsrv

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"hash/fnv"
	"io"
	"log"
	"math/bits"
	"net/http"
	"os"
	"runtime/debug"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"keyhole/internal/config"
)

// BlockList is a well-kept list of ad and tracking servers, under the MIT
// licence: https://github.com/StevenBlack/hosts
const BlockList = "https://raw.githubusercontent.com/StevenBlack/hosts/master/hosts"

const (
	listMagic = "KHBLOCK1"
	listAge   = 7 * 24 * time.Hour // when to fetch a newer one
	maxNames  = 400_000            // 3 MB on the card
	keepSeen  = 60
	listStart = 16 // where the fingerprints begin in the file
)

// Blocker answers whether a name belongs to an advertiser. The list is a file
// with an 8-byte fingerprint of each name, in order. It stays on the card:
// where a fingerprint would be is easy to guess, so finding out whether it is
// there takes reading a few kilobytes, which the kernel keeps at hand for as
// long as nothing else needs the memory.
type Blocker struct {
	Path string // where the list is kept
	URL  string

	mu      sync.Mutex
	on      bool
	allow   map[string]bool
	block   map[string]bool
	list    *os.File
	names   int
	fetched time.Time
	trouble string
	busy    bool
	asked   int
	stopped int
	seen    []Seen
	next    time.Time
	fails   int
	buf     [4096]byte
}

// Seen is a name that was blocked lately.
type Seen struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
	At    int64  `json:"at"` // seconds since 1970
}

// BlockStatus is for the page.
type BlockStatus struct {
	On      bool   `json:"on"`
	Names   int    `json:"names"`
	Fetched int64  `json:"fetched"` // seconds since 1970; 0 if never
	Busy    bool   `json:"busy"`
	Trouble string `json:"trouble"`
	Asked   int    `json:"asked"`
	Blocked int    `json:"blocked"`
}

func hash(name string) uint64 {
	h := fnv.New64a()
	io.WriteString(h, name)
	return h.Sum64()
}

// Set changes what it does.
func (b *Blocker) Set(on bool, allow, block []string) {
	set := func(l []string) map[string]bool {
		m := make(map[string]bool, len(l))
		for _, n := range l {
			m[n] = true
		}
		return m
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.allow, b.block = set(allow), set(block)
	if on && !b.on {
		if b.list == nil {
			if err := b.load(); err != nil && !errors.Is(err, os.ErrNotExist) {
				log.Printf("ad blocking: %v", err)
			}
		}
		b.next, b.fails = time.Time{}, 0
	}
	if !on && b.on { // give the memory back
		b.shut()
		b.seen, b.asked, b.stopped, b.trouble = nil, 0, 0, ""
	}
	b.on = on
}

// On reports whether it is switched on.
func (b *Blocker) On() bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.on
}

// Blocked reports whether to refuse a name. name is lower case without the
// final dot.
func (b *Blocker) Blocked(name string) bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.on {
		return false
	}
	b.asked++
	hit := false
	// The most exact match decides: allowing good.example.com works even when
	// example.com is blocked, and the other way around.
	for n, i := name, 0; n != "" && i < 12; i++ {
		if b.allow[n] {
			return false
		}
		if b.block[n] {
			hit = true
			break
		}
		if !hit && strings.Contains(n, ".") {
			hit = b.listed(hash(n)) // unless a shorter name is allowed
		}
		_, n, _ = strings.Cut(n, ".")
	}
	if !hit {
		return false
	}
	b.stopped++
	now := time.Now().Unix()
	for i := range b.seen {
		if b.seen[i].Name == name {
			s := b.seen[i]
			s.Count++
			s.At = now
			copy(b.seen[1:i+1], b.seen[:i])
			b.seen[0] = s
			return true
		}
	}
	b.seen = slices.Insert(b.seen, 0, Seen{name, 1, now})
	b.seen = b.seen[:min(len(b.seen), keepSeen)]
	return true
}

// Status describes it.
func (b *Blocker) Status() BlockStatus {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := BlockStatus{On: b.on, Names: b.names, Busy: b.busy, Trouble: b.trouble, Asked: b.asked, Blocked: b.stopped}
	if !b.fetched.IsZero() {
		s.Fetched = b.fetched.Unix()
	}
	return s
}

// Lately lists what was blocked, newest first.
func (b *Blocker) Lately() []Seen {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]Seen{}, b.seen...)
}

// Due reports whether the list is missing or old, and it is time to fetch it.
func (b *Blocker) Due() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.due()
}

func (b *Blocker) due() bool {
	return b.on && !b.busy && time.Now().After(b.next) && (b.list == nil || time.Since(b.fetched) > listAge)
}

// Refresh fetches the list if it is due. It needs internet.
func (b *Blocker) Refresh(ctx context.Context) {
	b.mu.Lock()
	due := b.due()
	if due {
		b.busy = true
	}
	b.mu.Unlock()
	if !due {
		return
	}
	list, err := b.fetch(ctx)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.busy = false
	if err != nil {
		b.fails++
		b.next = time.Now().Add(time.Duration(1<<min(b.fails, 7)) * time.Minute / 2)
		b.trouble = "The list couldn't be fetched. Keyhole tries again by itself."
		if b.fails < 4 {
			log.Printf("ad blocking: %v", err)
		}
		return
	}
	b.fails, b.trouble = 0, ""
	if !b.on {
		return
	}
	err = save(b.Path, list, time.Now())
	if err == nil {
		err = b.load()
	}
	if err != nil {
		b.next, b.trouble = time.Now().Add(time.Hour), "The list couldn't be saved. Keyhole tries again by itself."
		log.Printf("ad blocking: %v", err)
		return
	}
	log.Printf("ad blocking: got a list of %d names", b.names)
	go debug.FreeOSMemory() // making a list takes a few megabytes, once a week
}

func (b *Blocker) fetch(ctx context.Context) ([]uint64, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	url := b.URL
	if url == "" {
		url = BlockList
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	r.Header.Set("User-Agent", "Keyhole-OS")
	a, err := http.DefaultClient.Do(r)
	if err != nil {
		return nil, err
	}
	defer a.Body.Close()
	if a.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the list's server said %s", a.Status)
	}
	return readList(io.LimitReader(a.Body, 32<<20))
}

// readList understands hosts files, plain lists of names, and the simplest
// kind of ad blocker rule, ||example.com^.
func readList(r io.Reader) ([]uint64, error) {
	var out []uint64
	s := bufio.NewScanner(r)
	s.Buffer(make([]byte, 64<<10), 64<<10)
	for s.Scan() {
		line := s.Bytes()
		if i := bytes.IndexAny(line, "#!"); i >= 0 {
			line = line[:i]
		}
		f := bytes.Fields(line)
		if len(f) == 0 {
			continue
		}
		n := f[len(f)-1]
		if len(f) > 1 && string(f[0]) != "0.0.0.0" && string(f[0]) != "127.0.0.1" {
			continue
		}
		n = bytes.TrimSuffix(bytes.TrimPrefix(n, []byte("||")), []byte("^"))
		name := strings.ToLower(strings.Trim(string(n), "."))
		if !strings.Contains(name, ".") || name == "0.0.0.0" || strings.HasSuffix(name, ".localdomain") || !config.GoodHost(name) {
			continue
		}
		if out = append(out, hash(name)); len(out) > maxNames {
			return nil, errors.New("the list is too long")
		}
	}
	if err := s.Err(); err != nil {
		return nil, err
	}
	if len(out) < 100 { // a sign-in page, say
		return nil, errors.New("that wasn't a list of names")
	}
	slices.Sort(out)
	return slices.Clip(slices.Compact(out)), nil
}

// The file: a mark, when it was fetched, the fingerprints, and a checksum.
func save(path string, list []uint64, fetched time.Time) error {
	out := make([]byte, 0, len(list)*8+20)
	out = append(out, listMagic...)
	out = binary.LittleEndian.AppendUint64(out, uint64(fetched.Unix()))
	for _, h := range list {
		out = binary.LittleEndian.AppendUint64(out, h)
	}
	out = binary.LittleEndian.AppendUint32(out, crc32.ChecksumIEEE(out))
	return config.WriteFile(path, out, 0o600)
}

func (b *Blocker) shut() {
	if b.list != nil {
		b.list.Close()
	}
	b.list, b.names, b.fetched = nil, 0, time.Time{}
}

// load opens the file, after checking that all of it is as it was written.
func (b *Blocker) load() error {
	b.shut()
	f, err := os.Open(b.Path)
	if err != nil {
		return err
	}
	good := false
	defer func() {
		if !good {
			f.Close()
		}
	}()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	sum := crc32.NewIEEE()
	head, tail := make([]byte, listStart), make([]byte, 4)
	size := st.Size() - listStart - 4
	if size >= 0 && size%8 == 0 && size <= maxNames*8 {
		_, err = io.ReadFull(io.TeeReader(f, sum), head)
		if err == nil {
			_, err = io.CopyN(sum, f, size)
		}
		if err == nil {
			_, err = io.ReadFull(f, tail)
		}
		if err != nil {
			return err
		}
		good = string(head[:8]) == listMagic && sum.Sum32() == binary.LittleEndian.Uint32(tail)
	}
	if !good {
		os.Remove(b.Path)
		return errors.New("the saved list was damaged; it will be fetched again")
	}
	b.list, b.names, b.fetched = f, int(size/8), time.Unix(int64(binary.LittleEndian.Uint64(head[8:])), 0)
	return nil
}

// listed looks a fingerprint up. They are spread evenly, so one that is a
// third of the way to the largest number is about a third into the file.
func (b *Blocker) listed(h uint64) bool {
	const window = 512 // in fingerprints; the guess is rarely off by more than half
	buf := b.buf[:]
	lo, hi := 0, b.names // it is in there, if anywhere
	guess, _ := bits.Mul64(h, uint64(b.names))
	at := int(guess) - window/2
	for tries := 0; lo < hi; tries++ {
		at = max(lo, min(at, hi-window))
		n := min(window, hi-at)
		if _, err := b.list.ReadAt(buf[:n*8], listStart+int64(at)*8); err != nil {
			if b.trouble == "" {
				b.trouble = "The list couldn't be read from the SD card."
				log.Printf("ad blocking: %v", err)
			}
			return false
		}
		get := func(i int) uint64 { return binary.LittleEndian.Uint64(buf[i*8:]) }
		switch {
		case h < get(0):
			hi = at
			at = hi - window
		case h > get(n-1):
			lo = at + n
			at = lo
		default:
			i := sort.Search(n, func(i int) bool { return get(i) >= h })
			return get(i) == h
		}
		if tries > 0 { // not next door either, so halve what is left each time
			at = lo + (hi-lo)/2 - window/2
		}
	}
	return false
}
