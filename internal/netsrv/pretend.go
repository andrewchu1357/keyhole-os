//go:build dev

package netsrv

import (
	"math/rand/v2"
	"slices"
	"time"
)

// Pretend fills in a list and some blocked names, for development.
func (b *Blocker) Pretend() {
	list := make([]uint64, 128_412)
	for i := range list {
		list[i] = rand.Uint64()
	}
	slices.Sort(list)
	if err := save(b.Path, list, time.Now().Add(-40*time.Hour)); err != nil {
		panic(err)
	}
	b.next = time.Now().Add(time.Hour)
	b.asked, b.stopped = 4183, 611
	for i, n := range []string{"ads.example.com", "telemetry.example.net", "pixel.shop.example", "metrics.phone.example"} {
		b.seen = append(b.seen, Seen{Name: n, Count: 40 - i*9, At: time.Now().Add(-time.Duration(i*7+1) * time.Minute).Unix()})
	}
}
