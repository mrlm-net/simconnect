package world

import (
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// TestGameEmergencySchedule (VECTOR.PRO #125): the game's emergencies
// are timed as the 2D Vector timed them (emergency.ts dueEmergency): the
// first after 3 traffic minutes plus up to the mean, each next 0.5 to 1.5
// means after; and only an arrival on its way in not squawking 7700 is
// eligible (declareEmergency's rule).
func TestGameEmergencySchedule(t *testing.T) {
	start := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		r          float64
		first, nxt time.Duration
	}{
		{0, 3 * time.Minute, 4 * time.Minute},
		{0.5, 7 * time.Minute, 8 * time.Minute},
	} {
		if got := firstEmergency(start, 8, c.r).Sub(start); got != c.first {
			t.Errorf("first, mean 8, roll %v: %v after the start, want %v", c.r, got, c.first)
		}
		if got := nextEmergency(start, 8, c.r).Sub(start); got != c.nxt {
			t.Errorf("next, mean 8, roll %v: %v after, want %v", c.r, got, c.nxt)
		}
	}
	// The bounds: the 2D's rare rate (25 min) never before 12.5 min nor
	// after 37.5 min.
	if lo, hi := nextEmergency(start, 25, 0).Sub(start), nextEmergency(start, 25, 1).Sub(start); lo != 750*time.Second || hi != 2250*time.Second {
		t.Errorf("mean 25: %v to %v, want 12m30s to 37m30s", lo, hi)
	}
	app := traffic.ArrivalApproaching.String()
	for _, c := range []struct {
		v    ControlView
		want bool
	}{
		{ControlView{Kind: "arrival", State: app}, true},
		{ControlView{Kind: "arrival", State: app, Squawk: traffic.EmergencySquawk}, false},
		{ControlView{Kind: "arrival", State: app, Done: true}, false},
		{ControlView{Kind: "arrival", State: traffic.ArrivalRollout.String()}, false},
		{ControlView{Kind: "departure", State: traffic.TaxiTaxiing.String()}, false},
	} {
		if got := emergencyEligible(c.v); got != c.want {
			t.Errorf("%s %s squawk %q done %v: eligible %v, want %v", c.v.Kind, c.v.State, c.v.Squawk, c.v.Done, got, c.want)
		}
	}
}
