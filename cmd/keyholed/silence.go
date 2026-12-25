package main

import (
	"slices"
	"strconv"
	"strings"

	"keyhole/internal/config"
	"keyhole/internal/sensors"
)

// silence notices sensors that worked and then stopped. One that stays away is
// soon taken off the list of sensors, so this remembers who was there.
type silence struct {
	names  map[string]string // by where it is
	missed map[string]int    // looks in a row
}

// look goes over the sensors and returns the ones that have now been quiet for
// a number of looks, with where they are, because several can have one name.
// Each is only named once.
func (s *silence) look(list []sensors.Device, c config.Sensors, looks int) (gone []string) {
	if s.names == nil {
		s.names, s.missed = map[string]string{}, map[string]int{}
	}
	for _, d := range list {
		if d.Error == "" {
			s.names[d.Where] = d.Name
			s.missed[d.Where] = -1 // about to be counted
		}
	}
	for where, name := range s.names {
		if !wanted(where, c) {
			delete(s.names, where)
			delete(s.missed, where)
			continue
		}
		if s.missed[where]++; s.missed[where] == looks {
			gone = append(gone, name+" ("+where+")")
		}
	}
	slices.Sort(gone)
	return gone
}

// wanted reports whether the owner still has that kind of sensor turned on.
func wanted(where string, c config.Sensors) bool {
	switch {
	case strings.HasPrefix(where, "I2C"):
		return c.I2C
	case strings.HasPrefix(where, "1-Wire"):
		return c.OneWire
	}
	return slices.ContainsFunc(c.Probes, func(p config.Probe) bool { return where == "GPIO "+strconv.Itoa(p.Pin) })
}
