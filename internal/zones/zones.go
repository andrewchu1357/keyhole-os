// Package zones knows the current clock rules of every time zone, without
// carrying their history around.
package zones

import (
	_ "embed"
	"encoding/binary"
	"strings"
	"sync"
	"time"
)

//go:embed zones.txt
var table string

var parsed = sync.OnceValue(func() map[string]string {
	m := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(table), "\n") {
		name, rule, _ := strings.Cut(l, " ")
		m[name] = rule
	}
	return m
})

// Rule returns a zone's rule in the form programs expect in TZ, such as
// "GMT0BST,M3.5.0/1,M10.5.0", or "" for an unknown zone.
func Rule(name string) string { return parsed()[name] }

// Load returns a zone, or UTC when it isn't known.
func Load(name string) *time.Location {
	rule := Rule(name)
	if rule == "" {
		return time.UTC
	}
	// The smallest time zone file that means "this rule, always".
	block := func(size int) []byte {
		b := append([]byte("TZif2"), make([]byte, 15)...)
		for _, n := range []uint32{0, 0, 0, 1, 1, 4} { // isut, isstd, leap, changes, kinds, letters
			b = binary.BigEndian.AppendUint32(b, n)
		}
		b = append(b, make([]byte, size)...)                 // one change, at 1970
		b = append(b, 0)                                     // to kind 0
		return append(b, 0, 0, 0, 0, 0, 0, 'U', 'T', 'C', 0) // kind 0 and its name
	}
	data := append(append(block(4), block(8)...), "\n"+rule+"\n"...)
	l, err := time.LoadLocationFromTZData(name, data)
	if err != nil {
		return time.UTC
	}
	return l
}
