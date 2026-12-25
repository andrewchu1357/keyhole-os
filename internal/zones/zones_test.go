package zones

import (
	"strings"
	"testing"
	"time"
)

// Places whose rules have been settled for years, all the way through one.
func TestAgainstFullDatabase(t *testing.T) {
	bad := 0
	for _, name := range strings.Fields(`Europe/London Europe/Berlin America/New_York America/Los_Angeles America/St_Johns America/Sao_Paulo
		Asia/Kolkata Asia/Tokyo Asia/Kathmandu Australia/Sydney Australia/Lord_Howe Pacific/Auckland Pacific/Chatham UTC`) {
		full, err := time.LoadLocation(name)
		if err != nil {
			continue
		}
		ours := Load(name)
		for at := time.Date(2027, 1, 1, 0, 30, 0, 0, time.UTC); at.Year() < 2028; at = at.Add(13 * time.Hour) {
			if a, b := at.In(full).Format("15:04 MST"), at.In(ours).Format("15:04 MST"); a != b {
				if bad++; bad < 10 {
					t.Errorf("%s at %s: %s, should be %s", name, at, b, a)
				}
				break
			}
		}
	}
	if len(parsed()) < 400 {
		t.Error("only", len(parsed()), "zones")
	}
	if Load("Nowhere/Land") != time.UTC {
		t.Error("unknown zones should be UTC")
	}
}
