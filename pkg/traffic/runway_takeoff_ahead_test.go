package traffic

import (
	"testing"
	"time"
)

// TestTakeoffAhead (#1761 a): a take-off the player gives is held for the
// next arrival by the tower's own rule, at the line-up still to come.
func TestTakeoffAhead(t *testing.T) {
	r := NewRunwayController(RunwayControllerOptions{})
	arr := func(nm float64) RunwayUser {
		return RunwayUser{Callsign: "CSA1416", Arrival: true, Phase: RunwayFinal, Established: true, DistanceNM: nm, GroundKts: 140, End: "24", Wake: WakeFor("A320")}
	}
	liningUp := RunwayUser{Callsign: "TVS1292", Phase: RunwayLinedUp, LiningUp: true, LineUpIn: 50 * time.Second, End: "24", Wake: WakeFor("A320")}
	linedUp := RunwayUser{Callsign: "TVS1292", Phase: RunwayLinedUp, End: "24", Wake: WakeFor("A320")}
	for _, c := range []struct {
		name string
		dep  RunwayUser
		nm   float64
		want string
	}{
		{"lining up, arrival 3 NM", liningUp, 3, "CSA1416"},
		{"lining up, arrival 12 NM", liningUp, 12, ""},
		{"lined up, arrival 5 NM", linedUp, 5, ""},
		{"lined up, arrival 2 NM", linedUp, 2, "CSA1416"},
	} {
		if got := r.TakeoffAhead(c.dep, []RunwayUser{c.dep, arr(c.nm)}); got != c.want {
			t.Errorf("%s: held for %q, want %q", c.name, got, c.want)
		}
	}
	// To the other end, or not on its final yet: not this rule's.
	other := arr(3)
	other.End = "06"
	if got := r.TakeoffAhead(liningUp, []RunwayUser{liningUp, other}); got != "" {
		t.Errorf("arrival to the other end: held for %q", got)
	}
}
