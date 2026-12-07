package world

import (
	"testing"

	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// TestInWayOfDeparture: a line-up or take-off is held for anyone on the
// runway in its way (VECTOR.PRO #108): another departure lining up, lined
// up or backtracking, an arrival rolling out, a crossing; not for one
// holding short, nor (a take-off) for one lined up behind it, nor (a
// line-up at the threshold) for a departure on its roll.
func TestInWayOfDeparture(t *testing.T) {
	me := traffic.RunwayUser{Callsign: "DLH108", Phase: traffic.RunwayHoldingShort, End: "26"}
	meUp := traffic.RunwayUser{Callsign: "DLH108", Phase: traffic.RunwayLinedUp, End: "26", AlongM: 600}
	none := func(string) bool { return false }
	for _, c := range []struct {
		name       string
		list       []traffic.RunwayUser
		takeoff    bool
		backtracks bool
		back       func(string) bool
		want       string
	}{
		{"lining up", []traffic.RunwayUser{me, {Callsign: "EZY108", Phase: traffic.RunwayLinedUp, LiningUp: true, End: "26"}}, false, true, none, "EZY108"},
		{"lined up", []traffic.RunwayUser{me, {Callsign: "EZY108", Phase: traffic.RunwayLinedUp, End: "26"}}, false, false, none, "EZY108"},
		{"arrival rolling out", []traffic.RunwayUser{me, {Callsign: "KLM438", Phase: traffic.RunwayRolling, Arrival: true}}, false, true, none, "KLM438"},
		{"arrival rolling out, take-off", []traffic.RunwayUser{meUp, {Callsign: "KLM438", Phase: traffic.RunwayRolling, Arrival: true}}, true, false, none, "KLM438"},
		{"crossing", []traffic.RunwayUser{me, {Callsign: "OKABC", Phase: traffic.RunwayRolling, Crossing: true}}, false, false, none, "OKABC"},
		{"holding short", []traffic.RunwayUser{me, {Callsign: "EZY108", Phase: traffic.RunwayHoldingShort, End: "26"}}, false, true, none, ""},
		{"departure rolling, threshold entry", []traffic.RunwayUser{me, {Callsign: "EZY108", Phase: traffic.RunwayRolling, End: "26"}}, false, false, none, ""},
		{"departure rolling, backtrack entry", []traffic.RunwayUser{me, {Callsign: "EZY108", Phase: traffic.RunwayRolling, End: "26"}}, false, true, none, "EZY108"},
		{"take-off, lined up behind", []traffic.RunwayUser{meUp, {Callsign: "EZY108", Phase: traffic.RunwayLinedUp, End: "26", AlongM: 0}}, true, false, none, ""},
		{"take-off, lined up ahead", []traffic.RunwayUser{meUp, {Callsign: "EZY108", Phase: traffic.RunwayLinedUp, End: "26", AlongM: 1200}}, true, false, none, "EZY108"},
		{"take-off, backtracking behind", []traffic.RunwayUser{meUp, {Callsign: "EZY108", Phase: traffic.RunwayLinedUp, LiningUp: true, End: "26", AlongM: 0}}, true, false, func(string) bool { return true }, "EZY108"},
		{"take-off, other end", []traffic.RunwayUser{meUp, {Callsign: "EZY108", Phase: traffic.RunwayLinedUp, End: "08", AlongM: 0}}, true, false, none, "EZY108"},
		{"airborne", []traffic.RunwayUser{me, {Callsign: "EZY108", Phase: traffic.RunwayAirborne}}, false, true, none, ""},
	} {
		if got := inWayOfDeparture(c.list, "DLH108", c.takeoff, c.backtracks, c.back); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
