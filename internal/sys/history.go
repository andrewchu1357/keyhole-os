package sys

import (
	"math"
	"sync"
	"time"
)

const historySize = 24 * 60 // a day of minutes

// History remembers how the board has been doing over the last day. It lives
// in memory, about 8 KB, so it starts again after a restart.
type History struct {
	Meter *Meter // its own, so CPU use is averaged over each whole minute

	mu     sync.Mutex
	points [historySize]Point
	n      int // points ever added
}

// Point is one minute.
type Point struct {
	Temp int8  // Celsius; 0 if unknown
	CPU  uint8 // percent
	Mem  uint8 // percent
}

// Add measures the last minute.
func (h *History) Add() {
	q := h.Meter.Read()
	p := Point{Temp: int8(min(math.Round(q.Temp), 127)), CPU: uint8(min(q.CPU, 100))}
	if q.MemTotal > 0 {
		p.Mem = uint8(q.MemUsed * 100 / q.MemTotal)
	}
	h.mu.Lock()
	h.points[h.n%historySize] = p
	h.n++
	h.mu.Unlock()
}

// Run adds a point every minute, forever.
func (h *History) Run() {
	h.Meter.Read()
	time.Sleep(10 * time.Second) // so there is something to show soon after starting
	for {
		h.Add()
		time.Sleep(time.Minute)
	}
}

// Points returns what is known, oldest first.
func (h *History) Points() []Point {
	h.mu.Lock()
	defer h.mu.Unlock()
	k := min(h.n, historySize)
	out := make([]Point, 0, k)
	for i := h.n - k; i < h.n; i++ {
		out = append(out, h.points[i%historySize])
	}
	return out
}
