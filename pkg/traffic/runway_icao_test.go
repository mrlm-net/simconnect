package traffic

import (
	"slices"
	"testing"
	"time"
)

// finalAt is an arrival established on the final landing in t (140 kt).
func finalAt(cs string, t time.Duration) RunwayUser {
	return RunwayUser{Callsign: cs, Arrival: true, Phase: RunwayFinal, Established: true, GroundKts: 140, FinalKts: 140,
		DistanceNM: 140 * t.Hours(), End: "24"}
}

// TestTakeoffICAORunwaySeparation (the user's decision, 2026-12-22): a
// take-off ahead of an arrival is given when the departure is forecast
// past the end of the runway in use (its call, its line-up, its own roll
// and climb-out to the end) before the arrival crosses the threshold, by
// the one rule for the tower and the player; not a second sooner. Before,
// the tower asked for a landing margin after the departure's take-off
// besides (Margin, LandingClearanceNM flown) and held the first case too.
func TestTakeoffICAORunwaySeparation(t *testing.T) {
	r := NewRunwayController(RunwayControllerOptions{})
	dep := RunwayUser{Callsign: "TVS1", Phase: RunwayHoldingShort, LineUpIn: 50 * time.Second, RollToEnd: 40 * time.Second, End: "24"}
	end := takeoffSaidIn + r.lineUpFrom(dep) + dep.RollToEnd
	for _, c := range []struct {
		name string
		at   time.Duration
		held bool
	}{
		{"the arrival 10 s after it is past the end", end + 10*time.Second, false},
		{"the arrival 10 s before it is past the end", end - 10*time.Second, true},
	} {
		arr := finalAt("CSA1", c.at)
		if who, _ := r.TakeoffArrival([]RunwayUser{dep, arr}, dep); (who != "") != c.held {
			t.Errorf("TakeoffArrival, %s: held for %q, want held %v", c.name, who, c.held)
		}
		d := r.Clone().Decide(time.Now(), []RunwayUser{dep, arr})
		if slices.Contains(d.Takeoff, "TVS1") == c.held {
			t.Errorf("the tower, %s: take-off %v, want %v (%q)", c.name, d.Takeoff, !c.held, d.Waiting["TVS1"])
		}
	}
	// Lined up behind the line-up: line up and wait counts LineUpWaitTime.
	wait := takeoffSaidIn + r.opts.LineUpWaitTime + dep.RollToEnd
	if who, _ := r.LineUpArrival([]RunwayUser{dep, finalAt("CSA1", wait+5*time.Second)}, dep); who != "" {
		t.Errorf("line up, the arrival after it is past the end: held for %s", who)
	}
	if who, _ := r.LineUpArrival([]RunwayUser{dep, finalAt("CSA1", wait-5*time.Second)}, dep); who != "CSA1" {
		t.Errorf("line up, the arrival before it is past the end: held for %q", who)
	}
}

// TestLandingClearedBehindRollingDeparture: the next arrival is cleared to
// land with only our departure on the runway, on its take-off roll and
// forecast past the runway end before the arrival crosses the threshold;
// not when it would still be short of the end. Before, it was cleared only
// once that one was airborne and came to its decision point uncleared.
func TestLandingClearedBehindRollingDeparture(t *testing.T) {
	for _, c := range []struct {
		name    string
		toEnd   time.Duration
		cleared bool
	}{
		{"past the end first", 20 * time.Second, true},
		{"still short of the end", 60 * time.Second, false},
	} {
		r := NewRunwayController(RunwayControllerOptions{})
		dep := RunwayUser{Callsign: "TVS1", Phase: RunwayRolling, GroundKts: 60, RollToEnd: c.toEnd, End: "24"}
		arr := finalAt("CSA1", 40*time.Second)
		d := r.Decide(time.Now(), []RunwayUser{dep, arr})
		if got := slices.Contains(d.Land, "CSA1"); got != c.cleared {
			t.Errorf("%s: cleared to land %v, want %v", c.name, got, c.cleared)
		}
	}
}
