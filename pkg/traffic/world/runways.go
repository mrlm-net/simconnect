package world

import (
	"errors"
	"math"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/nav"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// The towers on the map (#393): a runway controller per airport and
// runway clears our departures to line up and take off, and our traffic
// to cross, by what the runway is doing — our arrivals, departures and
// crossings, and respected other traffic — and sends an arrival around
// when the runway is not free on short final (#394), to be sequenced again. Aircraft spawned with "hold at
// every clearance" are the user's: counted, never cleared.
//
//	GET /api/runways?icao=LKPR — each runway's users and who waits for what

type towers struct {
	cc *controlCenter
	s  *scheduler

	mu      sync.Mutex
	ctl     map[string]*traffic.RunwayController // by "ICAO runway"
	given   map[string]bool                      // clearances given: "tail action"
	waiting map[string]string                    // why each waits, as last logged
	last    map[string][]runwayUserView          // the users, for the API
	// deps: each runway's departure order as last decided, by "ICAO
	// runway" (traffic.RunwayClearances.Departures, its waits as given).
	deps map[string][]traffic.DepartureSlot
	// behind: departures cleared to line up behind a landing aircraft
	// (#509), by call sign: that aircraft, and the departure's runway.
	behind map[string]behindClearance
	// behindPassed: ours told to line up behind a landing aircraft (the
	// AI's conditional line-up, #509), due now that it has passed their
	// way in, by departure: that arrival, rolling on away from them, is
	// not in the way of their crew's line-up (guardLineUps, #118).
	behindPassed map[string]string
	// heldFor: departures told to hold position for want of time before an
	// arrival, by call sign, that arrival: not cleared again until it has
	// landed and rolled out (no "hold position" then "cleared for take-off"
	// three seconds later: live, DCDHS).
	heldFor map[string]string
	next    map[string]string // the next arrival to land, by "ICAO runway"
	// users: each runway's users as last decided on, by "ICAO runway", for
	// the player's ATC asking (PlayerRunway).
	users map[string][]traffic.RunwayUser
	// userPrev: where the user aircraft was at the last look (its way).
	userPrev airport.LatLon
	// playerStand: the stand held for the user aircraft, "ICAO LABEL".
	playerStand string
	// grantAt: when the runway controller last granted each clearance
	// ("tail action"): one waiting on the agenda is dropped once it is
	// no longer granted.
	grantAt map[string]time.Time
	// rtoJudged: departures whose crew has judged its take-off roll (#621).
	rtoJudged map[string]bool
	// noClearance: go-arounds each arrival flew for want of a landing
	// clearance (#1411).
	noClearance map[string]int
}

// behindClearance is a conditional line-up or crossing (cross) waiting
// for its arrival.
type behindClearance struct {
	arrival, icao, rwy string
	cross              bool
	// departing: behind ours on its take-off roll (LineUpBehindDeparting),
	// not a landing aircraft.
	departing bool
}

type runwayUserView struct {
	Callsign string `json:"callsign"`
	Phase    string `json:"phase"`
	Waiting  string `json:"waiting,omitempty"`
	// departure: a departure (not crossing, not landing), for the number
	// to depart before a new one (departuresAhead).
	departure bool
}

func newTowers(cc *controlCenter, s *scheduler) *towers {
	return &towers{cc: cc, s: s, ctl: map[string]*traffic.RunwayController{}, given: map[string]bool{}, waiting: map[string]string{}, last: map[string][]runwayUserView{}, behind: map[string]behindClearance{}, next: map[string]string{}, rtoJudged: map[string]bool{}}
}

var phaseNames = map[traffic.RunwayPhase]string{traffic.RunwayHoldingShort: "holding short", traffic.RunwayLinedUp: "lined up",
	traffic.RunwayRolling: "on the runway", traffic.RunwayAirborne: "airborne", traffic.RunwayFinal: "final"}

// runwayOf is the runway of a runway end or runway name ("06", "06/24").
func runwayOf(l *airport.Layout, name string) (airport.Runway, bool) {
	for _, r := range l.Runways {
		if r.Name() == name || r.Primary.Name == name || r.Secondary.Name == name {
			return r, true
		}
	}
	return airport.Runway{}, false
}

// onRunway reports whether p is on the runway's surface (and a margin).
func onRunway(r airport.Runway, p airport.LatLon) bool {
	return onRunwayWithin(r, p, 15)
}

// vacatedClearM: a vacating aircraft's reference point this far beyond
// the runway edge has its tail clear of the runway too.
const vacatedClearM = 40.0

// onRunwayWithin reports whether p is on the runway or within margin
// meters of its edges.
func onRunwayWithin(r airport.Runway, p airport.LatLon, margin float64) bool {
	a, b := r.Primary.Threshold, r.Secondary.Threshold
	along := calc.AlongTrackMeters(a.Lat, a.Lon, b.Lat, b.Lon, p.Lat, p.Lon)
	cross := math.Abs(calc.CrossTrackMeters(a.Lat, a.Lon, b.Lat, b.Lon, p.Lat, p.Lon))
	return along > -100 && along < r.Length+100 && cross < r.Width/2+margin
}

func (t *towers) tick(now time.Time) {
	t.cc.mu.Lock()
	items := make([]*controlled, 0, len(t.cc.items))
	for _, it := range t.cc.items {
		items = append(items, it)
	}
	t.cc.mu.Unlock()
	type key struct{ icao, rwy string }
	users := map[key][]traffic.RunwayUser{}
	ours := map[string]*controlled{}
	graphs := map[string]*airport.Layout{}
	var cross []crossUse // ours using a runway that a crossing one waits for
	pos := map[string]airport.LatLon{}
	layout := func(icao string) *airport.Layout {
		if l, ok := graphs[icao]; ok {
			return l
		}
		g, err := t.cc.graph(icao)
		if err != nil {
			graphs[icao] = nil
			return nil
		}
		graphs[icao] = g.Layout
		return g.Layout
	}
	for _, it := range items {
		l := layout(it.ICAO)
		if l == nil {
			continue
		}
		it.mu.Lock()
		v, id := it.view, it.objectID
		it.mu.Unlock()
		if v.Done {
			continue
		}
		// Taxiing up to a crossing (not stopped at it yet): in its queue, so
		// it is cleared across before its holding point when nothing is in
		// the way and rolls on (the user: crossings keep the flow).
		crossName, approaching := "", false
		if v.State == "taxiing" && v.OnGround {
			if g, err := t.cc.graph(it.ICAO); err == nil {
				if own, ok := runwayOf(l, v.Runway); ok {
					crossName, approaching = crossingAhead(g, own.Index, v.Position, v.Route, v.Nodes)
				}
			}
		}
		if v.State != "holding short" && !approaching {
			t.forget(v.Tail) // the next crossing is cleared afresh
		}
		model := v.Model
		u := traffic.RunwayUser{Callsign: v.Tail, Wake: traffic.WakeFor(model), Route: v.Procedure, Other: it.gates.Load(), End: v.Runway}
		if it.dep != nil {
			u.ClimbKts = climbKts(model) // the interval and order behind a slower one
		}
		own, ok := runwayOf(l, v.Runway)
		if !ok {
			continue
		}
		// Taxiing up to its runway, told to line up behind the next arrival
		// (#1568): in the queue as at its holding point, lined up once that
		// one has passed.
		behindNext := it.dep != nil && v.State == "taxiing" && v.OnGround && t.behindOf(v.Tail)
		// Taxiing across a runway (cleared, or not waiting to be): on it.
		if v.State == "taxiing" && v.OnGround && !behindNext {
			on := false
			for _, r := range l.Runways {
				if onRunway(r, v.Position) {
					on = true
					u.Phase, u.Crossing = traffic.RunwayRolling, true
					users[key{it.ICAO, r.Name()}] = append(users[key{it.ICAO, r.Name()}], u)
				}
			}
			if !on && approaching {
				u.Phase, u.Crossing = traffic.RunwayHoldingShort, true
				users[key{it.ICAO, crossName}] = append(users[key{it.ICAO, crossName}], u)
			}
			continue
		}
		rk := key{it.ICAO, own.Name()}
		switch {
		case v.State == "holding short" && v.HoldingShortOf != "" && v.HoldingShortOf != own.Name():
			// Crossing another runway.
			x, ok := runwayOf(l, v.HoldingShortOf)
			if !ok {
				continue
			}
			u.Phase, u.Crossing = traffic.RunwayHoldingShort, true
			rk = key{it.ICAO, x.Name()}
		case it.dep != nil && (v.State == "holding short" || behindNext):
			u.Phase, u.LineUpIn, u.RollToEnd = traffic.RunwayHoldingShort, it.dep.LineUpLeft(), it.dep.RollToEnd()
			u.AlongM = alongRunway(l, v.Runway, v.Position) // its way in: an intersection's
			u.Backtracks = it.dep.Backtracks()
			// Cleared to line up (behind the one departing or landing too) and
			// not moving yet: it goes first, nobody else is lined up past it
			// (live, TVS1608 at A and RYR257 at Z; offline LKPR, CSA693 and
			// THY675 both told to line up behind the landing A320neo). Still
			// holding short for the arrivals: not traffic on the runway.
			t.mu.Lock()
			u.LineUpCleared = t.given[v.Tail+" lineup"]
			t.mu.Unlock()
		case it.dep != nil && (v.State == "lining up" || v.State == "lined up"):
			u.Phase, u.LiningUp, u.RollToEnd = traffic.RunwayLinedUp, v.State == "lining up", it.dep.RollToEnd()
			if u.LiningUp {
				u.LineUpIn = it.dep.LineUpLeft()
			}
			if _, end, ok := l.RunwayEnd(v.Runway); ok {
				d := calc.HaversineMeters(end.Threshold.Lat, end.Threshold.Lon, v.Position.Lat, v.Position.Lon)
				b := calc.BearingDegrees(end.Threshold.Lat, end.Threshold.Lon, v.Position.Lat, v.Position.Lon)
				u.AlongM = math.Max(0, d*math.Cos((b-end.Heading)*math.Pi/180))
			}
		case it.dep != nil && v.State == "departing" && v.OnGround:
			u.Phase, u.GroundKts, u.RollToEnd = traffic.RunwayRolling, v.GroundSpeed, it.dep.RollToEnd()
			u.AlongM = alongRunway(l, v.Runway, v.Position)
		case it.dep != nil && v.State == "departing":
			u.Phase = traffic.RunwayAirborne
		case it.arr != nil && v.State == "approaching" && !v.OnGround && climbingOut(l, v):
			// Gone around, climbing out ahead of its runway: no take-off
			// under it until it is clear.
			u.Phase, u.GoingAround = traffic.RunwayAirborne, true
		case it.arr != nil && (v.State == "approaching" || v.State == "landing") && !v.OnGround:
			rw, end, _ := l.RunwayEnd(v.Runway)
			d := it.toThresholdNM(v.Position, v.Heading, end, rw.Length)
			if d > 3 {
				t.forgetGoAround(v.Tail) // out again: another go-around may follow
			}
			if d > 20 {
				continue
			}
			u.Phase, u.Arrival, u.DistanceNM, u.GroundKts = traffic.RunwayFinal, true, d, v.GroundSpeed
			u.FinalKts = traffic.ProfileFor(model).Approach.ApproachKts + t.cc.wxGustFor(v.Tail, 0) // as flown, gusts too
			// Established: its STAR and approach flown, on the final (#486);
			// a circuit arrival once it has turned final.
			u.Established = id != 0 && (len(it.arr.ProcedureRoute()) == 0 || it.arr.CircuitFinal())
		case it.arr != nil && (v.State == "landing" || v.State == "rollout"):
			u.Phase, u.Arrival = traffic.RunwayRolling, true
			u.AlongM = alongRunway(l, v.Runway, v.Position) // past an intersection: lined up behind (lineUpBehind)
		case it.arr != nil && v.State == "vacating":
			// Off the runway once it is clear of it (its tail too), not when
			// it stops past the holding point: live, RYR1485 held a lined-up
			// departure 35 s after it had turned off (2026-10-02).
			if !onRunwayWithin(own, v.Position, vacatedClearM) {
				continue
			}
			u.Phase, u.Arrival = traffic.RunwayRolling, true
		default:
			continue
		}
		if u.Arrival {
			if p := it.arr.Plan(); p != nil && p.Backtrack {
				u.Backtracks = true // back along the runway to its way off (#1563)
			}
			// No way off clear of departures (wayoff.go): the departure goes
			// first (#1640). Never a player's arrival (#1096).
			u.WayOffBlocked = u.Phase == traffic.RunwayFinal && !it.gates.Load() && it.wayOffBlocked.Load()
		}
		if c, ok := crossUseOf(it.ICAO, u, v.Position, it.dep != nil, t.givenTakeoff(v.Tail)); ok {
			cross = append(cross, c)
		}
		pos[v.Tail] = v.Position
		ours[v.Tail] = it
		users[rk] = append(users[rk], u)
	}
	// Respected other traffic: on a runway, or arriving on the one in use.
	if t.s.mgr.Options().Others == traffic.OtherRespect {
		// Ours are counted above, on their own runway: the manager does not
		// know the aircraft spawned on the map and would count them again as
		// other traffic (a departure rolling through the crossing runway
		// showed on 12/30 as well as on 06/24).
		ownIDs := t.cc.ownIDs()
		for _, icao := range t.s.mgr.Airports() {
			l := layout(icao)
			if l == nil {
				continue
			}
			g, _ := t.cc.graph(icao)
			arrRwy := t.cc.activeRunway(g, true)
			_, end, _ := l.RunwayEnd(arrRwy)
			for _, a := range t.s.mgr.Others(icao) {
				if a.User || ownIDs[a.ObjectID] || (a.Tail != "" && t.cc.byTail(a.Tail) != nil) {
					continue
				}
				u := traffic.RunwayUser{Callsign: nameOf(a), Wake: traffic.WakeFor(a.Title), Other: true}
				switch a.Phase {
				case traffic.PhaseRunway:
					for _, r := range l.Runways {
						if onRunway(r, a.Position) {
							u.Phase = traffic.RunwayRolling
							users[key{icao, r.Name()}] = append(users[key{icao, r.Name()}], u)
						}
					}
				case traffic.PhaseArriving:
					if r, ok := runwayOf(l, arrRwy); ok {
						u.Phase, u.Arrival = traffic.RunwayFinal, true
						u.DistanceNM, u.GroundKts = toLandingNM(a.Position, end), a.GroundKts
						users[key{icao, r.Name()}] = append(users[key{icao, r.Name()}], u)
					}
				}
			}
		}
	}
	// The user aircraft (#739): as the host's ATC cleared it (holding short
	// in the departure queue; lined up, rolling or crossing on the runway)
	// and as it is seen, on a runway or close in on a final, cleared or not,
	// on every runway crossing that one too; a stale clearance expires.
	ua := userAircraft(t.cc.world.Aircraft())
	if p, ok := t.cc.core.playerClearance(); ok {
		t.cc.core.expirePlayer(ua, layout(p.ICAO))
	}
	var pc *PlayerClearance
	if p, ok := t.cc.core.playerClearance(); ok {
		pc = &p
	}
	for k, list := range playerUsers(pc, ua, t.s.mgr.Airports(), layout) {
		users[key{k[0], k[1]}] = append(users[key{k[0], k[1]}], list...)
	}
	// Its uses a crossing or close parallel runway waits for, as ours':
	// at the fields ours are at too (none scheduled: spawned by hand).
	fieldsNow := slices.Clone(t.s.mgr.Airports())
	for _, it := range items {
		if !slices.Contains(fieldsNow, it.ICAO) {
			fieldsNow = append(fieldsNow, it.ICAO)
		}
	}
	cross = append(cross, playerCrossUses(pc, ua, fieldsNow, layout)...)
	// On the ground: where it is going, for ours to give way (#739).
	t.mu.Lock()
	prev := t.userPrev
	if ua != nil {
		t.userPrev = ua.Position
	}
	t.mu.Unlock()
	t.reportUserGround(ua, prev, t.s.mgr.Airports(), layout)
	t.syncPlayerStand(pc, ua)
	// Service vehicles holding short to cross (#752): in the queue as any
	// crossing.
	for _, k := range t.cc.vehicles().runwaysWaiting() {
		users[key{k[0], k[1]}] = append(users[key{k[0], k[1]}], t.cc.vehicles().crossingUsers(k[0], k[1])...)
	}
	// A gap for a change of the runway in use (the selector's Ready moment):
	// no more arrivals within runwayChangeGapNM than finish on the old
	// runway (runwayChangeKeepArrivals); take-offs under way finish there.
	busy, nearby := map[string]bool{}, map[string]int{}
	for k, list := range users {
		for _, u := range list {
			if u.Arrival && u.Phase == traffic.RunwayFinal && u.DistanceNM <= runwayChangeGapNM {
				nearby[k.icao]++
				// One still vectored this close is not moved to another runway
				// in mid-turn: no change until it is established or landed.
				busy[k.icao] = busy[k.icao] || nearby[k.icao] > runwayChangeKeepArrivals || !u.Established
			}
		}
	}
	t.cc.core.setRunwaysBusy(busy)
	// A runway nobody uses now shows nobody: its last state stayed on
	// (live, "12/30 · WZZ100 on the runway" long after it had crossed).
	t.mu.Lock()
	for name := range t.last {
		icao, rwy, _ := strings.Cut(name, " ")
		if _, used := users[key{icao, rwy}]; !used {
			delete(t.last, name)
			delete(t.users, name)
			delete(t.deps, name)
		}
	}
	t.mu.Unlock()
	// The crews cleared onto a runway look before they enter it (#118).
	fields := map[string]bool{}
	for _, it := range items {
		fields[it.ICAO] = true
	}
	for icao := range fields {
		if l := layout(icao); l != nil {
			t.guardLineUps(icao, l, func(rwy string) []traffic.RunwayUser { return users[key{icao, rwy}] })
		}
	}
	for k, list := range users {
		t.mu.Lock()
		rc := t.ctl[k.icao+" "+k.rwy]
		if rc == nil {
			rc = traffic.NewRunwayController(traffic.RunwayControllerOptions{})
			t.ctl[k.icao+" "+k.rwy] = rc
		}
		t.mu.Unlock()
		c := rc.Decide(now, list)
		// The host's ATC cleared the user aircraft onto it (#710): none of
		// ours lines up, takes off, lands or crosses meanwhile.
		if t.cc.core.playerBlocks(k.icao, k.rwy, layout(k.icao)) {
			c.LineUp, c.Takeoff, c.Land, c.Cross, c.LineUpBehind, c.CrossBehind, c.LineUpBehindDeparting = nil, nil, nil, nil, nil, nil, nil
		}
		// A runway closed (works, a NOTAM; closures.go) or held: no line-up,
		// take-off or landing on it; ours on a short final go around
		// (crossing it stays allowed).
		// k.rwy is the runway ("06/24"): shut when either end is (ClosedEnd
		// takes an end; given the name it matched nothing, live a take-off
		// cleared on a runway held for the rescue vehicles).
		shut := nav.RunwayLimits{Closed: t.cc.core.shut(k.icao)}
		if slices.ContainsFunc(strings.Split(k.rwy, "/"), shut.ClosedEnd) {
			closedClearances(&c, list)
		}
		// A crossing runway in use: take-offs and landings wait for it; one
		// cleared here, the crossing ones wait for it in turn.
		if l := layout(k.icao); l != nil {
			c.Takeoff = t.crossFilter(l, k.rwy, c.Takeoff, &c, &cross, pos, ours, true)
			c.Land = t.crossFilter(l, k.rwy, c.Land, &c, &cross, pos, ours, false)
		}
		// Held for an arrival (no time before it): not cleared until it is
		// down and off the final.
		c.Takeoff, c.LineUp = t.stillHeld(c.Takeoff, list, &c), t.stillHeld(c.LineUp, list, &c)
		// Its way out clear of the arrivals' ways in (takeoff_plan.go).
		if g, err := t.cc.graph(k.icao); err == nil {
			c.Takeoff = t.takeoffFilter(g, c.Takeoff, &c, ours)
			c.LineUp = t.lineUpFilter(g, c.LineUp, &c, ours)
		}
		// Inside its slot's window (flowops.go): none sooner.
		c.Takeoff, c.LineUp = t.slotFilter(c.Takeoff, &c, ours), t.slotFilter(c.LineUp, &c, ours)
		t.slotFilterBehind(c.LineUpBehind, &c, ours)
		t.slotFilterBehind(c.LineUpBehindDeparting, &c, ours)
		// A VIP's runway window, or a military crossing near (specialops.go).
		c.Takeoff, c.LineUp = t.specialFilter(k.icao, k.rwy, c.Takeoff, &c, ours), t.specialFilter(k.icao, k.rwy, c.LineUp, &c, ours)
		t.specialFilterBehind(k.icao, k.rwy, c.LineUpBehind, &c, ours)
		t.specialFilterBehind(k.icao, k.rwy, c.LineUpBehindDeparting, &c, ours)
		t.lineUpBehind(rc, k.icao, k.rwy, list, ours)
		t.crewDecides(k.icao, list, ours)
		t.crewRejects(ours)
		rolling := map[string]float64{} // ours on the take-off roll: their speed
		for _, u := range list {
			if u.Phase == traffic.RunwayRolling && !u.Arrival {
				rolling[u.Callsign] = u.GroundKts
			}
		}
		t.apply(k.icao, k.rwy, c, ours, rolling)
		t.showTowerHeld(list, c, ours)
		t.cc.vehicles().crossCleared(k.icao, c.Cross)
		t.mu.Lock()
		t.next[k.icao+" "+k.rwy] = c.NextArrival
		if t.users == nil {
			t.users = map[string][]traffic.RunwayUser{}
		}
		t.users[k.icao+" "+k.rwy] = append([]traffic.RunwayUser(nil), list...)
		t.mu.Unlock()
		var view []runwayUserView
		for _, u := range list {
			view = append(view, runwayUserView{Callsign: u.Callsign, Phase: phaseNames[u.Phase], Waiting: c.Waiting[u.Callsign], departure: !u.Arrival && !u.Crossing})
		}
		// The departure order, each one's wait as finally decided (the
		// filters above may hold one the controller cleared).
		deps := slices.Clone(c.Departures)
		for i := range deps {
			deps[i].Waiting = c.Waiting[deps[i].Callsign]
		}
		t.mu.Lock()
		t.last[k.icao+" "+k.rwy] = view
		if t.deps == nil {
			t.deps = map[string][]traffic.DepartureSlot{}
		}
		t.deps[k.icao+" "+k.rwy] = deps
		t.mu.Unlock()
	}
	t.rollThrough(now, items, layout) // the take-off offered rolling through (#1568)
	t.takeoffArrivals(items, layout)  // nor from the holding point or lining up with an arrival too close (VECTOR.PRO #134 a)
}

// behind gives departure it a conditional line-up behind arrival (#509):
// said now, lined up by lineUpBehind once the arrival has passed.
func (t *towers) clearBehind(it *controlled, arrival, icao, rwy string) {
	t.mu.Lock()
	t.behind[it.Tail] = behindClearance{arrival: arrival, icao: icao, rwy: rwy}
	t.given[it.Tail+" lineup"] = true
	t.mu.Unlock()
}

// nextArrival is the next arrival to land on its runway ("" none).
func (t *towers) nextArrival(it *controlled) string {
	l := it.graph.Layout
	it.mu.Lock()
	rwy := it.view.Runway
	it.mu.Unlock()
	r, ok := runwayOf(l, rwy)
	if !ok {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.next[it.ICAO+" "+r.Name()]
}

// behindNext is the user's conditional line-up of departure it behind the
// next arrival (#509); an error when none is to land.
func (t *towers) behindNext(it *controlled) error {
	it.mu.Lock()
	rwy := it.view.Runway
	it.mu.Unlock()
	r, _ := runwayOf(it.graph.Layout, rwy)
	// One of ours told to line up behind already on that runway: not a
	// second, held (the AI's tower gives one, Decide; VECTOR.PRO #134,
	// TNCM: JBU436 and WIA558 told 0.4 s apart behind the landing 747, both
	// lined up as it passed, -100).
	if other := t.behindOther(it.Tail, it.ICAO, r.Name()); other != "" {
		it.mu.Lock()
		it.departHeld, it.view.DepartHeld = other, other
		it.mu.Unlock()
		it.cc.log.printf("%-6s lineupbehind: %s told to line up behind already, hold position", it.Tail, other)
		return nil
	}
	arr := t.nextArrival(it)
	if arr == "" {
		return errors.New("no arrival to line up behind")
	}
	t.clearBehind(it, arr, it.ICAO, r.Name())
	return nil
}

// behindOther is a departure other than tail told to line up behind an
// arrival on icao's runway rwy (by name), "" none.
func (t *towers) behindOther(tail, icao, rwy string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	for dep, b := range t.behind {
		if dep != tail && !b.cross && !b.departing && b.icao == icao && b.rwy == rwy {
			return dep
		}
	}
	return ""
}

// arrivalSaid is an arrival as a tower names it in a condition: its type
// ("Airbus A320"), "aircraft" when not one of ours.
func (t *towers) arrivalSaid(cs string) string {
	if a := t.cc.byTail(cs); a != nil {
		a.mu.Lock()
		model := a.view.Model
		a.mu.Unlock()
		return typeSaid(traffic.ProfileFor(strings.SplitN(model, liverySep, 2)[0]).Type)
	}
	return "aircraft"
}

// lineUpBehind lines up the departures cleared behind a landing aircraft
// once it has passed: no longer on the final — for an intersection
// departure, off the runway too.
func (t *towers) lineUpBehind(rc *traffic.RunwayController, icao, rwy string, list []traffic.RunwayUser, ours map[string]*controlled) {
	t.mu.Lock()
	var due, noRoom []string
	crossing := map[string]bool{}
	noRoomFor := map[string]string{} // the arrival there was no time before
	for dep, b := range t.behind {
		if b.icao != icao || b.rwy != rwy {
			continue
		}
		it := ours[dep]
		if it == nil || it.dep == nil && !b.cross {
			delete(t.behind, dep) // gone, or no longer holding short
			continue
		}
		phase, there, back := traffic.RunwayPhase(0), false, false
		for _, u := range list {
			if u.Callsign == b.arrival {
				phase, there, back = u.Phase, true, u.Backtracks
			}
		}
		passed := !there || phase != traffic.RunwayFinal
		if there && back {
			passed = false // it comes back along the runway: once it is off (#1563)
		}
		if b.departing {
			// Behind a departure: once it is airborne, or from the full
			// length once it is well into its roll and away (from an
			// intersection it has to pass it: airborne).
			var lead traffic.RunwayUser
			for _, u := range list {
				if u.Callsign == b.arrival {
					lead = u
				}
			}
			full := it.dep == nil || it.dep.Route() == nil || it.dep.Route().Entry == ""
			passed = !there || phase != traffic.RunwayRolling || full && lead.GroundKts >= behindDepartingKts
		} else if b.cross && there {
			passed = false // across once it is off the runway: where it rolls to is not known
		} else if !b.cross {
			if r := it.dep.Route(); r != nil && r.Entry != "" && there {
				// An intersection: once the landing one has rolled past it, by
				// intersectionPassed, not only once it is off the runway (live,
				// TVS480 lined up 79 s after the A320neo touched down, when it
				// vacated).
				var lead traffic.RunwayUser
				for _, u := range list {
					if u.Callsign == b.arrival {
						lead = u
					}
				}
				it.mu.Lock()
				rwy, at := it.view.Runway, it.view.Position
				it.mu.Unlock()
				var l *airport.Layout
				if g, err := t.cc.graph(it.ICAO); err == nil {
					l = g.Layout
				}
				passed = !back && phase == traffic.RunwayRolling && l != nil && lead.AlongM > alongRunway(l, rwy, at)+traffic.IntersectionPassed(dep)
			}
		}
		if passed && !b.cross {
			// Still time before the arrival after it? Else not now: it holds
			// and goes behind the next one (live, TVS1124 lined up and LOT775
			// went around).
			var first traffic.RunwayUser
			then, thenTail := math.Inf(1), ""
			for _, u := range list {
				switch {
				case u.Callsign == b.arrival:
					first = u
				case u.Phase == traffic.RunwayFinal && u.LandsIn().Seconds() < then:
					then, thenTail = u.LandsIn().Seconds(), u.Callsign
				}
			}
			if first.Callsign == "" {
				first.Wake = traffic.WakeFor("A320")
			}
			it.mu.Lock()
			model := it.view.Model
			it.mu.Unlock()
			us, in := traffic.RunwayUser{Wake: traffic.WakeFor(model)}, time.Duration(then*float64(time.Second))
			room := rc.BehindRoom(first, in, us)
			if b.departing {
				room = rc.LineUpRoom(in, us)
			}
			if !math.IsInf(then, 1) && !room {
				delete(t.behind, dep)
				delete(t.given, dep+" lineup")
				noRoom = append(noRoom, dep)
				noRoomFor[dep] = thenTail
				if t.heldFor == nil {
					t.heldFor = map[string]string{}
				}
				t.heldFor[dep] = b.arrival
				continue
			}
		}
		if passed {
			delete(t.behind, dep)
			due = append(due, dep)
			crossing[dep] = b.cross
			if !b.cross && !b.departing {
				if t.behindPassed == nil {
					t.behindPassed = map[string]string{}
				}
				t.behindPassed[dep] = b.arrival
			}
		}
	}
	t.mu.Unlock()
	for _, dep := range noRoom {
		// Its line-up behind taken back by the tower, for the arrival after
		// (#107): it waits on that one, not on the player, as a clearance
		// held (game.go). Before, nothing named it, and the player was
		// charged a wait every 30 s for the line-up the tower had taken
		// back (VECTOR.PRO #134, TNCM: WIA957 told "hold position" for
		// JBU1371, -1 every 30 s till given it again).
		it := ours[dep]
		it.mu.Lock()
		it.departHeld, it.view.DepartHeld = noRoomFor[dep], noRoomFor[dep]
		it.mu.Unlock()
		it.say(traffic.HoldPosition(dep))
		t.cc.log.printf("%-6s holds: no time to line up and go before the next arrival", dep)
	}
	for _, dep := range due {
		it := ours[dep]
		if crossing[dep] {
			t.cc.log.printf("%-6s crossing behind the landing traffic", dep)
			if err := t.cc.do(func() error {
				if it.dep != nil {
					it.dep.ClearToCross()
				} else if it.arr != nil {
					it.arr.ClearToCross()
				}
				return nil
			}); err != nil {
				t.cc.log.printf("%-6s crossing refused: %v", dep, err)
			}
			continue
		}
		t.cc.log.printf("%-6s lining up behind the traffic", dep)
		if err := t.cc.do(func() error { t.clearLineUp(it); return nil }); err != nil {
			t.cc.log.printf("%-6s line-up refused: %v", dep, err)
		}
	}
}

// conditionalLineUpMaxKts: a departure on its roll this fast or faster is
// off before the one behind lines up; that one is told to line up, with
// no "behind the departing …".
const conditionalLineUpMaxKts = 80.0

// lineUpBehindDepartingSaid is the line-up behind one of ours on its roll
// (dep, said as traffic; kts its speed, rolling false when it is no longer
// on its roll): conditional early in the roll, plain late in it (the user,
// live: "behind the departing Boeing 737, line up and wait" with the 737
// about to lift off). Plain too where dep is down the runway past cs's way
// in (ahead, RunwayClearances.LineUpAhead): it never passes in front of cs
// (Doc 4444 12.2.7).
func lineUpBehindDepartingSaid(cs, dep, runway string, kts float64, rolling, ahead bool) traffic.Transmission {
	if !rolling || kts >= conditionalLineUpMaxKts || ahead {
		return traffic.ClearedLineUp(cs, runway)
	}
	return traffic.ClearedLineUpBehindDeparting(cs, dep, runway)
}

// apply gives the clearances (once each) and logs who waits for what;
// rolling is the speed of each of ours on its take-off roll.
func (t *towers) apply(icao, rwy string, c traffic.RunwayClearances, ours map[string]*controlled, rolling map[string]float64) {
	give := func(tail, action string, said traffic.Transmission, f func(it *controlled) error) {
		it := ours[tail]
		if it == nil || it.gates.Load() {
			return
		}
		said = it.rushed(said)
		t.mu.Lock()
		if t.grantAt == nil {
			t.grantAt = map[string]time.Time{}
		}
		t.grantAt[tail+" "+action] = t.cc.clock.Now()
		done := t.given[tail+" "+action]
		_, behind := t.behind[tail]
		t.mu.Unlock()
		if done {
			return
		}
		// Told to line up behind a landing aircraft: no other line-up or
		// take-off until it has passed (lineUpBehind) — live, EZY866 was
		// cleared for take-off 14 s after its conditional line-up.
		if behind && (action == "takeoff" || action == "lineup") {
			return
		}
		// Past its holding point without a clearance (violations_ai.go):
		// stopped first, cleared after.
		if action != "land" && action != "goaround" && t.cc.incursionOpen(tail) {
			return
		}
		t.mu.Lock()
		t.given[tail+" "+action] = true
		if action == "takeoff" || action == "lineupbehind" {
			t.given[tail+" lineup"] = true // no "line up and wait" after it
		}
		t.mu.Unlock()
		// Nobody to say it at a field without a tower (#1596): the landing
		// is the crew's own, its final call on the advisory frequency said
		// now. Not a grant waiting its turn on a tower's agenda: one older
		// than grantFresh by then (ticks four simulated seconds apart at
		// rate 4) was dropped every time, and the crew went around for no
		// landing clearance until the flight was cancelled.
		if action == "land" {
			if _, nobody := t.cc.uncontrolled(it.ICAO); nobody {
				it.mu.Lock()
				it.spoken["land"] = true
				it.mu.Unlock()
				it.say(said)
				it.actAfterReadback(traffic.PosTower, "tower: land", func() error { return f(it) })
				return
			}
		}
		// On the tower's agenda, most urgent first: a go-around, then a
		// landing, then the rest. Still granted when its turn comes, or
		// dropped (to be given again when granted again).
		prio := prioRunway
		switch action {
		case "goaround":
			prio = prioUrgent
		case "land":
			prio = prioLanding
		}
		key := tail + " " + action
		still := func() bool {
			if action == "goaround" {
				// While still in the air on its final: not once landed (live,
				// WZZ181 told to go around 52 s after its touchdown, the call
				// late behind a runway change's).
				if it.arr == nil {
					return true
				}
				s := it.arr.State()
				return s == traffic.ArrivalApproaching || s == traffic.ArrivalLanding
			}
			if action != "land" && t.cc.incursionOpen(tail) {
				return false // past its holding point: stopped first (violations_ai.go)
			}
			t.mu.Lock()
			at := t.grantAt[key]
			t.mu.Unlock()
			return !it.gates.Load() && t.cc.clock.Now().Sub(at) <= grantFreshAt(t.cc.clock.Rate())
		}
		dropped := func() {
			t.mu.Lock()
			delete(t.given, key)
			if action == "takeoff" || action == "lineupbehind" {
				delete(t.given, tail+" lineup")
			}
			t.mu.Unlock()
			t.cc.log.printf("%-6s tower: %s no longer granted when its turn came", tail, action)
		}
		it.callIf(traffic.PosTower, prio, still, dropped, func() {
			// Said here: the state change it causes is not logged again.
			spoken := []string{strings.Fields(action)[0]}
			if action == "takeoff" || action == "lineupbehind" {
				spoken = append(spoken, "lineup") // line up and take off in one; or said with its condition
			}
			it.mu.Lock()
			for _, k := range spoken {
				it.spoken[k] = true
			}
			it.mu.Unlock()
			// Said first; the crew acts once it has read it back (#462). A
			// go-around at once, on "go around" (live, AFR765 and OKQAK
			// flew 12–16 s on down their final until the readback ended).
			it.say(said)
			if action == "goaround" {
				p := it.cc.pending
				p.later(it.cc.clock.Now().Add(crewActDelay+p.jitter(crewActJitter)), func() {
					if err := it.cc.do(func() error { return f(it) }); err != nil {
						it.cc.log.printf("%-6s tower: goaround refused: %v", it.Tail, err)
					}
				})
				return
			}
			it.actAfterReadback(traffic.PosTower, "tower: "+action, func() error {
				err := f(it)
				if err != nil {
					// Refused: not granted any more, to be given again, nor
					// one cleared to line up that every other holding point
					// waits behind (LineUpCleared).
					t.cc.pending.later(t.cc.clock.Now(), func() {
						t.mu.Lock()
						delete(t.given, key)
						if action == "takeoff" || action == "lineupbehind" {
							delete(t.given, tail+" lineup")
						}
						t.mu.Unlock()
					})
				}
				return err
			})
		})
	}
	takeoff := map[string]bool{}
	for _, cs := range c.Takeoff {
		takeoff[cs] = true
	}
	end := func(tail string) string {
		if it := ours[tail]; it != nil {
			it.mu.Lock()
			defer it.mu.Unlock()
			return it.view.Runway
		}
		return rwy
	}
	// From an intersection: said with the runway ("runway 24 at B").
	entry := func(tail string) string {
		if it := ours[tail]; it != nil {
			it.mu.Lock()
			defer it.mu.Unlock()
			return it.view.Entry
		}
		return ""
	}
	// No entry at the threshold, no intersection given: it backtracks
	// first, lined up before its take-off clearance (never a rolling one).
	backtracks := func(tail string) bool {
		it := ours[tail]
		if it == nil || it.dep == nil || it.graph == nil || entry(tail) != "" {
			return false
		}
		return !it.graph.ThresholdEntry(end(tail))
	}
	// Lined up at the end of its backtrack, turned for the take-off.
	linedUp := func(tail string) bool {
		it := ours[tail]
		if it == nil {
			return false
		}
		it.mu.Lock()
		defer it.mu.Unlock()
		return it.view.State == "lined up"
	}
	// Traffic close behind on final: "no delay, traffic on 5 mile final".
	takeoffSaid := func(cs string) traffic.Transmission {
		if nm, ok := c.NoDelay[cs]; ok {
			return traffic.AtEntry(traffic.ClearedTakeoffNoDelay(cs, end(cs), t.cc.windSaid(icao), nm), entry(cs))
		}
		return traffic.AtEntry(traffic.ClearedTakeoff(cs, end(cs), t.cc.windSaid(icao)), entry(cs))
	}
	for _, cs := range c.LineUp {
		if takeoff[cs] && !backtracks(cs) {
			give(cs, "takeoff", takeoffSaid(cs), func(it *controlled) error {
				t.clearLineUp(it)
				return it.dep.ClearForTakeoff()
			})
			continue
		}
		give(cs, "lineup", traffic.Backtracked(traffic.AtEntry(traffic.ClearedLineUp(cs, end(cs)), entry(cs)), backtracks(cs)), func(it *controlled) error { t.clearLineUp(it); return nil })
	}
	// Waiting only for the next arrival: line up behind it once it has
	// passed (#509).
	for cs, arr := range c.LineUpBehind {
		if ours[cs] == nil || ours[cs].gates.Load() {
			continue
		}
		t.mu.Lock()
		cleared := t.given[cs+" takeoff"]
		t.mu.Unlock()
		if cleared {
			continue // cleared for take-off already: no condition after it
		}
		arr := arr
		give(cs, "lineupbehind", traffic.ClearedLineUpBehind(cs, t.arrivalSaid(arr), end(cs)), func(it *controlled) error {
			t.clearBehind(it, arr, icao, rwy)
			return nil
		})
	}
	// Busy: behind ours on its take-off roll, lined up as it rolls.
	for cs, dep := range c.LineUpBehindDeparting {
		if ours[cs] == nil || ours[cs].gates.Load() {
			continue
		}
		dep := dep
		kts, ok := rolling[dep]
		give(cs, "lineupbehind", lineUpBehindDepartingSaid(cs, t.arrivalSaid(dep), end(cs), kts, ok, c.LineUpAhead[cs]), func(it *controlled) error {
			t.mu.Lock()
			t.behind[it.Tail] = behindClearance{arrival: dep, icao: icao, rwy: rwy, departing: true}
			t.given[it.Tail+" lineup"] = true
			t.mu.Unlock()
			return nil
		})
	}
	for _, cs := range c.Takeoff {
		// One that backtracks is told to enter and backtrack first and
		// cleared for take-off only once lined up at the end (live, LOWI:
		// AUA907 cleared for take-off at the holding point, told to
		// backtrack 11 s later).
		if backtracks(cs) && !linedUp(cs) {
			give(cs, "lineup", traffic.Backtracked(traffic.AtEntry(traffic.ClearedLineUp(cs, end(cs)), entry(cs)), true), func(it *controlled) error { t.clearLineUp(it); return nil })
			continue
		}
		give(cs, "takeoff", takeoffSaid(cs), func(it *controlled) error { return it.dep.ClearForTakeoff() })
	}
	// Cleared for take-off but not rolling yet, and someone else on the
	// runway: the clearance is cancelled; it is cleared again once free (Doc
	// 4444 12.3.4.11 c). Not for an arrival closing in: lining up, the
	// departure is on the runway either way, and stopped there it sends the
	// arrival around (live, WZZ1387 behind DLH1233 at 2.9 NM).
	for cs, why := range c.Waiting {
		it := ours[cs]
		if it == nil || it.dep == nil || it.gates.Load() || !cancelTakeoffFor(why) {
			continue
		}
		it.mu.Lock()
		state := it.view.State
		it.mu.Unlock()
		t.mu.Lock()
		cleared := t.given[cs+" takeoff"]
		if cleared && (state == "lining up" || state == "lined up") {
			delete(t.given, cs+" takeoff")
		}
		t.mu.Unlock()
		if !cleared || state != "lining up" && state != "lined up" {
			continue
		}
		// Never a reject (#1685): the view said lining up or lined up, but
		// the roll may have begun since. Rolling, the clearance stands and
		// nothing is said.
		if err := t.cc.do(func() error { return it.dep.CancelTakeoffClearance() }); err != nil {
			t.mu.Lock()
			t.given[cs+" takeoff"] = true
			t.mu.Unlock()
			t.cc.log.printf("%-6s cancel take-off not made: %v", cs, err)
			continue
		}
		it.say(traffic.CancelTakeoff(cs))
		t.cc.log.printf("%-6s take-off clearance cancelled — %s", cs, why)
	}
	// The next arrival, the runway free: cleared to land (#462); on the
	// landing roll it is told to call ground when vacated.
	for _, cs := range c.Land {
		said := traffic.ClearedToLand(cs, end(cs), t.cc.windSaid(icao))
		if it := ours[cs]; it != nil {
			said = traffic.LandingAhead(said, it.landAhead())
		}
		// A VFR arrival with touch-and-goes left: cleared touch and go (#569).
		if it := ours[cs]; it != nil && it.arr != nil && it.arr.TouchAndGosLeft() > 0 {
			said = traffic.ClearedTouchAndGo(cs, end(cs))
			if it.stopAndGo {
				said = traffic.ClearedStopAndGo(cs, end(cs))
			}
		}
		give(cs, "land", said, func(it *controlled) error {
			it.wakeCaution() // the traffic ahead now (#1307)
			return nil
		})
	}
	// Waiting only for the next arrival at a crossing: across behind it,
	// once it is off the runway. Given once; the plain crossing is then
	// taken as given.
	for cs, arr := range c.CrossBehind {
		if ours[cs] == nil || ours[cs].gates.Load() {
			continue
		}
		arr := arr
		give(cs, "cross "+rwy, traffic.ClearedCrossBehind(cs, t.arrivalSaid(arr), oneDesignator(rwy)), func(it *controlled) error {
			t.mu.Lock()
			t.behind[it.Tail] = behindClearance{arrival: arr, icao: icao, rwy: rwy, cross: true}
			t.mu.Unlock()
			return nil
		})
	}
	for _, cs := range c.Cross {
		// A crossing is cleared once per holding point: forget it once done.
		give(cs, "cross "+rwy, traffic.ClearedCross(cs, oneDesignator(rwy)), func(it *controlled) error {
			if it.dep != nil {
				it.dep.ClearToCross()
			} else {
				it.arr.ClearToCross()
			}
			return nil
		})
	}
	for _, cs := range c.GoAround {
		why := c.Waiting[cs]
		if ours[cs] == nil {
			continue
		}
		give(cs, "goaround", ours[cs].goAround(why), func(it *controlled) error {
			// The reason with the call sign: said as "traffic on the runway".
			t.cc.log.printf("%-6s tower %s: go around — %s", it.Tail, rwy, why)
			if it.arr == nil {
				return nil
			}
			if err := t.cc.goAround(it); err != nil {
				return err
			}
			t.forgetLanding(cs) // the next approach is cleared again (#486)
			if t.cc.rejoin != nil {
				t.cc.rejoin(icao, cs)
			}
			return nil
		})
	}
	// Who waits, and why: logged when it changes.
	names := make([]string, 0, len(c.Waiting))
	for cs := range c.Waiting {
		names = append(names, cs)
	}
	sort.Strings(names)
	for _, cs := range names {
		why := c.Waiting[cs]
		kind := waitKind(why) // "1m20s behind QTR1" counting down is the same wait
		t.mu.Lock()
		changed := t.waiting[cs] != kind
		t.waiting[cs] = kind
		t.mu.Unlock()
		if changed && ours[cs] != nil && !ours[cs].gates.Load() && !slices.Contains(c.GoAround, cs) {
			t.cc.log.printf("%-6s tower %s: waits — %s", cs, rwy, why)
		}
	}
}

// showTowerHeld shows on ControlView.DepartHeld what the AI's tower holds
// each of ours lined up on the runway of list for, not cleared for
// take-off (c.Waiting); cleared, rolling or the player's, nothing. Before,
// one held lined up said nothing (VECTOR.PRO #132 c: LROP AFR107 lined up
// on 26R, "waits — DLH1988 / THY1346 / TVS1103 on its way in" in the log
// only). A hold of the player's clearance or of its crew (departHeld,
// lineUpHeld) is shown first.
func (t *towers) showTowerHeld(list []traffic.RunwayUser, c traffic.RunwayClearances, ours map[string]*controlled) {
	for _, u := range list {
		it := ours[u.Callsign]
		if it == nil || it.dep == nil || u.Arrival || u.Crossing {
			continue
		}
		held := ""
		if u.Phase == traffic.RunwayLinedUp && !u.LiningUp && !it.gates.Load() && !t.givenTakeoff(u.Callsign) {
			held = c.Waiting[u.Callsign]
		}
		it.mu.Lock()
		was := it.towerHeld
		it.towerHeld = held
		if was != held && it.departHeld == "" && it.lineUpHeld == "" {
			it.view.DepartHeld = held
		}
		it.mu.Unlock()
	}
}

// grantFresh: a clearance the runway controller granted no longer ago than
// this (it decides every second) is still granted.
const grantFresh = 2500 * time.Millisecond

// grantFreshAt is grantFresh at sim rate rate: the controller decides every
// real second, rate simulated seconds apart, so a grant stays fresh as many
// of its rounds at any rate (#1596: at 4 every landing clearance was older
// than grantFresh when its turn came, dropped, and the arrival went around
// until cancelled). Slower than real time: grantFresh.
func grantFreshAt(rate float64) time.Duration {
	if rate <= 1 {
		return grantFresh
	}
	return time.Duration(float64(grantFresh) * rate)
}

// waitKind is a wait reason without its numbers: the same wait while its
// time or distance counts down.
func waitKind(why string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' || r == '.' {
			return -1
		}
		return r
	}, why)
}

