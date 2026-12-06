package nav

import (
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
)

// TestActiveRunwaysServed: TNCM on the fair day (240°/5 kt) with
// procedures for 10 only uses 10 (a 4.7 kt tailwind, within limits), not
// 28, where every IFR departure would be refused (VECTOR.PRO #98). Out of
// 10's limits, or with nothing served, the wind decides as before.
func TestActiveRunwaysServed(t *testing.T) {
	l := &airport.Layout{ICAO: "TNCM", Runways: []airport.Runway{{
		Heading: 95, Length: 2300,
		Primary:   airport.RunwayEnd{Name: "10", Heading: 95},
		Secondary: airport.RunwayEnd{Name: "28", Heading: 275},
	}}}
	only10 := func(end string) bool { return end == "10" }
	fair := StaticWeather(240, 5, 9999, 27, 20, 1015)
	if u := ActiveRunways(l, fair, RunwayLimits{}); u.Departure.Name != "28" {
		t.Fatalf("without Served: %s, want 28 (the headwind)", u.Departure.Name)
	}
	u := ActiveRunways(l, fair, RunwayLimits{Served: only10})
	if u.Departure.Name != "10" || u.Arrival.Name != "10" || !u.WithinLimits {
		t.Errorf("served 10 only, 240°/5: %s/%s within %v, want 10/10", u.Departure.Name, u.Arrival.Name, u.WithinLimits)
	}
	// 12 kt from 275: 10 out of its tailwind limit, 28 it is.
	if u := ActiveRunways(l, StaticWeather(275, 12, 9999, 27, 20, 1015), RunwayLimits{Served: only10}); u.Departure.Name != "28" {
		t.Errorf("served 10 only, 275°/12: %s, want 28 (10 out of limits)", u.Departure.Name)
	}
	none := func(string) bool { return false }
	if u := ActiveRunways(l, fair, RunwayLimits{Served: none}); u.Departure.Name != "28" {
		t.Errorf("nothing served: %s, want 28", u.Departure.Name)
	}
	// The selector chooses with a margin (10's tailwind inside it): 10 all
	// the same, and kept.
	var s RunwaySelector
	now := time.Now()
	for i := range 40 {
		if u := s.Choose(now.Add(time.Duration(i)*time.Minute), l, fair, RunwayLimits{Served: only10}); u.Departure.Name != "10" {
			t.Fatalf("selector after %d min: %s, want 10", i, u.Departure.Name)
		}
	}
}
