package fakeazure

import (
	"testing"
	"time"
	_ "time/tzdata" // the zone below is known on every machine that way
)

// Azure counts the months of a certificate in UTC. Where the clocks change in
// between, the same months counted in the zone of the machine end an hour off.
func TestACertificateLastsWholeMonthsInUTC(t *testing.T) {
	zone, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Fatal(err)
	}
	// Three months after this the clocks in Los Angeles have gone forward.
	from, to := lasts(time.Date(2026, 12, 22, 13, 5, 32, 500, zone), 3)
	if want := time.Date(2026, 12, 22, 21, 5, 32, 0, time.UTC); !from.Equal(want) {
		t.Errorf("valid from %v, want %v", from.UTC(), want)
	}
	if want := time.Date(2027, 3, 22, 21, 5, 32, 0, time.UTC); !to.Equal(want) {
		t.Errorf("valid to %v, want %v", to.UTC(), want)
	}
}
