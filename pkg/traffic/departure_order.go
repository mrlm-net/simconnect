package traffic

import (
	"time"
)

// DepartureSlot is a departure's place in its runway's departure order
// (RunwayClearances.Departures): the order the runway controller lines up
// and releases them in, not their creation order (VECTOR.PRO ask #96).
type DepartureSlot struct {
	Callsign string `json:"callsign"`
	// Number: 1 the next to take off.
	Number int `json:"number"`
	// Phase: "lined up" or "holding short".
	Phase string `json:"phase"`
	// Behind: the departure it follows, the one before it in the order, or
	// for the first the last one to start its roll ("" none).
	Behind string `json:"behind,omitempty"`
	// GapSec: the departure interval it needs behind Behind (seconds,
	// DepartureIntervalSpeeds), GapFor why that long: "wake" (Doc 4444
	// 5.8.3), "same route", "catch-up" (faster behind slower on the same
	// route) or "" the minimum between diverging departures.
	GapSec float64 `json:"gapSec,omitempty"`
	GapFor string  `json:"gapFor,omitempty"`
	// LeftSec: the first in the order, the interval still to run behind
	// the departure rolling or gone (seconds, 0 none).
	LeftSec float64 `json:"leftSec,omitempty"`
	// Waiting: why it waits now, as RunwayClearances.Waiting says.
	Waiting string `json:"waiting,omitempty"`
}

// departureGap is the interval a follower needs behind leader, and why
// (DepartureSlot.GapFor).
func departureGap(leader, follower RunwayUser) (time.Duration, string) {
	same := leader.Route != "" && leader.Route == follower.Route
	iv := DepartureIntervalSpeeds(leader.Wake, follower.Wake, same, leader.ClimbKts, follower.ClimbKts)
	base := DepartureInterval(leader.Wake, follower.Wake, same)
	route := DefaultDepartureInterval
	if same {
		route = SameRouteDepartureInterval
	}
	switch {
	case iv > base:
		return iv, "catch-up"
	case base > route:
		return iv, "wake"
	case same:
		return iv, "same route"
	}
	return iv, ""
}

// departureOrder is the departure order of a decision: ours lined up, then
// holding (sorted as worked; crossings left out). r.mu held.
func (r *RunwayController) departureOrder(now time.Time, linedUp, holding []RunwayUser, waiting map[string]string) []DepartureSlot {
	var order []RunwayUser
	phase := map[string]string{}
	for _, u := range linedUp {
		if !u.Arrival && !u.Crossing {
			order = append(order, u)
			phase[u.Callsign] = "lined up"
		}
	}
	for _, u := range holding {
		if !u.Crossing {
			order = append(order, u)
			phase[u.Callsign] = "holding short"
		}
	}
	var out []DepartureSlot
	for i, u := range order {
		s := DepartureSlot{Callsign: u.Callsign, Number: i + 1, Phase: phase[u.Callsign], Waiting: waiting[u.Callsign]}
		var leader *RunwayUser
		switch {
		case i > 0:
			leader = &order[i-1]
		case r.lastDep != nil && r.lastDep.Callsign != u.Callsign:
			leader = r.lastDep
			s.LeftSec = r.intervalLeft(now, u).Seconds()
		}
		if leader != nil {
			gap, why := departureGap(*leader, u)
			s.Behind, s.GapSec, s.GapFor = leader.Callsign, gap.Seconds(), why
		}
		out = append(out, s)
	}
	return out
}
