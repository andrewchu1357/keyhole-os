// Package logbuf keeps the recent log in memory, because writing every line to
// an SD card wears it out. A copy goes to a small file in RAM so it can still
// be collected if the daemon itself dies.
package logbuf

import (
	"bytes"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxLines = 1500
	maxFile  = 256 << 10
)

// Buffer is an io.Writer for the log package.
type Buffer struct {
	mu    sync.Mutex
	lines []string
	path  string
	f     *os.File
	size  int
}

// New returns a Buffer that also mirrors to path when path is not empty.
func New(path string) *Buffer {
	b := &Buffer{path: path}
	if path != "" {
		if f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			b.f = f
			if st, err := f.Stat(); err == nil {
				b.size = int(st.Size())
			}
		}
	}
	return b
}

// Uptime is used for timestamps since a Pi has no clock of its own.
func Uptime() time.Duration {
	b, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0
	}
	f, _, _ := strings.Cut(string(b), " ")
	s, _ := strconv.ParseFloat(f, 64)
	return time.Duration(s * float64(time.Second))
}

func (b *Buffer) Write(p []byte) (int, error) {
	stamp := fmt.Sprintf("[%9.2f] ", Uptime().Seconds())
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, l := range bytes.Split(bytes.TrimRight(p, "\n"), []byte("\n")) {
		line := stamp + strings.ToValidUTF8(string(l), "?")
		b.lines = append(b.lines, line)
		if b.f != nil {
			if b.size > maxFile {
				_ = b.f.Truncate(0)
				b.size = 0
			}
			n, _ := b.f.WriteString(line + "\n")
			b.size += n
		}
	}
	if n := len(b.lines); n > maxLines+200 {
		b.lines = append([]string(nil), b.lines[n-maxLines:]...)
	}
	return len(p), nil
}

// Lines returns the most recent n lines.
func (b *Buffer) Lines(n int) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.lines[max(0, len(b.lines)-n):]...)
}
