package main

import (
	"slices"
	"testing"

	"keyhole/internal/config"
	"keyhole/internal/sensors"
)

func TestSilence(t *testing.T) {
	c := config.Sensors{I2C: true, Probes: []config.Probe{{Pin: 17, Kind: "dht22"}}}
	air := sensors.Device{Name: "BME280", Where: "I2C, address 0x76"}
	dht := sensors.Device{Name: "DHT22", Where: "GPIO 17"}
	warm := []sensors.Device{{Name: "DS18B20", Where: "1-Wire, 28-01"}, {Name: "DS18B20", Where: "1-Wire, 28-02"}}
	bad := dht
	bad.Error = "It isn't answering. Check its wires."
	never := sensors.Device{Name: "DHT11", Where: "GPIO 22", Error: "It isn't answering. Check its wires."}

	var s silence
	look := func(l ...sensors.Device) []string { return s.look(l, c, 3) }
	for range 5 {
		if g := look(air, dht, never); g != nil {
			t.Fatal("complained about sensors that work, or never did:", g)
		}
	}
	look(air, bad)
	look(air, bad)
	if g := look(air, bad); !slices.Equal(g, []string{"DHT22 (GPIO 17)"}) {
		t.Error("one that only gives errors:", g)
	}
	if g := look(air, bad); g != nil {
		t.Error("said twice:", g)
	}
	look(dht)
	look(dht)
	if g := look(dht); !slices.Equal(g, []string{"BME280 (I2C, address 0x76)"}) {
		t.Error("one that was taken off the list:", g)
	}
	look(air, dht)
	look()
	c.I2C = false // turned off by the owner, who knows
	look()
	if g := look(); !slices.Equal(g, []string{"DHT22 (GPIO 17)"}) {
		t.Error("after turning I2C off:", g)
	}

	c.OneWire = true
	look(warm...)
	look()
	look()
	if g := look(); len(g) != 2 || g[0] == g[1] {
		t.Error("two with the same name have to be told apart:", g)
	}
}