// departureCleared: tail is cleared to line up or take off.
func (t *towers) departureCleared(tail string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.given[tail+" lineup"] || t.given[tail+" takeoff"] || t.given[tail+" lineupbehind"]
}

// departuresAhead is how many departures hold short of, or are lined up on,
// runway end at icao, tail aside: those to depart before it.
func (t *towers) departuresAhead(icao, end, tail string) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := 0
	for k, list := range t.last {
		i, rwy, _ := strings.Cut(k, " ")
		if i != icao || !slices.Contains(strings.Split(rwy, "/"), end) {
			continue
		}
		for _, u := range list {
			if u.departure && u.Callsign != tail && (u.Phase == "holding short" || u.Phase == "lined up") {
				n++
			}
		}
	}
	return n
}

// departureOrders are icao's runways' departure orders as last decided,
// by runway name ("06/24").
func (t *towers) departureOrders(icao string) map[string][]traffic.DepartureSlot {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := map[string][]traffic.DepartureSlot{}
	for k, list := range t.deps {
		if i, rwy, _ := strings.Cut(k, " "); i == icao && len(list) > 0 {
			out[rwy] = slices.Clone(list)
		}
	}
	return out
}

// landCleared: tail is cleared to land.
func (t *towers) landCleared(tail string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.given[tail+" land"]
}

