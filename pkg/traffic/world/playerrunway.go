package world

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// PlayerQuery is the player's ATC asking before it clears the user
// aircraft onto a runway: to line up, take off or land there.
type PlayerQuery struct {
	ICAO   string      `json:"icao"`
	Runway string      `json:"runway"` // runway end ("24")
	Phase  PlayerPhase `json:"phase"`  // PlayerLineUp, PlayerTakeoff, PlayerLanding or PlayerCrossing
	// Callsign and Model: the user aircraft as said and its model (its wake
	// and departure interval); optional.
	Callsign string `json:"callsign,omitempty"`
	Model    string `json:"model,omitempty"`
}

// RunwayAnswer is the World's tower answering a PlayerQuery: Free when the
// user aircraft may be cleared now; else what to tell it (Say) and why.
type RunwayAnswer struct {
	Free bool `json:"free"`
	// Say is what to clear it to instead: "line up and wait", "hold short"
	// (crossing), "cross behind" (with Behind), "hold
	// position", "continue approach" or "go around"; "" when Free.
	Say string `json:"say,omitempty"`
	// Behind is a conditional line-up's traffic as said: "the departing
	// Airbus A320", "the landing Boeing 737" ("behind the …, line up and
	// wait").
	Behind string `json:"behind,omitempty"`
	// Traffic is why, as said to a pilot: "traffic on the runway", "traffic
	// on a 3 mile final", "departing traffic", "landing traffic"; "" none.
	Traffic string `json:"traffic,omitempty"`
	// Why is the World's own reason, with call signs (for a log).
	Why string `json:"why,omitempty"`
	// Number is its place in the departure queue (0 not in it).
	Number int `json:"number,omitempty"`
	// AskAgainIn is when to ask again.
	AskAgainIn time.Duration `json:"askAgainIn,omitempty"`
}

// playerAskAgain: how soon a player's ATC asks again after a "not now".
const playerAskAgain = 10 * time.Second

// PlayerRunway answers q the way the World's tower decides for its own
// traffic, on a copy of the runway's state: nothing changes by asking. The
// player's ATC asks before it clears the user aircraft (live, the player
// cleared for take-off while OKRAX, cleared already, was lined up on 24).
// Without a connection or traffic on the runway it is free.
func (w *World) PlayerRunway(q PlayerQuery) RunwayAnswer {
	free := RunwayAnswer{Free: true}
	st := w.st
	st.mu.Lock()
	t := st.towers
	st.mu.Unlock()
	if t == nil {
		return free
	}
	icao := strings.ToUpper(q.ICAO)
	g, err := t.cc.graph(icao)
	if err != nil {
		return free
	}
	r, ok := runwayOf(g.Layout, q.Runway)
	if !ok {
		return free
	}
	k := icao + " " + r.Name()
	t.mu.Lock()
	rc := t.ctl[k]
	users := append([]traffic.RunwayUser(nil), t.users[k]...)
	t.mu.Unlock()
	if rc == nil {
		return free
	}
	name := q.Callsign
	if name == "" {
		name = "Player"
	}
	// The user aircraft as it would be: not as the host last cleared it.
	var list []traffic.RunwayUser
	for _, u := range users {
		if u.Callsign != name && !u.Host {
			list = append(list, u)
		}
	}
	list = append(list, t.newArrivals(g.Layout, r, list)...)
	u := traffic.RunwayUser{Callsign: name, Wake: traffic.WakeFor(q.Model)}
	// The end asked for: ours using the other end hold it, and it them, as
	// for their own (opposite directions, #1661; TFFJ: told free to line up
	// on 10 as WIA527 appeared 3 NM out on the 28 final).
	if _, e, ok := g.Layout.RunwayEnd(q.Runway); ok {
		u.End = e.Name
	}
	landing := q.Phase == PlayerLanding
	if q.Phase == PlayerCrossing {
		u.Phase, u.Crossing = traffic.RunwayHoldingShort, true
	} else if landing {
		_, end, _ := g.Layout.RunwayEnd(q.Runway)
		// Asking to land there: the user aircraft is coming in to that end,
		// ours to the other end are held off for it (player_opposite.go).
		st.core.noteLandingAsk(icao, end.Name, q.Model, t.cc.clock.Now())
		at := st.core.userAt()
		u.Phase, u.Arrival, u.Established = traffic.RunwayFinal, true, true
		u.DistanceNM = toLandingNM(at, end)
	} else {
		u.Phase = traffic.RunwayHoldingShort
	}
	d := rc.Clone().Decide(t.cc.clock.Now(), append(list, u))
	if landing {
		if _, ok := d.Waiting[name]; !ok {
			// Not the next to land, nobody in its way: the one landing first
			// (TFFJ: "continue approach" with no traffic or why for 2.5 min
			// as WIA527 came down the 28 final toward it).
			d.Waiting[name] = landingFirst(list, u, d.NextArrival)
		}
	}
	a := playerAnswer(t, q.Phase, name, d)
	if a.Free && q.Phase != PlayerCrossing {
		// A runway crossing this one in use: not through it (a take-off on
		// 24 runs through 12/30).
		if x, why := t.crossingBusy(icao, r, g.Layout.Runways); x != "" {
			a = RunwayAnswer{Say: "hold position", Traffic: "traffic on runway " + x, Why: why, AskAgainIn: playerAskAgain}
			if landing {
				a.Say = "continue approach"
			}
		}
	}
	return a
}

