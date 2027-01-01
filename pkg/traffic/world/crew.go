package world

import (
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// The crew decides on its own (#621): our arrivals on final go around
// without being told when the landing clearance has not come by their
// decision point, and very rarely (crewUnstableShare) from an approach not
// stable: at 1 in 100, one with the runway free came too often (live,
// FTHAB; the user: rare).
// The tower acknowledges and the arrival is sequenced again, as after a
// go-around the tower orders. Not with held gates: there the user is the
// tower and gives the landing clearances.
const (
	// crewDecisionNM: not cleared to land this close to the threshold
	// (about 200 ft on a 3° path), the crew goes around.
	crewDecisionNM = 0.6
	// crewUnstableShare: the share of approaches the crew finds not stable
	// and goes around from, judged once per approach: rare.
	crewUnstableShare = 0.0005
)

// An arrival near its final is given the others' streams for its
// go-around's circuit side up front (#1458): its crew may go round on its
// own, not stable at the gate, with no time for the world to ask first
// (#1681). Again every streamsAheadEvery below streamsAheadFt.
const (
	streamsAheadEvery = 20 * time.Second
	streamsAheadFt    = 5000.0
)

// streamsAhead gives it's arrival the streams, ev its last event (it.mu
// held: the streams are looked up off it).
func (it *controlled) streamsAhead(ev *traffic.ArrivalEvent) {
	if ev.State != traffic.ArrivalApproaching || ev.OnGround || ev.AGL <= 0 || ev.AGL > streamsAheadFt {
		return
	}
	now := it.cc.clock.Now()
	if !it.streamsAt.IsZero() && now.Sub(it.streamsAt) < streamsAheadEvery {
		return
	}
	it.streamsAt = now
	cc, arr := it.cc, it.arr
	go func() { arr.SetGoAroundStreams(cc.arrivalStreams(it)) }()
}

// crewUnstableLimit is crewNoClearanceLimit for approaches not stable at
// the gate (crewUnstable, #1681).
const crewUnstableLimit = crewNoClearanceLimit

// crewNoClearanceLimit is the go-around for want of a landing clearance after
// which a crew stops coming back (#1411). A clearance in between does not
// reset it: the flight has still used the fuel.
const crewNoClearanceLimit = 3

// landingBlocker is who other than cs is on the runway in the way of a
// landing in list (traffic.RunwayUser.InWayOfLanding), "" nobody.
func landingBlocker(list []traffic.RunwayUser, cs string) string {
	for _, u := range list {
		if u.Callsign != cs && u.InWayOfLanding() {
			return u.Callsign
		}
	}
	return ""
}

// stillOnRunway is cs when it is on the runway in list (lined up or on it
// in any way, a departure on its roll too); "" otherwise.
func stillOnRunway(list []traffic.RunwayUser, cs string) string {
	if cs == "" {
		return ""
	}
	for _, u := range list {
		if u.Callsign == cs && (u.Phase == traffic.RunwayLinedUp || u.Phase == traffic.RunwayRolling) {
			return cs
		}
	}
	return ""
}

// crewDecides lets the crews of icao's arrivals in list decide.
func (t *towers) crewDecides(icao string, list []traffic.RunwayUser, ours map[string]*controlled) {
	for _, u := range list {
		// Other too: it marks ours on gates, a staffed station's among them
		// (the simulator's are not in ours).
		if !u.Arrival || u.Phase != traffic.RunwayFinal || !u.Established {
			continue
		}
		it := ours[u.Callsign]
		if it == nil || it.arr == nil {
			continue
		}
		// The player's "cleared to land" held for one on the runway (#1680)
		// is given once nobody is in its way any longer (#1762 d: LOWI,
		// held for a departure, charged -50 "no landing clearance" at the
		// decision point once that departure had left).
		it.releaseLandHeld(list)
		if u.DistanceNM > crewDecisionNM {
			continue
		}
		// The user's own (held gates on the map): the user is the tower.
		// On a staffed station the crew goes around without the player's
		// landing clearance as without the AI's (#1096): only "cleared to
		// land" permits a landing (SKYbrary, Landing without ATC Clearance).
		it.mu.Lock()
		staffed, landCleared, landHeld := it.gates.Load() && !it.manualSet, it.landCleared, it.landHeld
		it.mu.Unlock()
		if it.gates.Load() && !staffed {
			continue // the user's own, flown by the user: never sent round
		}
		// One on the runway in its way at its decision point: around,
		// cleared or not, a staffed station's too (#1680: at TNCM AAL432
		// landed through DAL1979 backtracking on the runway). The tower
		// sends ours around before.
		blocker := landingBlocker(list, u.Callsign)
		cs := u.Callsign
		if t.cc.crewDiverting != nil && t.cc.crewDiverting(cs) {
			continue // on its way to its alternate
		}
		t.mu.Lock()
		cleared, sent, checked := t.given[cs+" land"] || landCleared, t.given[cs+" goaround"], t.given[cs+" crew"]
		t.given[cs+" crew"] = true // the stability is judged once an approach
		t.mu.Unlock()
		if sent {
			continue
		}
		// At a field without a tower nobody gives a landing clearance
		// (#1596): not given, the runway is not free for it.
		_, nobody := t.cc.uncontrolled(icao)
		// The player's landing clearance held for one still on the runway
		// (landHeld, #1680): the runway is not free, not a clearance not
		// given (VECTOR.PRO #107: KLAX VOI124, "cleared to land" pressed
		// and held for AAL1893 on its take-off roll 1 s before the
		// decision point, charged -50 "no landing clearance").
		if blocker == "" && !cleared {
			blocker = stillOnRunway(list, landHeld)
		}
		// Cleared, but the runway's edge lights off at night or in low
		// visibility, as a player left them (#1765): the crew does not land.
		unlit := blocker == "" && cleared && t.cc.runwayUnlit(icao, u.End, false)
		// Wind shear on its final (weather_shear.go): judged once an
		// approach, cleared and nothing in its way.
		var shear traffic.WxShear
		sheared := false
		if blocker == "" && cleared && !unlit && !checked {
			it.mu.Lock()
			model := it.view.Model
			it.mu.Unlock()
			shear, sheared = t.cc.wxShearGoAround(icao, u.End, cs, model, t.cc.clock.Now())
		}
		why := ""
		switch {
		case blocker != "":
			why = "runway occupied"
		case !cleared && nobody:
			why = "runway not clear"
		case !cleared:
			why = "no landing clearance"
		case unlit:
			why = runwayLightsOffWhy
		case sheared:
			why = "windshear"
		case !checked && !it.calm && traffic.RandomFloat64() < crewUnstableShare:
			why = "approach not stable"
		}
		if why == "" {
			continue
		}
		t.mu.Lock()
		t.given[cs+" goaround"] = true
		diverts := false
		// The same go-around again changes nothing: for want of the
		// clearance, or of the lights.
		if !cleared && blocker == "" || unlit {
			if t.noClearance == nil {
				t.noClearance = map[string]int{}
			}
			t.noClearance[cs]++
			diverts = t.noClearance[cs] >= crewNoClearanceLimit
		}
		t.mu.Unlock()
		// The same go-around again would change nothing: the crew takes the
		// flight elsewhere (#1411). With no alternate known it goes round again.
		if diverts && t.cc.crewDivert != nil {
			if to := t.cc.crewDivert(icao, cs); to != "" {
				why += ", diverting to " + t.cc.clearanceLimit(to)
			}
		}
		t.cc.log.printf("%-6s crew: going around — %s", cs, why)
		it.say(traffic.GoingAroundFor(cs, why))
		// The player's error only on the player's tower: with the AI's
		// tower working it, the AI gave no clearance (VECTOR.PRO #132 a:
		// LOWI, the player on approach alone, -50 for EZY1972 the AI's
		// tower never cleared), as finalSpacing charges approach's spacing
		// only with approach staffed.
		if !cleared && !nobody && blocker == "" && it.staffedNow(traffic.PosTower) {
			t.cc.scoreNoLandingClearance(icao, cs)
		}
		// The lights are the tower's: charged only as the player's switch
		// (runwayUnlit is only ever true for one; #107's rule).
		if unlit {
			t.cc.scoreLightsOff(icao, cs, u.End)
		}
		if sheared {
			t.cc.wxShearRound(it, shear)
		}
		go func() {
			if sheared {
				// Climbs above its level (weather_shear.go): set first, off
				// the loop (a wire call to a remote arrival).
				it.arr.SetGoAroundOvershootFt(traffic.WxShearOvershootFt)
			}
			if err := t.cc.do(func() error { return it.act("goaround", 0) }); err != nil {
				t.cc.log.printf("%-6s crew go-around: %v", cs, err)
			}
		}()
		if !staffed {
			it.call(traffic.PosTower, prioUrgent, func() { it.say(it.goAroundAck()) })
		}
	}
}

// crewUnstable: it, an arrival of ours, is not stable at the gate, its
// hand-over's height still fading there (#1681): the crew goes around on
// its own (#621), as for want of a landing clearance (crewDecides). The
// crew's call, so on a staffed station too: #1096 keeps the AI controller
// from moving a player's flight, not its crew. Not the user's own with
// held gates on the map, the user being the tower there: logged. The AI's
// tower acknowledges; a staffed station's player answers. crewRound: the
// arrival's crew went round already, the height left more than could fade
// before touchdown: its way back planned, said. As for want of a landing
// clearance (crewNoClearanceLimit), the crew takes the flight to its
// alternate at the crewUnstableLimit-th: never round for ever; with
// nowhere else to go it lands from the next, its height faded by 50 ft.
// Once the tower's go-around is given (said already), not again.
func (cc *controlCenter) crewUnstable(it *controlled, crewRound bool) {
	cs := it.Tail
	it.mu.Lock()
	staffed := it.gates.Load() && !it.manualSet
	it.mu.Unlock()
	if it.gates.Load() && !staffed {
		cc.log.printf("%-6s crew: approach not stable at the gate, held gates: the user's call, landing from it", cs)
		return
	}
	if !crewRound && cc.crewGoAround != nil && !cc.crewGoAround(cs) {
		return // sent round already: said once
	}
	if crewRound && cc.crewGoAround != nil {
		cc.crewGoAround(cs) // the tower does not send it round again
	}
	it.mu.Lock()
	n := it.unstableRounds + 1
	it.unstableRounds = n
	if n >= crewUnstableLimit && cc.crewDiverting != nil && cc.crewDiverting(cs) {
		it.landsAnyway = true // at its alternate already: nowhere else to go
	}
	lands := it.landsAnyway
	it.mu.Unlock()
	if lands && !crewRound {
		cc.log.printf("%-6s crew: approach not stable at the gate again (%d), nowhere else to go: landing from it", cs, n)
		return
	}
	why := "approach not stable"
	if n >= crewUnstableLimit && (cc.crewDiverting == nil || !cc.crewDiverting(cs)) {
		to := ""
		if cc.crewDivert != nil {
			to = cc.crewDivert(it.ICAO, cs)
		}
		if to != "" {
			why += ", diverting to " + cc.clearanceLimit(to)
		} else {
			it.mu.Lock()
			it.landsAnyway = true // no alternate known: it lands from the next
			it.mu.Unlock()
		}
	}
	cc.log.printf("%-6s crew: going around — %s", cs, why)
	it.say(traffic.GoingAroundFor(cs, why))
	if crewRound {
		cc.crewRoundBack(it)
	} else if err := cc.do(func() error { return it.act("goaround", 0) }); err != nil {
		cc.log.printf("%-6s crew go-around: %v", cs, err)
		return
	}
	if !staffed {
		it.call(traffic.PosTower, prioUrgent, func() { it.say(it.goAroundAck()) })
	}
}

// crewRunwayTaken: its crew went round on its own, another aircraft on its
// runway at its last look before touchdown (#1680), as crewUnstable's
// crewRound: the tower does not send it round again; said, the AI's tower
// acknowledging, and its way back planned and cleared again as after a
// go-around ours gave.
func (cc *controlCenter) crewRunwayTaken(it *controlled) {
	cs := it.Tail
	if cc.crewGoAround != nil {
		cc.crewGoAround(cs)
	}
	cc.log.printf("%-6s crew: going around — runway occupied", cs)
	it.say(traffic.GoingAroundFor(cs, "runway occupied"))
	if !it.gates.Load() {
		it.call(traffic.PosTower, prioUrgent, func() { it.say(it.goAroundAck()) })
	}
	cc.crewRoundBack(it)
}

// crewRoundBack: its crew round already on its own (crewUnstable's
// crewRound, crewRunwayTaken): its way back planned, and nothing of the
// approach before kept, as after a go-around ours gave (act "goaround"):
// never its old landing clearance (#1680).
func (cc *controlCenter) crewRoundBack(it *controlled) {
	err := cc.do(func() error {
		cc.planRejoin(it)
		it.mu.Lock()
		it.landCleared = false
		it.vectoringSaid.Store(false)
		it.landHeld, it.landHeldSaid, it.view.LandHeld = "", "", ""
		it.mu.Unlock()
		if cc.rejoin != nil {
			cc.rejoin(it.ICAO, it.Tail)
		}
		return nil
	})
	if err != nil {
		cc.log.printf("%-6s crew go-around: %v", it.Tail, err)
	}
}

// crewRejectShare: the share of take-offs the crew rejects on its own (an
// engine warning, a bird), decided once on each roll between
// crewRejectFromKts and crewRejectToKts, below the speed it decides by
// (V1: past it the take-off goes on, AbortTakeoff says too late).
const (
	crewRejectShare   = 0.0005 // rare (the user)
	crewRejectFromKts = 40.0
	crewRejectToKts   = 100.0
)

// crewRejects lets the crews of our departures rolling at icao reject the
// take-off, rarely: they stop on the runway, vacate and taxi back to the
// holding point for a new clearance; the tower acknowledges (#621).
func (t *towers) crewRejects(ours map[string]*controlled) {
	for cs, it := range ours {
		if it.dep == nil || it.calm || it.gates.Load() {
			continue
		}
		it.mu.Lock()
		state, ground, kts := it.view.State, it.view.OnGround, it.view.GroundSpeed
		it.mu.Unlock()
		if state != traffic.TaxiDeparting.String() || !ground || kts < crewRejectFromKts || kts > crewRejectToKts {
			continue
		}
		t.mu.Lock()
		judged := t.rtoJudged[cs]
		t.rtoJudged[cs] = true
		t.mu.Unlock()
		if judged || traffic.RandomFloat64() >= crewRejectShare {
			continue
		}
		cs, it := cs, it
		go func() {
			if err := t.cc.do(func() error { return it.act("abort", 0) }); err != nil {
				t.cc.log.printf("%-6s crew reject: %v", cs, err) // past V1: it goes on
				return
			}
			t.cc.log.printf("%-6s crew: take-off rejected at %.0f kt", cs, kts)
			it.say(traffic.RejectingTakeoff(cs))
			it.call(traffic.PosTower, prioUrgent, func() { it.say(traffic.Acknowledge(traffic.PosTower, cs)) })
		}()
	}
}

// crewDirectShare: the share of our departures whose crew, with the
// departure radar, asks to fly direct to a fix further along its route;
// the fix is crewDirectMinNM to crewDirectMaxNM away, past the next one.
const (
	crewDirectShare = 0.3
	crewDirectMinNM = 8.0
	crewDirectMaxNM = 60.0
)

// crewRequests lets the crews of our departures with the departure radar
// ask for direct to a fix ahead, once a flight (#621). The radar clears it
// unless the aircraft is in a predicted conflict or flying a resolution;
// then it is "unable".
func (w *conflictWatch) crewRequests(now time.Time, aircraft []traffic.TrackedAircraft, opts traffic.ConflictOptions) {
	for _, a := range aircraft {
		if !a.Ours || a.OnGround {
			continue
		}
		it := w.s.cc.byTail(a.Tail)
		if it == nil || it.dep == nil || it.gates.Load() || it.tcasRA.Load() {
			continue // flying an RA, it asks once clear of conflict
		}
		if w.s.cc.wxops().deviating(a.Tail) {
			continue // round a storm cell (weatherops.go)
		}
		it.mu.Lock()
		radar, id, fixes := it.atc == traffic.PosDeparture, it.objectID, it.fixes
		it.mu.Unlock()
		if id != a.ObjectID || !radar || len(it.dep.ClimbPlan(a.Position)) == 0 {
			continue
		}
		w.mu.Lock()
		asked := w.asked[a.Tail]
		w.asked[a.Tail] = true
		w.mu.Unlock()
		if asked || traffic.RandomFloat64() >= crewDirectShare {
			continue
		}
		ahead := fixesAhead(fixes, it.dep.ClimbRoute(a.Position))
		var fix *airFix
		for i := len(ahead) - 1; i >= 1; i-- { // the furthest, past the next
			// Worth asking for: it saves a real part of the way (#670).
			along, d := traffic.AlongTo(a.Position, it.dep.ClimbRoute(a.Position), ahead[i].LatLon)
			// Not across a storm cell (weatherops.go).
			if d >= crewDirectMinNM && d <= crewDirectMaxNM && traffic.DirectWorthIt(along, d) &&
				w.s.cc.wxPathClear(it.ICAO, []airport.LatLon{a.Position, ahead[i].LatLon}) {
				fix = &ahead[i]
				break
			}
		}
		if fix == nil {
			continue
		}
		cs, a, f := a.Tail, a, *fix
		w.s.cc.log.printf("%-6s crew: request direct %s", cs, f.Ident)
		it.say(traffic.RequestDirect(traffic.PosDeparture, cs, f.Ident))
		answer := func() (traffic.Transmission, bool) {
			if it.tcasRA.Load() { // an RA begun since it asked (#1669)
				w.s.cc.log.printf("%-6s direct %s: unable, flying an RA", cs, f.Ident)
				return traffic.UnableDirect(traffic.PosDeparture, cs), true
			}
			w.mu.Lock()
			busy := now.Before(w.busy[cs])
			w.mu.Unlock()
			// The direct itself must stay clear of everyone, not only the
			// aircraft be out of conflict now (live, PHGVV cleared direct
			// DONAD, stopped at 4000 ft for TVS440 eleven seconds later).
			path := append([]airport.LatLon{f.LatLon}, traffic.RouteAhead(f.LatLon, it.dep.ClimbRoute(a.Position))...)
			if busy || w.inConflictAny(cs) || !traffic.PathClear(a, path, aircraft, opts) {
				w.s.cc.log.printf("%-6s direct %s: unable, traffic", cs, f.Ident)
				return traffic.UnableDirect(traffic.PosDeparture, cs), true
			}
			if err := w.s.cc.do(func() error { return it.dep.DirectTo(a.Position, a.AltFt, a.GroundKts, f.LatLon) }); err != nil {
				w.s.cc.log.printf("%-6s direct %s refused: %v", cs, f.Ident, err)
				return traffic.Transmission{}, false
			}
			return traffic.ClearedDirectTo(traffic.PosDeparture, cs, f.Ident), true
		}
		// Not identified yet: answered with "identified, climb", one call,
		// not two in a row (live, LOT924).
		it.mu.Lock()
		identified := it.identified
		if !identified {
			it.directAnswer = answer
		}
		it.mu.Unlock()
		if identified {
			it.call(traffic.PosDeparture, prioApproach, func() {
				if tx, ok := answer(); ok {
					it.say(tx)
				}
			})
		}
	}
}

// inConflictAny reports that cs is in any predicted conflict (the latest
// look).
func (w *conflictWatch) inConflictAny(cs string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, c := range w.now {
		if c.A == cs || c.B == cs {
			return true
		}
	}
	return false
}

// crewIntersectionShare: the share of departures planned for the full
// length whose crew asks to take the runway from an intersection (#621),
// by wake category: light aircraft mostly do (they need little runway),
// heavies do not.
func crewIntersectionShare(model string) float64 {
	switch traffic.WakeFor(model).ICAO {
	case traffic.WakeLight:
		return 0.85
	case traffic.WakeHeavy, traffic.WakeSuper:
		return 0
	}
	return 0.15
}

// crewEntry is the intersection a departure's crew asks for with its taxi
// request: the first its class may take (firstEntry, #1030), "" when it
// does not ask (most), departs from an intersection already or the runway
// has none. it.mu is held.
func (it *controlled) crewEntry() string {
	if it.dep == nil || it.calm || it.view.Entry != "" || traffic.RandomFloat64() >= crewIntersectionShare(it.view.Model) {
		return ""
	}
	return firstEntry(it.graph, it.ICAO, it.view.Runway, it.view.Model, it.view.Position, it.cc.surface(it.ICAO, it.view.Runway))
}

// grantEntry answers the crew's intersection request before the taxi
// clearance: the departure re-planned from it when the runway left is long
// enough for the type (ChangeEntry), the clearance then naming it; else
// the clearance is for the full length, the answer as given.
func (it *controlled) grantEntry() {
	it.mu.Lock()
	e := it.askedEntry
	it.askedEntry = ""
	it.mu.Unlock()
	if e == "" || it.dep == nil {
		return
	}
	if err := it.cc.do(func() error { return it.dep.ChangeEntry(e) }); err != nil {
		it.cc.log.printf("%-6s crew: intersection %s not given: %v", it.Tail, e, err)
		return
	}
	// The route re-planned to the intersection, drawn so (live, BAW1367
	// cleared at B, its route still to A on the map).
	it.mu.Lock()
	it.setRoute()
	it.view.Entry, it.entryRemaining = e, entryLeft(it.graph, it.view.Runway, e)
	it.mu.Unlock()
	it.cc.changed("control")
	it.cc.log.printf("%-6s crew: intersection %s given", it.Tail, e)
}

// releaseLandHeld gives it the player's "cleared to land" it held (landHeld,
// #1680) once nobody in list is in the way of its landing and the one it
// was held for is off the runway: the player cleared it, only the runway
// was not free (#1762 d). The AI still never clears for the player (#1096):
// nothing held, nothing given.
func (it *controlled) releaseLandHeld(list []traffic.RunwayUser) {
	it.mu.Lock()
	held := !it.landCleared && it.landHeld != "" && landingBlocker(list, it.Tail) == "" && stillOnRunway(list, it.landHeld) == ""
	if held {
		it.landCleared, it.landHeld, it.landHeldSaid, it.view.LandHeld = true, "", "", ""
		if it.spoken != nil {
			it.spoken["land"] = true
		}
	}
	it.mu.Unlock()
	if !held {
		return
	}
	it.cc.log.printf("%-6s land: runway free, cleared to land", it.Tail)
	it.say(it.phrase("land", 0))
}