// runwayBusy is who other than tail is on the runway of icao's end rwy in
// the way of a landing at the tower's last look
// (traffic.RunwayUser.InWayOfLanding: not our departure on its roll); ""
// nobody. A player's "cleared to land" waits for it (#1680).
func (t *towers) runwayBusy(icao, rwy, tail string) string {
	g, err := t.cc.graph(icao)
	if err != nil {
		return ""
	}
	r, ok := runwayOf(g.Layout, rwy)
	if !ok {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, u := range t.users[icao+" "+r.Name()] {
		if u.Callsign != tail && u.InWayOfLanding() {
			return u.Callsign
		}
	}
	return ""
}

// lineUpArrivalNM: no line-up or take-off with an arrival cleared to land
// this close to the threshold (#1688).
const lineUpArrivalNM = 2.0

// arrivalLanding is the arrival cleared to land on icao's runway of end
// rwy within lineUpArrivalNM of its threshold at the tower's last look,
// by the tower or the player; then anyone on the runway in the way of the
// line-up or take-off (inWayOfDeparture); for a line-up, then one of ours
// cleared onto it before tail and about to enter (#118). "" none (#1688).
func (t *towers) arrivalLanding(icao, rwy, tail string, takeoff bool) string {
	g, err := t.cc.graph(icao)
	if err != nil {
		return ""
	}
	r, ok := runwayOf(g.Layout, rwy)
	if !ok {
		return ""
	}
	t.mu.Lock()
	list := slices.Clone(t.users[icao+" "+r.Name()])
	t.mu.Unlock()
	// Entering to backtrack to its threshold, it is on the landing path the
	// whole way: held with an arrival established within the tower's landing
	// clearance window, cleared to land yet or not (#1680).
	meBack, entering := false, false
	if it := t.cc.byTail(tail); it != nil && it.dep != nil {
		meBack = it.dep.Backtracks()
		it.mu.Lock()
		st := it.view.State
		it.mu.Unlock()
		entering = st == traffic.TaxiHoldingShort.String() || st == traffic.TaxiTaxiing.String()
	}
	if who := t.runwayInWay(list, tail, takeoff, meBack, entering); who != "" || !entering {
		return who
	}
	// Not on it yet: not ahead of another of ours cleared before it and about
	// to enter (VECTOR.PRO #118: EZY1391 and KLM276 told to line up 1.3 s
	// apart, the first still holding short; both lined up).
	items := t.cc.itemsAt(icao)
	cands := t.lineUpCands(items, g.Layout)
	for _, c := range cands {
		if c.it.Tail != tail && c.rwy == r.Name() && !c.at.IsZero() && c.near && c.held == "" {
			return c.it.Tail
		}
	}
	return enteringNow(items, g.Layout, r.Name(), tail)
}

// enteringNow is one of ours in items other than tail lining up or lined
// up on runway rwy (by name) now, by its own state rather than the
// towers' last look; "" none. Between two looks one that has just begun
// to line up is neither holding short any more (lineUpCands) nor on the
// runway yet in the users last seen: a line-up given then was taken onto
// the runway it entered (VECTOR.PRO #132 d: LKPR 24, BAW503 lining up,
// WZZ703 cleared 2 s later and lined up beside it; -100 for the
// incursion 19 times).
// Or one cleared onto it still taxiing there or at its holding point: the
// runway is its from the clearance on (#1762 e: TFFJ, a second departure
// lined up while the first, cleared to line up and take off, was still
// taxiing onto it; -100 for the incursion). Two cleared so: the one at
// its holding point first, then the one cleared first (clearedFirst),
// never each held for the other (VECTOR.PRO #118).
func enteringNow(items []*controlled, l *airport.Layout, rwy, tail string) string {
	var me *controlled
	for _, it := range items {
		if it.Tail == tail {
			me = it
		}
	}
	for _, it := range items {
		if it.dep == nil || it.Tail == tail {
			continue
		}
		it.mu.Lock()
		v := it.view
		it.mu.Unlock()
		on := v.State == traffic.TaxiLiningUp.String() || v.State == traffic.TaxiLinedUp.String()
		// Coming onto it: cleared at its holding point, or taxiing there on
		// a take-off clearance (a rolling take-off). One taxiing on a line-up
		// stops at its holding point: one ahead of it there goes first
		// (VECTOR.PRO #118, TestLineUpPairOneAtATime).
		coming := v.State == traffic.TaxiHoldingShort.String() && clearedOnto(it) ||
			v.State == traffic.TaxiTaxiing.String() && it.dep.Cleared("takeoff")
		if v.Done || !on && !(coming && !clearedFirst(me, it)) {
			continue
		}
		if own, ok := runwayOf(l, v.Runway); ok && own.Name() == rwy {
			return it.Tail
		}
	}
	return ""
}

// clearedOnto: departure it is cleared to line up or take off.
func clearedOnto(it *controlled) bool {
	return it.dep != nil && (it.dep.Cleared("takeoff") || it.dep.Cleared("lineup"))
}

// clearedFirst: me, cleared too, goes before o, both cleared onto the
// runway and not on it yet: me at its holding point and o still taxiing,
// or both at the same stage and me cleared first (no time known: first).
func clearedFirst(me, o *controlled) bool {
	if me == nil || !clearedOnto(me) {
		return false
	}
	me.mu.Lock()
	ms := me.view.State
	me.mu.Unlock()
	o.mu.Lock()
	os := o.view.State
	o.mu.Unlock()
	hs := traffic.TaxiHoldingShort.String()
	if (ms == hs) != (os == hs) {
		return ms == hs
	}
	mt, ot := me.dep.LineUpClearedAt(), o.dep.LineUpClearedAt()
	switch {
	case mt.Equal(ot):
		return me.Tail < o.Tail
	case mt.IsZero() || ot.IsZero():
		return mt.IsZero()
	}
	return mt.Before(ot)
}

// runwayInWay is who in list (a runway's users) is in the way of tail's
// line-up or (takeoff) take-off: an arrival cleared to land close in (or,
// entering to backtrack, established within the landing clearance's
// window), then anyone on the runway in its way (inWayOfDeparture).
func (t *towers) runwayInWay(list []traffic.RunwayUser, tail string, takeoff, meBack, entering bool) string {
	t.mu.Lock()
	given := map[string]bool{}
	for _, u := range list {
		given[u.Callsign] = t.given[u.Callsign+" land"]
	}
	t.mu.Unlock()
	nm, back := lineUpArrivalNM, false
	if meBack && entering {
		nm, back = traffic.DefaultClearToLandNM, true
	}
	for _, u := range list {
		if u.Callsign == tail {
			continue
		}
		if takeoff && u.Arrival && u.OnRunway() {
			return u.Callsign
		}
		if !u.Arrival || u.Phase != traffic.RunwayFinal || u.DistanceNM >= nm {
			continue
		}
		if back && u.Established {
			return u.Callsign
		}
		cleared := given[u.Callsign]
		if it := t.cc.byTail(u.Callsign); !cleared && it != nil {
			it.mu.Lock()
			cleared = it.landCleared
			it.mu.Unlock()
		}
		if cleared {
			return u.Callsign
		}
	}
	return inWayOfDeparture(list, tail, takeoff, meBack, func(cs string) bool {
		it := t.cc.byTail(cs)
		return it != nil && it.dep != nil && it.dep.Backtracks()
	}, t.clearedFirst)
}

// clearedFirst reports whether departure a of ours was cleared to line up
// before b (the call sign breaks a tie): of two lined up abreast, a goes
// first (#118).
func (t *towers) clearedFirst(a, b string) bool {
	at := func(cs string) time.Time {
		if it := t.cc.byTail(cs); it != nil && it.dep != nil {
			return it.dep.LineUpClearedAt()
		}
		return time.Time{}
	}
	ta, tb := at(a), at(b)
	switch {
	case ta.IsZero() != tb.IsZero():
		return !ta.IsZero()
	case !ta.Equal(tb):
		return ta.Before(tb)
	}
	return a < b
}

// inWayOfDeparture is who in list (the users of a runway) is on it in the
// way of tail's line-up or (takeoff) take-off, "" nobody (VECTOR.PRO
// #108: a second departure told to enter and backtrack on LOWI 26 while
// the first was lining up on it, 23 m apart; a line-up given 0.5 s after
// an arrival's touchdown). In the way: another departure lining up, lined
// up or backtracking; an arrival landing, rolling out or not yet off;
// traffic crossing; other traffic on it. A departure on its take-off roll
// is not, unless tail enters to backtrack towards it; for a take-off, one
// lined up behind tail on its runway end (a lower AlongM) is not either
// ("line up behind" is the conditional clearance for the one ahead), nor
// one lined up abreast of it (within behindMarginM) cleared after it
// (first, nil: none is): never two held for each other (#118: EZY1391 and
// KLM276 lined up 20 m apart, each take-off held for the other for good).
func inWayOfDeparture(list []traffic.RunwayUser, tail string, takeoff, backtracks bool, backtracking func(cs string) bool, first func(a, b string) bool) string {
	var me *traffic.RunwayUser
	for i := range list {
		if list[i].Callsign == tail {
			me = &list[i]
		}
	}
	for _, u := range list {
		if u.Callsign == tail {
			continue
		}
		switch u.Phase {
		case traffic.RunwayLinedUp:
			if takeoff && me != nil && me.Phase == traffic.RunwayLinedUp && !me.LiningUp && u.End == me.End && !backtracking(u.Callsign) {
				if u.AlongM+behindMarginM < me.AlongM {
					continue // behind it, waiting its turn
				}
				if first != nil && math.Abs(u.AlongM-me.AlongM) <= behindMarginM && first(tail, u.Callsign) {
					continue // abreast, cleared after it: it waits
				}
			}
			return u.Callsign
		case traffic.RunwayRolling:
			if u.Arrival || u.Crossing || u.Other || backtracks && !takeoff {
				return u.Callsign
			}
		}
	}
	return ""
}

// behindMarginM: a departure lined up this much nearer its threshold than
// another is behind it.
const behindMarginM = 60.0

// departureHeld holds the player's line-up or take-off clearance (action)
// of a departure, not given with an arrival cleared to land close in or
// (a take-off) one still on its runway: "hold position" (#1688). The AI
// never gives it for the player later (#1096). One rolling already, or
// gone, is not held: the clearance changes nothing there.
func (it *controlled) departureHeld(action string) bool {
	busy := ""
	it.mu.Lock()
	rwy, state := it.view.Runway, it.view.State
	it.mu.Unlock()
	rolling := state == traffic.TaxiDeparting.String() || state == traffic.TaxiComplete.String()
	if it.cc.arrivalLanding != nil && !rolling {
		busy = it.cc.arrivalLanding(it.ICAO, rwy, it.Tail, action == "takeoff")
	}
	// A take-off that could not be airborne ahead of the next arrival, or a
	// line-up that would leave it in that arrival's way, at its line-up
	// time now: not given, as not offered (VECTOR.PRO #134 a).
	if busy == "" && it.cc.departureArrival != nil && !rolling {
		busy = it.cc.departureArrival(it, action)
	}
	it.mu.Lock()
	it.departHeld, it.view.DepartHeld = busy, busy
	it.mu.Unlock()
	if busy != "" {
		it.cc.log.printf("%-6s %s: %s landing or on the runway, hold position", it.Tail, action, busy)
	}
	return busy != ""
}

// forgetLanding lets an arrival that went around be cleared to land on its
// next approach (#486).
func (t *towers) forgetLanding(tail string) {
	t.mu.Lock()
	delete(t.given, tail+" land")
	delete(t.given, tail+" crew") // the next approach judged afresh (#621)
	t.mu.Unlock()
}

// cancelTakeoffFor reports whether why (Decide's wait) cancels a take-off
// clearance given: someone on the runway only, never an arrival closing in.
func cancelTakeoffFor(why string) bool {
	// Or an arrival to the other end close in, cleared before it came: not
	// rolled toward it (live, RYR1626 cleared off 24, then "waits — CSA253
	// landing on 06" a second later, and rolled).
	return strings.Contains(why, "on the runway") || strings.Contains(why, "landing on")
}

// dropBehind lets the departures told to line up behind arrival (gone
// around) be cleared afresh: no longer waiting for it.
func (t *towers) dropBehind(arrival string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for dep, b := range t.behind {
		if b.arrival == arrival {
			delete(t.behind, dep)
			delete(t.given, dep+" lineupbehind")
			delete(t.given, dep+" lineup")
		}
	}
}

// forgetTail drops every clearance given to tail and its conditional
// line-up: a call sign spawned again starts afresh (a replayed scene).
func (t *towers) forgetTail(tail string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for k := range t.given {
		if strings.HasPrefix(k, tail+" ") {
			delete(t.given, k)
		}
	}
	for k := range t.grantAt {
		if strings.HasPrefix(k, tail+" ") {
			delete(t.grantAt, k) // #85: kept for good before
		}
	}
	delete(t.rtoJudged, tail)
	delete(t.behind, tail)
	delete(t.behindPassed, tail)
	delete(t.waiting, tail)
}

// leftRunways takes tail, gone, off every runway's users as last seen
// (users), so nobody is held for it before the next look (#122).
func (t *towers) leftRunways(tail string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for k, list := range t.users {
		t.users[k] = slices.DeleteFunc(slices.Clone(list), func(u traffic.RunwayUser) bool { return u.Callsign == tail })
	}
}

// crewGoAround marks tail's go-around given, its crew's own (#1681): the
// tower does not send it round again; false when one was given already.
func (t *towers) crewGoAround(tail string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.given[tail+" goaround"] {
		return false
	}
	t.given[tail+" goaround"] = true
	return true
}

// forgetGoAround lets an arrival be sent around again on its next approach.
func (t *towers) forgetGoAround(tail string) {
	t.mu.Lock()
	delete(t.given, tail+" goaround")
	t.mu.Unlock()
}

// forget lets a crossing be cleared again at the next holding point once
// the aircraft moves on.
func (t *towers) forget(tail string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for k := range t.given {
		if strings.HasPrefix(k, tail+" cross ") {
			delete(t.given, k)
		}
	}
}

func registerRunways(mux *http.ServeMux, st *state) {
	mux.HandleFunc("GET /api/runways", func(w http.ResponseWriter, r *http.Request) {
		st.mu.Lock()
		t := st.towers
		st.mu.Unlock()
		out := map[string][]runwayUserView{}
		if t != nil {
			icao := strings.ToUpper(r.URL.Query().Get("icao"))
			t.mu.Lock()
			for k, v := range t.last {
				if i, rwy, _ := strings.Cut(k, " "); i == icao {
					out[rwy] = v
				}
			}
			t.mu.Unlock()
		}
		writeJSON(w, out)
	})
}

// climbKts is a type's climb speed (TAS) for the departure interval and
// order: nav's performance data, else, for a business type there is none
// for, its published cruise speed at the climb-to-cruise ratio of the
// generic performance; 0 unknown.
func climbKts(model string) float64 {
	typ := traffic.ProfileFor(model).Type
	if p := nav.PerformanceFor(typ); p.Type != "" {
		return p.ClimbTASKts
	}
	g := nav.PerformanceFor("")
	for _, b := range traffic.BusinessTypes {
		if b.Type == typ && g.CruiseTASKts > 0 {
			return b.CruiseKts * g.ClimbTASKts / g.CruiseTASKts
		}
	}
	return 0
}

// onFinalNearNM, onFinalSectorDeg: an arrival within onFinalNearNM of the
// threshold, on the approach side within onFinalSectorDeg of the extended
// centreline and heading within onFinalSectorDeg of the runway, is on its
// final.
//
// Further out, to onFinalFarNM, one on the extended centreline (within
// onFinalFarCrossNM of it, heading within onFinalFarDeg of the runway) is
// too: measured along its route, TVS499 established on the localizer at
// 7.2 NM counted 8 and a take-off went with it too close (offline LKPR).
const (
	onFinalNearNM    = 4.0
	onFinalSectorDeg = 30.0

	onFinalFarNM      = 15.0
	onFinalFarCrossNM = 0.5
	onFinalFarDeg     = 20.0
)

// toLandingNM is how far p is from end's landing threshold (displaced or
// not), in NM: an arrival's distance to go.
func toLandingNM(p airport.LatLon, end airport.RunwayEnd) float64 {
	t := end.LandingThreshold()
	return calc.HaversineNM(p.Lat, p.Lon, t.Lat, t.Lon)
}

// onFinalLined: at p, heading hdg, dNM from end's landing threshold, the
// arrival is on end's final: close in (onFinalNear), or further out on the
// extended centreline.
func onFinalLined(p airport.LatLon, hdg, dNM float64, end airport.RunwayEnd) bool {
	if dNM <= onFinalNearNM {
		return onFinalNear(p, hdg, dNM, end)
	}
	if dNM > onFinalFarNM || math.Abs(headingDiff(end.Heading, hdg)) > onFinalFarDeg {
		return false
	}
	t := end.LandingThreshold()
	out := calc.BearingDegrees(t.Lat, t.Lon, p.Lat, p.Lon)
	if math.Abs(headingDiff(end.Heading+180, out)) > 90 {
		return false // past the threshold
	}
	bLat, bLon := calc.DisplaceByHeading(t.Lat, t.Lon, end.Heading+180, 1852)
	return math.Abs(calc.CrossTrackMeters(t.Lat, t.Lon, bLat, bLon, p.Lat, p.Lon)) <= onFinalFarCrossNM*1852
}

// onFinalNear: at p, heading hdg, dNM from end's landing threshold, the
// arrival is lined up on end's final close in.
func onFinalNear(p airport.LatLon, hdg, dNM float64, end airport.RunwayEnd) bool {
	if dNM > onFinalNearNM {
		return false
	}
	t := end.LandingThreshold()
	from := calc.BearingDegrees(t.Lat, t.Lon, p.Lat, p.Lon)
	return math.Abs(headingDiff(end.Heading+180, from)) <= onFinalSectorDeg && math.Abs(headingDiff(end.Heading, hdg)) <= onFinalSectorDeg
}

// behindDepartingKts: a departure lined up behind ours on its take-off
// roll from the full length lines up once that one rolls this fast (well
// away down the runway).
const behindDepartingKts = 40.0

// goAroundClearNM: an aircraft gone around keeps take-offs from its runway
// until this far past the threshold, or turned off the runway heading.
const goAroundClearNM = 6.0

// toThresholdNM is how far arrival it, airborne at pos heading hdg, still
// flies to end's landing threshold (its runway length m), as the towers
// count it: along the way it still flies, as the sequence counts it. In a
// straight line, an arrival passing near the field on its STAR or downwind
// "landed in 1m38s" eleven minutes early and held every departure (live,
// RYR1485, 2026-10-02). Lined up close in, it is on the final whatever its
// route says: a route round another circuit passes the runway twice, and
// measured along it OKUFC on a 1 NM final "landed" minutes later (live,
// OKQOL cleared for take-off in front of it). In its flare past the
// threshold: landing now, not minutes out along its route (live, TVS837
// cleared for take-off 2 s before OKZLK touched down, then cancelled).
func (it *controlled) toThresholdNM(pos airport.LatLon, hdg float64, end airport.RunwayEnd, length float64) float64 {
	thr := end.LandingThreshold()
	d := calc.HaversineNM(pos.Lat, pos.Lon, thr.Lat, thr.Lon)
	it.mu.Lock()
	route := it.approach
	it.mu.Unlock()
	switch {
	case overRunway(pos, hdg, end, length):
		d = 0
	case len(route) > 0 && !onFinalLined(pos, hdg, d, end):
		d = math.Max(d, traffic.DistanceToGo(pos, route, thr))
	}
	return d
}

// climbingOut reports whether an arrival at v is past its runway's
// threshold, ahead along it within goAroundClearNM and heading along it:
// climbing out after a go-around.
func climbingOut(l *airport.Layout, v ControlView) bool {
	_, end, ok := l.RunwayEnd(v.Runway)
	if !ok {
		return false
	}
	d := calc.HaversineNM(end.Threshold.Lat, end.Threshold.Lon, v.Position.Lat, v.Position.Lon)
	from := calc.BearingDegrees(end.Threshold.Lat, end.Threshold.Lon, v.Position.Lat, v.Position.Lon)
	return d < goAroundClearNM && math.Abs(headingDiff(end.Heading, from)) <= 20 && math.Abs(headingDiff(end.Heading, v.Heading)) <= 45
}

// overRunway: at p, heading hdg, an arrival is over end's runway (length
// m) past its threshold, heading along it: in its flare.
func overRunway(p airport.LatLon, hdg float64, end airport.RunwayEnd, length float64) bool {
	along := calc.HaversineMeters(end.Threshold.Lat, end.Threshold.Lon, p.Lat, p.Lon)
	if along > length {
		return false
	}
	from := calc.BearingDegrees(end.Threshold.Lat, end.Threshold.Lon, p.Lat, p.Lon)
	return along < 50 || math.Abs(headingDiff(end.Heading, from)) <= 10 && math.Abs(headingDiff(end.Heading, hdg)) <= onFinalSectorDeg
}

// crossAheadM: an aircraft taxiing this close to the holding point of a
// runway it crosses is in that runway's queue, cleared across before it
// stops when nothing is in the way.
const crossAheadM = 250.0

// crossingAhead names the runway (its name, "06/24") whose holding point
// for a crossing lies on route ahead of pos within crossAheadM — not own,
// the runway it taxis to; false none.
func crossingAhead(g *airport.Graph, own int, pos airport.LatLon, route []airport.LatLon, nodes []airport.NodeID) (string, bool) {
	if len(route) == 0 || len(nodes) != len(route) {
		return "", false
	}
	near, best := 0, math.Inf(1)
	for i, p := range route {
		if d := calc.HaversineMeters(pos.Lat, pos.Lon, p.Lat, p.Lon); d < best {
			near, best = i, d
		}
	}
	dist, at := 0.0, pos
	for i := near; i < len(route) && dist <= crossAheadM; i++ {
		dist += calc.HaversineMeters(at.Lat, at.Lon, route[i].Lat, route[i].Lon)
		at = route[i]
		if dist > crossAheadM {
			break
		}
		if hs := g.Nodes[nodes[i]].HoldShort; hs != nil && !hs.ILS && hs.Runway != own {
			if hs.Runway >= 0 && hs.Runway < len(g.Layout.Runways) {
				return g.Layout.Runways[hs.Runway].Name(), true
			}
		}
	}
	return "", false
}

// alongRunway is how far down runway end rwy from its threshold p lies (m,
// 0 at or before it).
func alongRunway(l *airport.Layout, rwy string, p airport.LatLon) float64 {
	_, end, ok := l.RunwayEnd(rwy)
	if !ok {
		return 0
	}
	d := calc.HaversineMeters(end.Threshold.Lat, end.Threshold.Lon, p.Lat, p.Lon)
	b := calc.BearingDegrees(end.Threshold.Lat, end.Threshold.Lon, p.Lat, p.Lon)
	return math.Max(0, d*math.Cos((b-end.Heading)*math.Pi/180))
}

// stillHeld is tails less the departures held for an arrival that is
// still on the final or rolling out (heldFor), said waiting in c.
func (t *towers) stillHeld(tails []string, list []traffic.RunwayUser, c *traffic.RunwayClearances) []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	var keep []string
	for _, tail := range tails {
		arr, held := t.heldFor[tail]
		busy := false
		for _, u := range list {
			if held && u.Callsign == arr && (u.Phase == traffic.RunwayFinal || u.Phase == traffic.RunwayRolling) {
				busy = true
			}
		}
		if busy {
			if c.Waiting == nil {
				c.Waiting = map[string]string{}
			}
			c.Waiting[tail] = arr + " landing"
			continue
		}
		delete(t.heldFor, tail)
		keep = append(keep, tail)
	}
	return keep
}