// newArrivals are ours coming in to runway r of layout l that its users
// (list, as the towers saw them at their last look, once a second) do not
// have yet: appeared since, on their way in from where they are or
// appear, as arrivals on its final (TFFJ: the player told free to line up
// on 10 in the second WIA527 appeared 3 NM out on the 28 final, then
// lined up, and WIA527 went round and round).
func (t *towers) newArrivals(l *airport.Layout, r airport.Runway, list []traffic.RunwayUser) []traffic.RunwayUser {
	var out []traffic.RunwayUser
	for _, it := range t.cc.snapshotItems() {
		if it.arr == nil || it.ICAO != l.ICAO {
			continue
		}
		it.mu.Lock()
		v, at := it.view, it.appearAt
		it.mu.Unlock()
		own, ok := runwayOf(l, v.Runway)
		_, end, okEnd := l.RunwayEnd(v.Runway)
		if !ok || !okEnd || own.Name() != r.Name() || v.OnGround || v.Done || v.State != "spawning" && v.State != "approaching" ||
			slices.ContainsFunc(list, func(u traffic.RunwayUser) bool { return u.Callsign == v.Tail }) {
			continue
		}
		if v.Position != (airport.LatLon{}) {
			at = v.Position
		}
		if at == (airport.LatLon{}) {
			continue
		}
		out = append(out, traffic.RunwayUser{Callsign: v.Tail, Wake: traffic.WakeFor(v.Model), Phase: traffic.RunwayFinal, Arrival: true, Established: true,
			End: end.Name, DistanceNM: toLandingNM(at, end), GroundKts: math.Max(v.GroundSpeed, oppositeApproachKts)})
	}
	return out
}

// landingFirst is why arrival u is not cleared to land, the runway's own
// reasons none: the next arrival to land, next ("" none), when not u; to
// the other end, opposite direction. "" none.
func landingFirst(users []traffic.RunwayUser, u traffic.RunwayUser, next string) string {
	for _, v := range users {
		if v.Callsign != next || next == u.Callsign {
			continue
		}
		if v.End != "" && u.End != "" && v.End != u.End {
			return v.Callsign + " landing on " + v.End
		}
		return fmt.Sprintf("%s lands in %s", v.Callsign, v.LandsIn().Round(time.Second))
	}
	return ""
}

// crossingBusy is a runway crossing r at icao with traffic on it or close
// in on its final ("" none), and who.
func (t *towers) crossingBusy(icao string, r airport.Runway, runways []airport.Runway) (string, string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, x := range runways {
		if x.Name() == r.Name() || !runwaysCross(r, x) {
			continue
		}
		for _, u := range t.users[icao+" "+x.Name()] {
			switch {
			case u.Phase == traffic.RunwayRolling || u.Phase == traffic.RunwayLinedUp:
				return x.Name(), u.Callsign + " on " + x.Name()
			case u.Phase == traffic.RunwayFinal && u.DistanceNM < crossingFinalNM:
				return x.Name(), u.Callsign + " on final " + x.Name()
			}
		}
	}
	return "", ""
}

// crossingFinalNM: traffic this close in on the final of a crossing runway
// keeps the player off its own.
const crossingFinalNM = 3.0

