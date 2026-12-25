//go:build dev

package sys

import "math"

// Pretend fills the history with a plausible day, for working on the page.
func (h *History) Pretend() {
	for i := range 1300 {
		x := float64(i)
		busy := 7 + 4*math.Sin(x/37) + 3*math.Sin(x/11)
		if i%240 > 200 {
			busy += 45 + 15*math.Sin(x/5)
		}
		temp := 41 + 5*math.Sin(x/230) + busy/5
		h.points[h.n] = Point{int8(temp), uint8(max(busy, 0)), uint8(22 + 5*math.Sin(x/160) + busy/10)}
		h.n++
	}
}
