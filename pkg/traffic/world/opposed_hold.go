package world

import (
	"math"
	"strings"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// Opposed stand holds (VECTOR.PRO #151). Where an arrival's only way in
// comes the other way along a departure's way out (wayInMeets "opposed",
// #148), ground keeps the two off that pavement together. v0.219.0 did it
// on the departure's side only: on its stand for every arrival due at its
// exit during its whole taxi out. At LROP stand 112 for 26R that is every
// arrival (its way in from 26R's exit is the reverse of the departure's
// K, E, M, S, N for 1.3 km), so a departure there needed a lull of about
// 15 minutes, and in a stream of arrivals stayed on its stand for good.
//
// Ground sequences opposite-direction taxi traffic both ways, as a ground
// controller does: of such arrivals, the departure waits on its stand only
// for those that let it go within opposedFirstMax of its first wait for
// one, or that can no longer be held short (taxiing in already, a player's,
// no place clear of its way out to hold at). For the rest it goes first
// (opposedFirst, kept once like departureFirst's pairFirst), and
// ground holds each of them at its exit, at the vacate stop clear of the
// runway and short of the junction (ArrivalPlan.VacateIndex), until the
// departure is past where their ways meet: the existing hold for a taxi
// clearance (SetHoldForClearance), told "hold short of" the taxiway it
// joins there, while the departure is on its way (not itself held). An
// arrival held heldShortMax for a departure not taxiing yet, or one that
// taxies in un-held, goes first after all and the departure waits for it.
//
// Where no such place exists, the departure is first sent the other way
// round (wayOutRound): at LROP 26R's one exit has its runway holding
// position (nodes 287/316) on the departure's way out from stand 112, and
// the vacate stop 61 m further on, inside the shared way, so no arrival
// can be held clear of both the runway and that way; K, E, G, C1, P, Q
// leaves N and S to the arrivals.

const (
	// opposedFirstMax: a departure waits on its stand for an arrival coming
	// the other way along its way out only while that lets it go within this
	// much of its first such wait (as long as a push is held for traffic
	// passing behind, pushPassMaxWait); later ones are held short for it.
	opposedFirstMax = pushPassMaxWait
	// heldShortMax: an arrival held at its exit this long for a departure
	// not taxiing yet is let go, the departure's order with it taken back
	// (it waits for it instead): held short for a departure, it never
	// stands there for good.
	heldShortMax = 4 * time.Minute
	// groundHeldOpposedWhat is an arrival's groundHeld while it is held at
	// its exit for a departure.
	groundHeldOpposedWhat = "opposite-direction traffic: "
	// heldShortSettle: an arrival held at its exit is let go once the
	// departure has been by this long (holdShortForDepartures).
	heldShortSettle = 5 * time.Second
)

// opposedWindowS is a departure's push and the first part of its taxi,
// seconds: pushStartS and pushLegM at taxi speed. An arrival at its exit
// within it, coming the other way along its way out, is waited for on the
// stand (#148), not held short (goesBeforeOpposed).
func opposedWindowS() float64 {
	return pushStartS + pushLegM/(traffic.TaxiSpeedKts*1852/3600)
}

// vacateStop is where arrival plan p stops clear of the runway (the vacate
// stop: VacateBackMeters short of route point VacateIndex) and its heading
// there; false none planned.
func vacateStop(p *traffic.ArrivalPlan) (airport.LatLon, float64, bool) {
	if p == nil || p.Route == nil || p.VacateIndex < 1 || p.VacateIndex >= len(p.Route.Points) {
		return airport.LatLon{}, 0, false
	}
	pts := p.Route.Points[:p.VacateIndex+1]
	back := p.VacateBackMeters
	for i := len(pts) - 1; i > 0; i-- {
		a, b := pts[i-1], pts[i]
		d := calc.HaversineMeters(a.Lat, a.Lon, b.Lat, b.Lon)
		if d < 0.5 {
			continue
		}
		hdg := calc.BearingDegrees(a.Lat, a.Lon, b.Lat, b.Lon)
		if back <= d {
			f := 1 - back/d
			return airport.LatLon{Lat: a.Lat + f*(b.Lat-a.Lat), Lon: a.Lon + f*(b.Lon-a.Lon)}, hdg, true
		}
		back -= d
	}
	return airport.LatLon{}, 0, false
}

// exitHoldable reports whether ground can hold arrival it at its exit for
// a departure whose way out is route r (half span half): one of ours under
// the AI's ground (not the player's), landing by an exit ahead (not
// backtracking: #1641 orders those), not taxiing yet, and standing at its
// vacate stop clear of that way out.
func (it *controlled) exitHoldable(r *airport.Route, half float64) bool {
	if it.arr == nil || r == nil || len(r.Points) < 2 || it.gates.Load() {
		return false
	}
	it.mu.Lock()
	manual, model := it.view.Manual, it.view.Model
	it.mu.Unlock()
	if manual {
		return false
	}
	st := it.arr.State()
	switch st {
	case traffic.ArrivalApproaching, traffic.ArrivalLanding, traffic.ArrivalRollout, traffic.ArrivalVacating, traffic.ArrivalAwaitingTaxi:
	default:
		return false
	}
	p := it.arr.Plan()
	if p == nil || p.Backtrack || p.EndTurn {
		return false
	}
	var place airport.Occupied
	if now, ok := it.placeNow(); ok && st == traffic.ArrivalAwaitingTaxi {
		place = now
	} else {
		pos, hdg, ok := vacateStop(p)
		if !ok {
			return false
		}
		place = traffic.StandingPlace(pos, hdg, traffic.MotionProfileFor(model))
	}
	return !meetsPlace(apronWay{sampledWay(r.Points), half}, place)
}

// goesBeforeOpposed reports whether departure it goes before arrival a,
// whose only way in comes the other way along its way out (route r, half
// span half), a letting it go let seconds from now: decided once
// (opposedFirst; false there: taken back by holdShortForDepartures, it
// waits for a). It waits for a while a can still let it go within
// opposedFirstMax of its first such wait, or while a cannot be held at its
// exit; else it goes first, and a is held at its exit for it
// (holdShortForDepartures).
func (it *controlled) goesBeforeOpposed(a *controlled, r *airport.Route, half, let float64) bool {
	it.mu.Lock()
	first, decided := it.opposedFirst[a]
	it.mu.Unlock()
	if decided && first && !a.exitHoldable(r, half) {
		// Its way out planned anew (an intersection, a reroute) now passes
		// where a stands or will stand at its exit: it waits for a after
		// all (holdShortForDepartures lets a go).
		it.setOpposedFirst(a, false)
		it.cc.log.printf("%-6s ground: %s's exit no longer clear of its way out: waits for it", it.Tail, a.Tail)
		return false
	}
	if decided {
		return first
	}
	if !a.exitHoldable(r, half) {
		return false
	}
	// Not one at its exit before the departure is through its push and
	// the first part of its taxi (opposedWindowS): it waits for that one,
	// whose exit may stand in its way out as it is cleared once pushed (an
	// intersection: XDEC, XDA1 held at A, XDD1 sent via A, D, nose to
	// nose).
	// Nor one whose way in also runs through its holding point: let in
	// once the departure is by their shared way, it would meet it standing
	// there (#134, TNCM H); it waits for that one as before.
	if way, before, ok := a.wayInAhead(); ok {
		if before < opposedWindowS() {
			return false
		}
		a.mu.Lock()
		ah := halfSpanOf(a.view.Model)
		a.mu.Unlock()
		hold := airport.Occupied{Points: []airport.LatLon{r.Points[len(r.Points)-1]}, HalfSpan: half}
		if meetsPlace(apronWay{way, ah}, hold) && a.onlyWayInPast(hold) {
			return false
		}
	}
	now := it.cc.clock.Now()
	it.mu.Lock()
	if it.opposedFrom.IsZero() {
		it.opposedFrom = now
	}
	left := opposedFirstMax - now.Sub(it.opposedFrom)
	it.mu.Unlock()
	if let <= left.Seconds() {
		return false
	}
	it.setOpposedFirst(a, true)
	it.cc.log.printf("%-6s ground: goes before %s, coming the other way along its way out: %s to hold short at its exit", it.Tail, a.Tail, a.Tail)
	return true
}

// setOpposedFirst records departure it's order with arrival a: first, it
// goes before a; else a before it, for good.
func (it *controlled) setOpposedFirst(a *controlled, first bool) {
	it.mu.Lock()
	defer it.mu.Unlock()
	if it.opposedFirst == nil {
		it.opposedFirst = map[*controlled]bool{}
	}
	it.opposedFirst[a] = first
}

// opposedOrder is the departure at a's airport that goes before arrival a
// (opposedFirst), and whether it is on its way: off its stand, or asking
// to go and held by ground for nothing (an arrival held for one held in
// turn waits for nothing: LROP, the playbot, LOT659 12 minutes at its exit
// for KLM1020, itself on its stand for KLM572, held at its exit for
// LOT1041); and whether its way out from where it is still comes the
// other way along a's way in (ahead). nil none.
func (cc *controlCenter) opposedOrder(a *controlled, items []*controlled) (d *controlled, going, ahead bool) {
	way, _, ok := a.wayInAhead()
	for _, o := range items {
		if o == a || o.dep == nil || o.ICAO != a.ICAO {
			continue
		}
		o.mu.Lock()
		first := o.opposedFirst[a]
		asking, why := o.request != "", o.view.GroundHeld
		o.mu.Unlock()
		if !first {
			continue
		}
		switch o.dep.State() {
		case traffic.TaxiAwaitingPushback, traffic.TaxiAwaitingTaxi:
			going = asking && !heldInTurn(why, items)
		case traffic.TaxiPushback, traffic.TaxiTaxiing:
			going = true
		default:
			continue // lined up, gone or cancelled: by
		}
		ahead = false
		if r := o.dep.Route(); ok && r != nil && len(r.Points) >= 2 {
			ahead = len(opposedStretch(o.wayFromHere(r.Points), way, backtrackOpposedM, true)) > 0
		}
		return o, going, ahead
	}
	return nil, false, false
}

// heldInTurn reports whether a departure's ground hold why waits for
// nothing soon: for an arrival or traffic held at its exit in turn
// (holdShortForDepartures), or for anything but traffic to pass (a ground
// stop, its jetway, the user's push). Held for traffic coming by, it goes
// once that is by: arrivals are held for it meanwhile, or each one that
// comes would hold it in turn.
func heldInTurn(why string, items []*controlled) bool {
	if why == "" {
		return false
	}
	var tail string
	switch {
	case strings.HasPrefix(why, "landing traffic to pass: "):
		tail = strings.TrimPrefix(why, "landing traffic to pass: ")
	case strings.HasPrefix(why, groundHeldPassingWhat):
		tail = strings.TrimPrefix(why, groundHeldPassingWhat)
	default:
		return true
	}
	for _, o := range items {
		if o.Tail != tail {
			continue
		}
		o.mu.Lock()
		held := o.heldShortFor != nil
		o.mu.Unlock()
		return held
	}
	return false
}

// holdShortForDepartures holds at its exit each arrival of ours that a
// departure goes before (goesBeforeOpposed), while that departure is on
// its way and still has their shared way ahead, and lets it taxi in once
// it is by (heldShortSettle). One that a departure goes before but that
// taxies in un-held (that departure was held for something else) goes
// first after all: the departure waits for it. And one held heldShortMax
// at its exit (from when it stands there) for a departure not taxiing yet
// goes first after all. Held only once landed: on its approach the order
// stands, and nothing is held or said yet. Every
// keepClearEvery (keepClear).
func (cc *controlCenter) holdShortForDepartures(items []*controlled) {
	now := cc.clock.Now()
	for _, a := range items {
		if a.arr == nil {
			continue
		}
		a.mu.Lock()
		held, from, said := a.heldShortFor, a.heldShortFrom, a.heldShortSaid
		a.mu.Unlock()
		if !opposedFresh(a, held, items) {
			continue
		}
		d, going, ahead := cc.opposedOrder(a, items)
		st := a.arr.State()
		onWay := st == traffic.ArrivalTaxiing || st == traffic.ArrivalParking || st == traffic.ArrivalParked || st == traffic.ArrivalHoldingShort
		// Down on the runway: not on its short final (ArrivalLanding), which
		// may still go around; its strip says nothing of a hold before.
		down := st == traffic.ArrivalRollout || st == traffic.ArrivalVacating || st == traffic.ArrivalAwaitingTaxi
		// Held from when it stands at its exit (heldShortMax).
		if held != nil && from.IsZero() && st == traffic.ArrivalAwaitingTaxi {
			from = now
			a.mu.Lock()
			a.heldShortFrom = now
			a.mu.Unlock()
		}
		if held == nil {
			switch {
			case d == nil || !ahead:
			case onWay:
				// On its way in, never held: it goes first.
				d.setOpposedFirst(a, false)
				cc.log.printf("%-6s ground: on its way in before %s, coming the other way: %s waits for it", a.Tail, d.Tail, d.Tail)
			case going && down:
				// Landed: its taxi clearance held from now (on its approach
				// the order stands, nothing is held or said yet).
				a.arr.SetHoldForClearance(true)
				a.mu.Lock()
				a.heldShortFor, a.heldShortFrom, a.heldShortSaid, a.heldShortClear = d, time.Time{}, false, time.Time{}
				a.view.GroundHeld = groundHeldOpposedWhat + d.Tail
				a.mu.Unlock()
				cc.log.printf("%-6s ground: held at its exit for %s, coming the other way along its way in", a.Tail, d.Tail)
			}
		} else {
			taxiing := held.dep.State() == traffic.TaxiTaxiing || held.dep.State() == traffic.TaxiPushback
			switch {
			case d != held || !ahead:
				// By for heldShortSettle: not let go and held again as the
				// departure's way is planned anew (TaxiVia) or the
				// arrival's is (its way off before touchdown).
				a.mu.Lock()
				clear := a.heldShortClear
				if clear.IsZero() {
					a.heldShortClear = now
				}
				a.mu.Unlock()
				if !clear.IsZero() && now.Sub(clear) >= heldShortSettle {
					cc.log.printf("%-6s ground: %s by, taxis in", a.Tail, held.Tail)
					cc.releaseHeldShort(a, said)
				}
			case a.standsInWayOf(held):
				// Held where the departure's way out (planned anew since: an
				// intersection given with its taxi) now passes: it taxis in
				// first, the two kept apart as they taxi (oncoming, #775).
				held.setOpposedFirst(a, false)
				cc.log.printf("%-6s ground: held at its exit in %s's way out: taxis in first", a.Tail, held.Tail)
				cc.releaseHeldShort(a, said)
			case !from.IsZero() && now.Sub(from) > heldShortMax && !taxiing:
				// Held long for one not on its way out yet: it goes first
				// after all.
				held.setOpposedFirst(a, false)
				cc.log.printf("%-6s ground: held %s at its exit for %s, not taxiing yet: taxis in first", a.Tail, now.Sub(from).Round(time.Second), held.Tail)
				cc.releaseHeldShort(a, said)
			default:
				a.mu.Lock()
				a.heldShortClear = time.Time{}
				a.mu.Unlock()
			}
		}
		// Stopped at its exit, with ground: told once why it waits.
		a.mu.Lock()
		held, said = a.heldShortFor, a.heldShortSaid
		a.mu.Unlock()
		if held != nil && !said && st == traffic.ArrivalAwaitingTaxi {
			twy := ""
			if p := a.arr.Plan(); p != nil && p.Route != nil && p.VacateIndex < len(p.Route.Edges) {
				twy = p.Route.Edges[p.VacateIndex].Name
			}
			a.mu.Lock()
			a.heldShortSaid = true
			a.mu.Unlock()
			if twy != "" {
				a.say(traffic.HoldShort(a.Tail, twy))
			} else {
				a.say(traffic.HoldPosition(a.Tail))
			}
		}
	}
}

// opposedFresh reports whether arrival a, the departure it is held for
// and each departure going before it answer their reads from a fresh
// snapshot of the actuator's: holdShortForDepartures runs on the
// director's loop, which never waits on the link (#1673). One not fresh
// leaves a as it is until the next keepClear.
func opposedFresh(a, held *controlled, items []*controlled) bool {
	if !snapshotFresh(a.arr) || (held != nil && !snapshotFresh(held.dep)) {
		return false
	}
	for _, o := range items {
		if o == a || o.dep == nil || o.ICAO != a.ICAO {
			continue
		}
		o.mu.Lock()
		first := o.opposedFirst[a]
		o.mu.Unlock()
		if first && !snapshotFresh(o.dep) {
			return false
		}
	}
	return true
}

// releaseHeldShort lets arrival a, held at its exit for a departure, taxi
// in: its taxi clearance on request again as it was spawned, and cleared
// now; said told it to continue.
func (cc *controlCenter) releaseHeldShort(a *controlled, said bool) {
	a.mu.Lock()
	a.heldShortFor, a.heldShortSaid, a.heldShortClear = nil, false, time.Time{}
	if strings.HasPrefix(a.view.GroundHeld, groundHeldOpposedWhat) {
		a.view.GroundHeld = ""
	}
	gated := a.gatedSpawn && a.gates.Load()
	a.mu.Unlock()
	a.arr.SetHoldForClearance(gated)
	if !gated {
		a.arr.ClearToTaxi()
		if said {
			a.say(traffic.ContinueTaxi(a.Tail))
		}
	}
}

// opposedLegLet is when a departure, pushing and taxiing onto its leg
// (passingFor), may be let go for an arrival coming the other way along
// it: the arrival off the leg pushLegMarginS before the departure is on
// it, seconds from now, never less than 0. fa: the arrival's way to the
// shared stretch, fb the departure's, ln its length, before the arrival's
// time to its exit, taxiMps the taxi speed.
func opposedLegLet(before, fa, fb, ln, taxiMps float64) float64 {
	return math.Max(0, before+(fa+ln)/taxiMps+pushLegMarginS-pushStartS-fb/taxiMps)
}

// wayOutDetourM: a way out planned round arrivals' ways in (wayOutRound)
// is at most this much longer than the one it replaces, and at most half
// as long again: as far as a taxiing aircraft is re-planned round an
// occupied taxiway (traffic's avoidDetourMeters, avoidDetourShare).
const (
	wayOutDetourM     = 500.0
	wayOutDetourShare = 0.5
)

// wayOutRound plans departure it's way out round met, the stretches of it
// along which arrivals it would wait for come the other way with no way
// round (holdPointArrivalMet), where a way out clear of them exists within
// wayOutDetourM: ground sends it the other way round (TaxiVia), and it no
// longer waits for them (VECTOR.PRO #151: LROP stand 112 for 26R, every
// arrival in from 26R's exit along N, S, M, E, while K, E, G, C1, P, Q
// leaves N and S to them for 322 m more). The first part of its way out
// (pushLegM), which it cannot leave, stays as it is: arrivals meeting it
// there still hold its push (passingFor). Once a request, on its stand.
func (it *controlled) wayOutRound(req string, met []airport.Occupied) bool {
	if it.dep == nil || it.graph == nil {
		return false
	}
	st := it.dep.State()
	if st != traffic.TaxiAwaitingPushback && !(st == traffic.TaxiAwaitingTaxi && it.dep.FacesOut()) {
		return false
	}
	it.mu.Lock()
	tried, stand, rwy, model, manual := it.wayOutTried == req, it.stand, it.view.Runway, it.view.Model, it.view.Manual
	it.wayOutTried = req
	it.mu.Unlock()
	if tried || manual || it.gates.Load() || stand < 0 || rwy == "" {
		return false
	}
	r := it.dep.Route()
	if r == nil || len(r.Points) < 2 {
		return false
	}
	leg := airport.Occupied{Points: sampledWay(firstMeters(r.Points, pushLegM)), HalfSpan: 0}
	var occ []airport.Occupied
	for _, m := range met {
		var pts []airport.LatLon
		for _, p := range m.Points {
			if !wayMeets([]airport.LatLon{p}, leg, m.HalfSpan+halfSpanOf(model), math.Inf(1)) {
				pts = append(pts, p)
			}
		}
		if len(pts) > 0 {
			occ = append(occ, airport.Occupied{Points: pts, HalfSpan: m.HalfSpan})
		}
	}
	if len(occ) == 0 {
		return false
	}
	half := halfSpanOf(model)
	alt, err := it.graph.RouteToRunwayEntry(stand, rwy, r.Entry, airport.RouteOptions{HalfSpan: half, Occupied: occ})
	if err != nil || alt == nil || alt.Occupied || alt.Tight || alt.Length > r.Length*(1+wayOutDetourShare) || alt.Length > r.Length+wayOutDetourM {
		return false
	}
	old := map[airport.NodeID]bool{}
	for _, n := range r.Nodes {
		old[n] = true
	}
	// Through the first and the last node of each run of the new way.
	var via []airport.NodeID
	for i, n := range alt.Nodes {
		if old[n] || i == 0 || i == len(alt.Nodes)-1 {
			continue
		}
		prevNew := i > 0 && !old[alt.Nodes[i-1]]
		nextNew := i+1 < len(alt.Nodes)-1 && !old[alt.Nodes[i+1]]
		if !prevNew || !nextNew {
			via = append(via, n)
		}
	}
	if len(via) == 0 {
		return false
	}
	if err := it.cc.do(func() error { return it.dep.TaxiVia(via) }); err != nil {
		it.cc.log.printf("%-6s ground: way out round the arrivals' way in not planned: %v", it.Tail, err)
		return false
	}
	it.mu.Lock()
	it.setRoute()
	it.mu.Unlock()
	it.cc.log.printf("%-6s ground: way out planned round %d arrivals' way in, %.0f m more: via %s", it.Tail, len(occ), alt.Length-r.Length, strings.Join(alt.SpokenTaxiways(-1), ", "))
	return true
}

// wayFromHere is way from where it is now, on the segment nearest it, to
// its end: what it still taxis. fromHere starts at the point before, the
// junction it has just passed still counted.
func (it *controlled) wayFromHere(way []airport.LatLon) []airport.LatLon {
	it.mu.Lock()
	pos := it.view.Position
	it.mu.Unlock()
	if len(way) < 2 || pos == (airport.LatLon{}) {
		return way
	}
	best, at, seg := math.Inf(1), way[0], 0
	for i := 1; i < len(way); i++ {
		a, b := way[i-1], way[i]
		// Nearest point of a-b to pos, flat around a.
		k := math.Cos(a.Lat * math.Pi / 180)
		bx, by := (b.Lon-a.Lon)*k, b.Lat-a.Lat
		px, py := (pos.Lon-a.Lon)*k, pos.Lat-a.Lat
		f := 0.0
		if l2 := bx*bx + by*by; l2 > 0 {
			f = math.Max(0, math.Min(1, (px*bx+py*by)/l2))
		}
		q := airport.LatLon{Lat: a.Lat + f*(b.Lat-a.Lat), Lon: a.Lon + f*(b.Lon-a.Lon)}
		if d := calc.HaversineMeters(pos.Lat, pos.Lon, q.Lat, q.Lon); d < best {
			best, at, seg = d, q, i
		}
	}
	return append([]airport.LatLon{at}, way[seg:]...)
}

// standsInWayOf reports whether arrival a, held at its exit, stands where
// departure d's way out from where it is passes.
func (a *controlled) standsInWayOf(d *controlled) bool {
	if a.arr.State() != traffic.ArrivalAwaitingTaxi {
		return false
	}
	place, ok := a.placeNow()
	r := d.dep.Route()
	if !ok || r == nil || len(r.Points) < 2 {
		return false
	}
	d.mu.Lock()
	half := halfSpanOf(d.view.Model)
	d.mu.Unlock()
	return meetsPlace(apronWay{sampledWay(d.wayFromHere(r.Points)), half}, place)
}