// playerAnswer reads the tower's decision d for the user aircraft name.
func playerAnswer(t *towers, phase PlayerPhase, name string, d traffic.RunwayClearances) RunwayAnswer {
	has := func(l []string) bool {
		for _, s := range l {
			if s == name {
				return true
			}
		}
		return false
	}
	why := d.Waiting[name]
	a := RunwayAnswer{Why: why, Traffic: trafficSaid(why), AskAgainIn: playerAskAgain}
	fmt.Sscanf(why, "number %d for departure", &a.Number)
	switch phase {
	case PlayerCrossing:
		switch {
		case has(d.Cross):
			return RunwayAnswer{Free: true}
		case d.CrossBehind[name] != "":
			a.Say, a.Behind = "cross behind", "the landing "+t.arrivalSaid(d.CrossBehind[name])
		default:
			a.Say = "hold short"
		}
		return a
	case PlayerLanding:
		switch {
		case has(d.Land):
			return RunwayAnswer{Free: true}
		case has(d.GoAround):
			a.Say = "go around"
		default:
			a.Say = "continue approach"
		}
		return a
	case PlayerLineUp:
		if has(d.LineUp) || has(d.Takeoff) {
			return RunwayAnswer{Free: true}
		}
	default: // take-off
		if has(d.Takeoff) {
			return RunwayAnswer{Free: true}
		}
		if has(d.LineUp) {
			a.Say = "line up and wait"
			return a
		}
	}
	switch {
	case d.LineUpBehind[name] != "":
		a.Say, a.Behind = "line up and wait", "the landing "+t.arrivalSaid(d.LineUpBehind[name])
	case d.LineUpBehindDeparting[name] != "":
		a.Say, a.Behind = "line up and wait", "the departing "+t.arrivalSaid(d.LineUpBehindDeparting[name])
	default:
		a.Say = "hold position"
	}
	return a
}

// trafficSaid is the tower's reason why (call signs) as said to a pilot,
// never with a call sign: "OKRAX on the runway" → "traffic on the
// runway", "AFR1 on a 2.4 NM final" → "traffic on a 2 mile final", "AFR1
// lands in 1m10s" → "landing traffic", "1m behind OKRAX" → "departing
// traffic", "WIA527 going around" → "traffic going around", "WIA527
// landing on 28" or "WIA412 departing from 28" (the other end) →
// "opposite direction traffic" (the relative movement as CAP 413 5.23
// says it); "" none. A reason not known here: "traffic".
func trafficSaid(why string) string {
	var nm float64
	switch {
	case why == "" || strings.HasPrefix(why, "number ") || why == "cleared by its own ATC":
		return ""
	case why == "runway closed":
		return why
	case strings.HasSuffix(why, " on the runway"):
		return "traffic on the runway"
	case strings.HasSuffix(why, " on the crossing runway"):
		return "traffic on the crossing runway"
	case strings.Contains(why, " NM final"):
		if i := strings.Index(why, " on a "); i >= 0 {
			fmt.Sscanf(why[i+len(" on a "):], "%f", &nm)
		}
		return fmt.Sprintf("traffic on a %d mile final", max(1, int(nm+0.5)))
	case strings.Contains(why, " landing on ") || strings.Contains(why, " departing from "):
		return "opposite direction traffic"
	case strings.HasSuffix(why, " going around"):
		return "traffic going around"
	case strings.Contains(why, " lands in ") || strings.HasSuffix(why, " landing"):
		return "landing traffic"
	case strings.HasSuffix(why, " lining up"):
		return "traffic lining up"
	case strings.Contains(why, " behind ") || strings.HasSuffix(why, " departing first") || strings.HasSuffix(why, " departing ahead") || why == "departing traffic":
		return "departing traffic"
	}
	return "traffic"
}

// CircuitConfig is the circuit the World flies at icao's runway rwy (as
// set on the map, else the default): the player's ATC joins the user
// aircraft to the same circuit.
func (w *World) CircuitConfig(icao, rwy string) traffic.CircuitConfig {
	return w.st.core.circuitConfig(strings.ToUpper(icao), rwy)
}

// PlayerCircuitJoin is how the World's tower joins a VFR arrival from pos
// to icao's runway rwy (traffic.CircuitJoinFor on the World's circuit
// there): the circuit (its side may be turned round to the side pos is
// on) and the leg to join — downwind, base, a straight-in final, or
// overhead.
func (w *World) PlayerCircuitJoin(icao, rwy string, pos airport.LatLon) (traffic.CircuitConfig, traffic.CircuitLeg, error) {
	st := w.st
	st.mu.Lock()
	cc := st.control
	st.mu.Unlock()
	if cc == nil {
		return traffic.CircuitConfig{}, "", errors.New("world: not connected")
	}
	g, err := cc.graph(strings.ToUpper(icao))
	if err != nil {
		return traffic.CircuitConfig{}, "", err
	}
	return traffic.CircuitJoinFor(g.Layout, rwy, w.CircuitConfig(icao, rwy), pos)
}
