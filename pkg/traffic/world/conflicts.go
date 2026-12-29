package world

import (
	"errors"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/traffic"
	"github.com/mrlm-net/simconnect/pkg/types"
)

// The conflict watch (#395): every few seconds every airborne pair is flown
// on for the look-ahead; a pair predicted to come within 5 NM and 1000 ft
// gets the least disturbing change to one of our en route aircraft (a speed,
// a level or a heading off its route for the look-ahead, then back on it),
// said as ATC would. Other traffic is avoided, never steered; our aircraft
// in the terminal area are spaced by the sequencer and the tower.

const (
	conflictEvery     = 5 * time.Second
	conflictLookAhead = 5 * time.Minute
	// A change that is not working is looked at again: once flown
	// conflictRecheckAfter, a conflict of it still predicted within
	// conflictRecheckIn (or separation lost) gets another (live, EZY1384
	// turned for OKIXH, 3.4 NM and 790 ft from it 4 min later, nothing
	// more done for the 1m47s it lasted).
	conflictRecheckAfter = time.Minute
	conflictRecheckIn    = 2 * time.Minute
)

var conflictOpts = traffic.ConflictOptions{LookAhead: conflictLookAhead, MinNM: sepMinNM, TerminalNM: sepTerminalNM}

type conflictWatch struct {
	s *scheduler

	mu   sync.Mutex
	at   time.Time
	busy map[string]time.Time // resolved: the aircraft flies its change until then
	// changed: when each was last given a change for a conflict.
	changed map[string]time.Time
	// slowed: arrivals told to lose time for a conflict; still in one when
	// that has had time to work, they hold (#455).
	slowed map[string]bool
	seen   map[string]bool // conflicts logged, by pair
	// informed: when each pair not separated here was last told of each
	// other (traffic information, #570).
	informed map[string]time.Time
	asked    map[string]bool // crews that have made their request (#621)
	leveled  map[string]bool // arrivals told to stop descent for a conflict
	// stopped: ours told to stop a climb or descent for traffic, cleared
	// on once clear of it.
	stopped map[string]stoppedLevel
	// netHolds: the safety net's changes held on for the player (net_hold.go).
	netHolds map[string]netHold
	// lastSaid: by callsign, the last instruction the watch said to it.
	lastSaid map[string]string
	now      []traffic.Conflict
	done     []resolutionView // the latest last (at most 50)
	// alerts: conflicts of aircraft on staffed stations, by pair; net: the
	// staffed ones the safety net resolves at this look (#1096).
	alerts map[string]*StaffedAlert
	net    map[string]bool
}

// stoppedLevel is a climb or descent stopped for traffic: who says the
// clearance on (pos at icao) and to what level.
type stoppedLevel struct {
	icao  string
	pos   traffic.Position
	altFt float64
	climb bool
	// other is the traffic it was stopped for; lastNM their distance at
	// the last look: moving apart, the stop is over (live, TVS161 held at
	// 8000 ft 1.5 min past the closest point).
	other  string
	lastNM float64
	// planned: the route before the change, flown again when the stop ends
	// before the change does (the change holds the level LookAhead long).
	planned []traffic.RoutePoint
	// since: when it was stopped; net: by the safety net, the player too
	// late (stopIsPlayers).
	since time.Time
	net   bool
	// atFt: the level it was stopped at; held: the player's departure, its
	// route holds that level on past the change's end (holdStops, #1665).
	atFt float64
	held bool
}

// routeClimbs reports whether planned's next altitude off altFt (by more
// than 300 ft) is above it.
func routeClimbs(planned []traffic.RoutePoint, altFt float64) bool {
	for _, p := range planned {
		if p.AltFt > 0 && math.Abs(p.AltFt-altFt) > 300 {
			return p.AltFt > altFt
		}
	}
	return false
}

// levelOn is the level the planned route climbs (or descends) on to
// beyond stopFt: its highest (lowest) point; ok false when none is.
func levelOn(planned []traffic.RoutePoint, stopFt float64, climb bool) (float64, bool) {
	best, ok := stopFt, false
	for _, p := range planned {
		if climb && p.AltFt > best+200 || !climb && p.AltFt > 0 && p.AltFt < best-200 {
			best, ok = p.AltFt, true
		}
	}
	return math.Round(best/1000) * 1000, ok // a level: whole thousands
}

type resolutionView struct {
	At time.Time `json:"at"`
	traffic.Resolution
	// Said: the instruction as spoken. It shadows Resolution.Said (the
	// speed given, Mach or IAS) in JSON, so that is served beside it as
	// SaidSpeed (VECTOR.PRO #126).
	Said      string            `json:"said"`
	SaidSpeed traffic.SaidSpeed `json:"saidSpeed,omitzero"`
	SafetyNet bool              `json:"safetyNet,omitempty"` // on a staffed station, the player too late (#1096)
}

func newConflictWatch(s *scheduler) *conflictWatch {
	return &conflictWatch{s: s, busy: map[string]time.Time{}, changed: map[string]time.Time{}, seen: map[string]bool{}, slowed: map[string]bool{}, informed: map[string]time.Time{}, asked: map[string]bool{}, leveled: map[string]bool{}, stopped: map[string]stoppedLevel{}}
}

func (w *conflictWatch) tick(now time.Time, aircraft []traffic.TrackedAircraft) {
	w.mu.Lock()
	if now.Sub(w.at) < conflictEvery {
		w.mu.Unlock()
		return
	}
	w.at = now
	w.net = map[string]bool{}
	w.mu.Unlock()
	// Ours en route can be steered, any way, unless already flying a change.
	enroute := func(a traffic.TrackedAircraft) *enrouteAC {
		w.s.mu.Lock()
		defer w.s.mu.Unlock()
		if e := w.s.enroute[a.Tail]; e != nil && e.objectID == a.ObjectID && !e.handing && len(e.route) > 1 {
			return e
		}
		return nil
	}
	// Ours departed and handed to MSFS AI: their climb waypoints can be
	// changed as well (#639; live, RYR1527 flew through OKCVY ahead on the
	// same SID, both handed the same climb).
	departed := func(a traffic.TrackedAircraft) *controlled {
		it := w.s.cc.byTail(a.Tail)
		if it == nil || it.dep == nil || it.object() != a.ObjectID || len(it.dep.ClimbPlan(a.Position)) == 0 {
			return nil
		}
		return it
	}
	// A departure is never slowed: it climbs at its climb speed and is
	// turned or levelled instead (live, AUA818 told "reduce speed to 200
	// knots" passing 2400 ft).
	// rechecking: flying a change that is not working (changedBefore): it
	// may be given another.
	rechecking := map[string]bool{}
	canSteer := func(a traffic.TrackedAircraft, kind traffic.ResolutionKind) bool {
		w.mu.Lock()
		busy := now.Before(w.busy[a.Tail]) && !rechecking[a.Tail]
		w.mu.Unlock()
		if !a.Ours || busy {
			return false
		}
		// The player's (manual, or on a staffed station: #1096): not steered
		// by the AI, unless the safety net's due. Those en route have no
		// item: by their flight (#1662).
		e := enroute(a)
		if e != nil {
			if !w.maySteerEnroute(e, a.Position) {
				return false
			}
		} else if it := w.s.cc.byTail(a.Tail); it != nil && !w.mayAct(it) {
			return false
		}
		// Flying a TCAS RA: nothing contrary to it (FAA JO 7110.65 2-1-28).
		if it := w.s.cc.byTail(a.Tail); it != nil && it.tcasRA.Load() {
			return false
		}
		if e != nil {
			return !e.tcasRA.Load() // the same for those en route (#1666)
		}
		return departed(a) != nil && kind != traffic.ResolveSpeed
	}
	// The named fixes ahead of ours, for shortcuts.
	opts := conflictOpts
	opts.DirectFixes = func(a traffic.TrackedAircraft) []traffic.DirectFix {
		var fixes []airFix
		if e := enroute(a); e != nil {
			fixes = e.fixes
		} else if it := departed(a); it != nil {
			it.mu.Lock()
			own := it.fixes
			it.mu.Unlock()
			fixes = fixesAhead(own, it.dep.ClimbRoute(a.Position))
		}
		var out []traffic.DirectFix
		for _, f := range fixes {
			brg := calc.BearingDegrees(a.Position.Lat, a.Position.Lon, f.Lat, f.Lon)
			if math.Abs(math.Mod(brg-a.Heading+540, 360)-180) < 90 {
				out = append(out, traffic.DirectFix{Ident: f.Ident, Position: f.LatLon})
			}
		}
		return out
	}
	// Ours are predicted along their routes, turning where they turn:
	// arrivals on their STAR and approach, departures on their climb, en
	// route on their plan (live, CSA786 stopped at 8000 ft for KLM130
	// predicted straight on where its STAR turned away).
	opts.Route = func(a traffic.TrackedAircraft) []airport.LatLon {
		if !a.Ours {
			return nil
		}
		if e := enroute(a); e != nil {
			var pts []airport.LatLon
			for _, p := range e.route {
				pts = append(pts, p.Position)
			}
			return traffic.RouteAhead(a.Position, pts)
		}
		it := w.s.cc.byTail(a.Tail)
		if it == nil || it.object() != a.ObjectID {
			return nil
		}
		if it.dep != nil {
			return it.dep.ClimbRoute(a.Position) // from its next waypoint already
		}
		if it.arr != nil && it.arr.State() == traffic.ArrivalApproaching {
			it.mu.Lock()
			route := it.approach
			it.mu.Unlock()
			return traffic.RouteAhead(a.Position, route)
		}
		return nil
	}
	// And vertically along their profile: climbing and descending as the
	// SID, STAR and plan have them, not at the vertical speed now for
	// ever (live, TVS524 and BAW1413 on their SID and STAR, #657).
	opts.Profile = func(a traffic.TrackedAircraft) []traffic.RoutePoint {
		if !a.Ours {
			return nil
		}
		if e := enroute(a); e != nil {
			return traffic.ProfileAhead(a.Position, e.route)
		}
		it := w.s.cc.byTail(a.Tail)
		if it == nil || it.object() != a.ObjectID {
			return nil
		}
		if it.dep != nil {
			return reachable(a, it.dep.ClimbPlan(a.Position)) // as it climbs, not at the cleared level at once
		}
		if it.arr != nil && it.arr.State() == traffic.ArrivalApproaching {
			return it.arr.ProcedurePlan()
		}
		return nil
	}
	// inRA: ours flying an RA: en route, being handed over too, or
	// controlled (#1669). The TCAS watch sets it, on this goroutine after
	// this look.
	inRA := map[string]bool{}
	for _, a := range aircraft {
		if a.Ours && w.s.flyingRA(a) {
			inRA[a.Tail] = true
		}
	}
	cs := traffic.PredictConflicts(aircraft, opts)
	// suggest is what the AI would say to cs, one of the player's, for the
	// conflict c (assist, #1096): its change as for one of its own.
	var c traffic.Conflict
	// who is whose call sign cs is: by the aircraft it is in the picture.
	who := func(cs string) (enrouteStaff, bool) {
		for _, a := range aircraft {
			if a.Tail == cs && a.Ours {
				return w.staffing(a, enroute(a))
			}
		}
		return w.staffing(traffic.TrackedAircraft{Observation: traffic.Observation{Tail: cs}}, nil)
	}
	suggest := func(cs string) string {
		st, ours := who(cs)
		if !ours || inRA[cs] {
			return "" // flying an RA: nothing to tell it (#1669)
		}
		only := func(a traffic.TrackedAircraft, kind traffic.ResolutionKind) bool {
			return a.Tail == cs && a.Ours && (enroute(a) != nil || departed(a) != nil && kind != traffic.ResolveSpeed)
		}
		r, ok := traffic.ResolveConflict(c, aircraft, only, opts)
		if !ok {
			return w.arrivalSuggestion(c, aircraft, cs) // ours on their STARs
		}
		for _, a := range aircraft {
			if a.ObjectID == r.ObjectID {
				return w.worded(st.icao, traffic.Resolved(st.pos, r, a.AltFt, a.Heading, a.GroundKts, traffic.SaidWhere{TAFt: w.s.cc.taOf(st.icao), MagVar: w.s.cc.magVar(st.icao)}))
			}
		}
		return ""
	}
	pairs := map[string]bool{}
	needed := w.s.cc.separationNeeded(aircraft, w.s.airports())
	for _, c = range cs {
		// At the look-ahead's edge (lost only in its last sample, the closest
		// point there too): still converging, seen again next look when it
		// is real (live, FTMKL/DLH620 and OKUTI/BAW1182 "in 5m0s" twice,
		// stopped early).
		if c.In >= conflictLookAhead-conflictEdge && c.ClosestIn >= conflictLookAhead-conflictEdge {
			continue
		}
		pair := c.A + "/" + c.B
		pairs[pair] = true
		w.mu.Lock()
		lost := separationLost(needed(c.A, c.B), c)
		first := lost && !w.seen[pair]
		w.seen[pair] = w.seen[pair] || lost
		busy := now.Before(w.busy[c.A]) || now.Before(w.busy[c.B])
		if busy && c.In <= conflictRecheckIn && w.changedBefore(now, c.A, c.B) {
			busy = false // its change is not working: another
			rechecking[c.A], rechecking[c.B] = true, true
		}
		w.mu.Unlock()
		if first {
			w.s.cc.log.printf("conflict: %s (%.0f ft) and %s (%.0f ft) lose separation in %s at %.1f NM, %.0f ft; closest %.1f NM, %.0f ft in %s",
				c.A, c.AAltFt, c.B, c.BAltFt, c.In.Round(time.Second), c.LossNM, c.LossFt, c.ClosestNM, c.VerticalFt, c.ClosestIn.Round(time.Second))
		}
		// One of the player's in it (a staffed station, #1096): an alert;
		// the AI goes on only for its own in it, or as the safety net.
		if !w.staffedConflict(now, c, who, suggest) {
			continue
		}
		if busy {
			continue // a change is flown already: see it work
		}
		// Not separated in this airspace (VFR in D, E, G): told of each
		// other instead (#570).
		if !needed(c.A, c.B) {
			// Only while they still close on each other: at the closest
			// point already they move apart, nothing to look out for (live,
			// TVS1324 told of an SR22 at 3 o'clock moving away, #704),
			// unless that closest point is very close.
			if c.ClosestIn > 0 || c.ClosestNM < trafficInfoNearNM {
				w.tellTraffic(now, c, aircraft)
			}
			// Our AI pilots see nothing: one nearly met is kept clear as a
			// pilot told of it would keep clear (live, OKFVQ leaving via N and
			// OKJRU joining downwind, told of each other, met at 0.8 NM, 436
			// ft: TCAS RA).
			if !vfrNearMiss(c) {
				continue
			}
		}
		// A departure of ours climbing into it: a level until a fix on its
		// SID first — "cross (fix) at or below (level)" (Doc 4444 12.3.2.4
		// a), climbing on past it with no second call — the level-off only
		// when no fix fits (the user: restrictions, not a stop and a later
		// re-clear; live, OKETU levelled at 4000 ft for OOILE).
		if w.crossInstead(now, c, aircraft, departed) {
			continue
		}
		r, ok := traffic.ResolveConflict(c, aircraft, canSteer, opts)
		if !ok {
			w.resolveArrivals(now, c) // ours on their STARs (#455)
			continue
		}
		var a traffic.TrackedAircraft
		for _, x := range aircraft {
			if x.ObjectID == r.ObjectID {
				a = x
			}
		}
		var err error
		radarFt := departureClimbFt        // a departure: the level departure cleared it to
		var planned []traffic.RoutePoint   // the route before the change
		pos, icao := traffic.PosCenter, "" // our en route aircraft: the centre (#415)
		var hold *netHold                  // the safety net's, held for the player
		playerFt := 0.0                    // the level the player cleared it to
		if e := enroute(a); e != nil {
			icao, planned = e.f.Airport, e.route
			resolved := traffic.ResolvedRoute(e.route, a, r, conflictLookAhead)
			if route, h := w.netChange(e, a, r); h != nil {
				resolved, hold = route, h
			}
			w.s.mu.Lock()
			playerFt = e.clearedFt
			w.s.mu.Unlock()
			var wps []types.SIMCONNECT_DATA_WAYPOINT
			_, wps, err = traffic.EnrouteStart(resolved)
			if err == nil {
				err = w.s.cc.do(func() error { return w.s.cc.sim.SetRoute(e.objectID, wps) })
			}
			if err == nil {
				// Predicted on the route it flies now, the change in it
				// (#657 review: a stop predicted climbing on through).
				w.s.mu.Lock()
				e.route = resolved
				w.s.mu.Unlock()
			}
		} else if it := departed(a); it != nil {
			// A departure: the departure radar that has it.
			pos, icao = traffic.PosDeparture, it.ICAO
			planned = it.dep.ClimbPlan(a.Position)
			if it.radarFt > 0 {
				radarFt = it.radarFt
			}
			route := traffic.ResolvedRoute(planned, a, r, conflictLookAhead)
			err = w.s.cc.do(func() error { return it.dep.Reroute(route) })
		} else {
			continue
		}
		if err != nil {
			w.s.cc.log.printf("%-6s conflict: %s refused: %v", r.Callsign, r.Kind, err)
			continue
		}
		if hold != nil {
			w.keepNetHold(r.Callsign, *hold)
		}
		tx := w.marked(r.Callsign, traffic.Resolved(pos, r, a.AltFt, a.Heading, a.GroundKts, traffic.SaidWhere{TAFt: w.s.cc.taOf(icao), MagVar: w.s.cc.magVar(icao)}))
		net := tx.Params["by"] == ModeSafetyNet
		w.s.cc.log.printf("%-6s conflict: %s at %.0f ft, keeps %.0f ft from the traffic within the lateral minimum (%s)%s", r.Callsign, r.Kind, a.AltFt, r.KeepsFt, r.Why, map[bool]string{true: " (safety net)"}[net])
		// Before routine calls on the frequency: a separation instruction —
		// not the one it was given last and flies (live, TVS1260 "reduce speed
		// to Mach 0.71, due traffic" twice, five minutes apart).
		w.mu.Lock()
		again := w.lastSaid[r.Callsign] == tx.Text
		if w.lastSaid == nil {
			w.lastSaid = map[string]string{}
		}
		w.lastSaid[r.Callsign] = tx.Text
		w.mu.Unlock()
		if !again {
			w.s.cc.callAt(icao, pos, r.Callsign, prioSeparation, func() { w.s.cc.radio.Transmit(icao, tx) })
		}
		said := tx.Text
		w.mu.Lock()
		w.busy[r.Callsign] = now.Add(conflictLookAhead)
		w.changed[r.Callsign] = now
		if r.Kind == traffic.ResolveLevel {
			delete(w.stopped, r.Callsign) // a new level replaces the stop; another change keeps it to be cleared on
		}
		// A departure capped below the level departure cleared it to counts
		// as stopped: cleared on once clear (live, EZY516 "climb to flight
		// level 110, due traffic" after FL240, never cleared higher).
		capped := r.Kind == traffic.ResolveLevel && pos == traffic.PosDeparture && r.AltFt < radarFt
		if r.Kind == traffic.ResolveLevel && (r.Stop || r.Maintain || capped) {
			up := r.AltFt > a.AltFt
			if r.Maintain { // level now: the way its route was going (#697)
				up = routeClimbs(planned, r.AltFt)
			}
			on, ok := levelOn(planned, r.AltFt, up)
			if pos == traffic.PosDeparture && up {
				// On to the level departure cleared it to, not the top of
				// its climb waypoints (live, KLM704 "climb to flight level
				// 192" after "climb to flight level 240").
				on, ok = radarFt, true
			}
			if ok && pos == traffic.PosCenter && playerFt > 0 {
				on = playerFt // said as cleared, not to the thousand
			}
			if ok && hold == nil {
				w.stopped[r.Callsign] = stoppedLevel{icao: icao, pos: pos, altFt: on, climb: up, other: otherOf(c, r.Callsign), planned: planned, since: w.s.cc.clock.Now(), net: net, atFt: r.AltFt}
			}
		}
		w.done = append(w.done, resolutionView{At: now, Resolution: r, Said: said, SaidSpeed: r.Said, SafetyNet: net})
		if len(w.done) > 50 {
			w.done = w.done[len(w.done)-50:]
		}
		w.mu.Unlock()
	}
	theirs := w.holdStops(aircraft)
	w.mu.Lock()
	involved := map[string]bool{}
	for _, c := range cs {
		involved[c.A], involved[c.B] = true, true
	}
	for cs := range w.slowed {
		if !involved[cs] {
			delete(w.slowed, cs) // out of conflict: a new one starts with the level again
		}
	}
	for p := range w.leveled { // by pair "cs/other"
		a, b, _ := strings.Cut(p, "/")
		if !pairs[a+"/"+b] && !pairs[b+"/"+a] {
			delete(w.leveled, p)
		}
	}
	w.now = cs
	for p := range w.seen {
		if !pairs[p] {
			delete(w.seen, p) // over: a new one is logged again
		}
	}
	for p := range w.alerts {
		a, b, _ := strings.Cut(p, "/")
		if !pairs[a+"/"+b] && !pairs[b+"/"+a] {
			delete(w.alerts, p)
		}
	}
	for cs, until := range w.busy {
		// Kept through engagedAfter: engaged says "just out of a resolution"
		// from it (#76: deleted at expiry, the grace never applied).
		if now.After(until.Add(engagedAfter)) {
			delete(w.busy, cs)
		}
	}
	// Stopped and clear now: cleared on at any look, not only the one its
	// change ends on (#657 review: involved then, stopped for good); gone
	// from the sky, forgotten.
	airborne := map[string]bool{}
	at := map[string]airport.LatLon{}
	for _, a := range aircraft {
		if !a.OnGround && a.Tail != "" {
			airborne[a.Tail], at[a.Tail] = true, a.Position
		}
	}
	var cleared []string
	for cs, st := range w.stopped {
		// Past the traffic it was stopped for, moving apart and clear of
		// the terminal minimum: over, whatever the change was to last.
		// With a margin: cleared on at the minimum itself, its climb took
		// it straight into the traffic again (live, DLH1245 under OKOXX at
		// 3.4 NM: stopped, cleared, stopped, cleared within 50 s).
		apart, clear := false, true
		if p, ok := at[cs]; ok {
			if q, ok := at[st.other]; ok {
				d := calc.HaversineMeters(p.Lat, p.Lon, q.Lat, q.Lon) / 1852
				apart = st.lastNM > 0 && d > st.lastNM && d >= sepTerminalNM+resumeApartNM
				clear = d >= sepTerminalNM+resumeTimedNM
				st.lastNM = d
				w.stopped[cs] = st
			} else if st.other != "" {
				apart = true // the traffic is gone
			}
		}
		switch {
		case !airborne[cs]:
			delete(w.stopped, cs)
		case inRA[cs]: // cleared on once clear of conflict (#1666)
		case !involved[cs] && !theirs[cs] && (apart || !now.Before(w.busy[cs]) && clear):
			cleared = append(cleared, cs)
		}
	}
	resume := map[string]stoppedLevel{}
	early := map[string]bool{}
	for _, cs := range cleared {
		resume[cs] = w.stopped[cs]
		early[cs] = now.Before(w.busy[cs])
		delete(w.stopped, cs)
		delete(w.busy, cs)
	}
	w.mu.Unlock()
	// Stopped for traffic and clear of it now: on to the level planned
	// (the route resumes it as the change ends).
	for cs, st := range resume {
		// A departure's climb on: only clear of every arrival, not just
		// past the one it was stopped for (live, TVS608 stopped for CSA1876,
		// cleared on to FL240 into TVS706 at 10000 ft, 5.0 NM and 595 ft).
		if it := w.s.cc.byTail(cs); it != nil && it.dep != nil && st.climb {
			if who := it.climbMeets(st.altFt); who != "" {
				if who != st.other {
					w.s.cc.log.printf("%-6s conflict over, but the climb would meet %s: level kept", cs, who)
				}
				st.other, st.lastNM = who, 0
				w.mu.Lock()
				w.stopped[cs] = st
				w.mu.Unlock()
				continue
			}
		}
		// En route and the player's, or told by them since: not cleared on
		// over their clearance, nor its old route flown again (#1662).
		players := false
		for _, a := range aircraft {
			if a.Tail != cs {
				continue
			}
			if e := enroute(a); e != nil && w.stopIsPlayers(e, a.Position, st) {
				players = true
			}
		}
		if players {
			w.s.cc.log.printf("%-6s conflict over: the player's, not cleared on", cs)
			continue
		}
		w.s.cc.log.printf("%-6s conflict over: %s to %.0f ft", cs, map[bool]string{true: "climb", false: "descend"}[st.climb], st.altFt)
		// A departure not identified yet (still with the tower, or its
		// check-in not answered): its identification clears the climb, the
		// stop being over; said now as well, it heard it twice (#698).
		if it := w.s.cc.byTail(cs); it != nil && it.dep != nil && st.climb {
			it.mu.Lock()
			identified := it.identified
			it.mu.Unlock()
			// Held for the player (#1665): no identification is to come.
			if !identified && !st.held {
				w.s.cc.log.printf("%-6s conflict over: the climb comes with its identification", cs)
				continue
			}
		}
		// Before the change ends: its level still holds in the route, so the
		// route planned before it is flown again from here.
		if early[cs] && len(st.planned) > 0 {
			if err := w.restoreRoute(cs, st, aircraft); err != nil {
				w.s.cc.log.printf("%-6s conflict over: route not restored: %v", cs, err)
				continue
			}
		}
		ta := 0.0 // the airport's transition altitude: "flight level 100" at LKPR (#686)
		if g, err := w.s.st.cache.Graph(st.icao); err == nil {
			ta = w.s.cc.limitsOf(g).TransitionAltitudeFt
		}
		resume := traffic.ContinueLevelAbove(st.pos, cs, st.altFt, st.climb, ta)
		w.s.cc.callAt(st.icao, st.pos, cs, prioApproach, func() { w.s.cc.radio.Transmit(st.icao, resume) })
		if it := w.s.cc.byTail(cs); it != nil && it.dep != nil && st.climb && st.pos == traffic.PosDeparture {
			it.climbOn() // its route on to the cleared level, past its SID
		}
	}
	w.tendNetHolds(now, aircraft, involved, func(a traffic.TrackedAircraft) (heldFlight, bool) {
		if e := enroute(a); e != nil {
			return w.heldEnroute(e, a), true
		}
		return heldFlight{}, false
	})
	w.crewRequests(now, aircraft, opts) // after the look: a crew in a conflict is told "unable"
	w.weatherDeviations(now, aircraft, opts)
}

// isStopped reports cs told to stop its climb or descent for traffic and
// not yet cleared on.
func (w *conflictWatch) isStopped(cs string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, ok := w.stopped[cs]
	return ok
}

// inConflict reports that a and b are predicted to lose separation (the
// latest look).
func (w *conflictWatch) inConflict(a, b string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, c := range w.now {
		if c.A == a && c.B == b || c.A == b && c.B == a {
			return true
		}
	}
	return false
}

// view is what the separation API shows of the watch.
func (w *conflictWatch) view() ([]traffic.Conflict, []resolutionView) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]traffic.Conflict{}, w.now...), append([]resolutionView{}, w.done...)
}

// arrivalCand is an arrival of ours in a conflict with its sequence entry.
type arrivalCand struct {
	it *controlled
	e  traffic.SequenceEntry
}

// trailerOf is the one of ours on its STAR in conflict c landing later
// (nil none), with the sequences.
func (w *conflictWatch) trailerOf(c traffic.Conflict) (*sequences, *arrivalCand) {
	w.s.st.mu.Lock()
	q := w.s.st.sequences
	w.s.st.mu.Unlock()
	if q == nil {
		return nil, nil
	}
	var trailer *arrivalCand
	for _, cs := range []string{c.A, c.B} {
		it := w.s.cc.byTail(cs)
		if it == nil || it.arr == nil || it.arr.State() != traffic.ArrivalApproaching {
			continue
		}
		if _, e, ok := q.entryOf(it.ICAO, cs); ok && (trailer == nil || e.Landing.After(trailer.e.Landing)) {
			trailer = &arrivalCand{it, e}
		}
	}
	return q, trailer
}

// arrivalConflictRecheck is how long an arrival told to lose time for a
// conflict flies it before the conflict is looked at again (#455).
const arrivalConflictRecheck = 90 * time.Second

// arrivalConflictSoon: a conflict closer than this is acted on even right
// after the sequence slowed the arrival.
const arrivalConflictSoon = 3 * time.Minute

// resolveArrivals resolves a conflict between our arrivals on their STARs,
// which the en route resolver does not steer (#455; LKPR, live: DLH1675 on
// APRA2S and QTR1489 on VLM6T, both to 06, merging at the same level, were
// predicted 1.8 NM apart and nothing acted), as a radar controller does:
// the one landing later first stops its descent 1000 ft above the other;
// then it loses time as the Approach tab's 🐢 does (speed, then vectors: a
// dog-leg), again while that helps; it holds only once nothing more can be
// absorbed. Holds are the exception (live, AUA529 held five minutes for a
// conflict at the merge with a delay of two).
func (w *conflictWatch) resolveArrivals(now time.Time, c traffic.Conflict) {
	q, trailer := w.trailerOf(c)
	if trailer == nil || !w.mayAct(trailer.it) {
		return // the player's (#1096): theirs to space, unless the safety net's due
	}
	if trailer.it.tcasRA.Load() {
		return // flying a TCAS RA: nothing until clear of conflict (#1672)
	}
	cs, oth := trailer.it.Tail, other(c, trailer.it.Tail)
	w.mu.Lock()
	// Levelled for this pair: one for an earlier conflict does not count
	// (live, EZY131 levelled for KLM185, then only slowed for OKGOZ).
	busy, leveled := now.Before(w.busy[cs]), w.leveled[cs+"/"+oth]
	w.mu.Unlock()
	if _, _, holding := trailer.it.arr.Holding(); busy || holding {
		return // a change is flown already: see it work
	}
	recheck := func() {
		w.mu.Lock()
		w.busy[cs] = now.Add(arrivalConflictRecheck)
		w.mu.Unlock()
	}
	// Level first: above the other, still descending to it — only well out:
	// closer in both are bound for the same final and must descend to it, so
	// height parts them for a moment only; there the trailer is slowed and
	// vectored instead (live, TVS251 told to stop descent behind a PC-24 at
	// 108 kt on the same ILS, then sent around on the final).
	var me, them *traffic.TrackedAircraft
	for _, a := range w.s.cc.world.Aircraft() {
		a := a
		switch a.Tail {
		case cs:
			me = &a
		case oth:
			them = &a
		}
	}
	// The level holds them apart only until the spacing behind is there:
	// in one sequence the separation is in trail, by speed and a vector
	// (level separation is for crossing traffic), so both are given.
	stopped := false
	if !leveled && trailer.e.DistanceToGoNM > arrivalLevelFromNM {
		w.mu.Lock()
		w.leveled[cs+"/"+oth] = true
		w.mu.Unlock()
		if me != nil && them != nil {
			level := math.Ceil((them.AltFt+arrivalLevelAboveFt)/500) * 500
			if me.AltFt >= level-200 {
				err := w.s.cc.do(func() error { return trailer.it.arr.StopDescent(level, arrivalLevelForNM) })
				if err == nil {
					w.s.cc.log.printf("%-6s conflict with %s: stop descent at %.0f ft (arrival on its STAR)", cs, oth, level)
					tx := w.marked(cs, traffic.StopDescent(traffic.PosApproach, cs, level, oth, w.s.cc.taOf(trailer.it.ICAO)))
					trailer.it.call(traffic.PosApproach, prioSeparation, func() { trailer.it.say(tx) })
					stopped = true
				} else {
					w.s.cc.log.printf("%-6s conflict with %s: stop descent refused: %v", cs, oth, err)
				}
			} else if hold, ok := holdAboveDescending(*me, *them); ok {
				// Level with it, or above it within the vertical minimum (not
				// below: the one ahead would descend through its level): the
				// trailer stops
				// its descent where it is and the one ahead, landing first,
				// descends away from it on its own STAR. Sent down under it
				// instead, the two only met lower down (live, OKCMB told 9000 ft
				// under CSA1305 at 10000 on merging STARs: 800 ft apart a few
				// minutes later). Never a climb for an arrival.
				err := w.s.cc.do(func() error { return trailer.it.arr.StopDescent(hold, arrivalLevelForNM) })
				if err == nil {
					w.s.cc.log.printf("%-6s conflict with %s: stop descent at %.0f ft, the one ahead descends away (arrival on its STAR)", cs, oth, hold)
					tx := w.marked(cs, traffic.StopDescent(traffic.PosApproach, cs, hold, oth, w.s.cc.taOf(trailer.it.ICAO)))
					trailer.it.call(traffic.PosApproach, prioSeparation, func() { trailer.it.say(tx) })
					stopped = true
				} else {
					w.s.cc.log.printf("%-6s conflict with %s: stop descent refused: %v", cs, oth, err)
				}
			}
		}
	}
	// Just slowed by the sequence and the conflict still minutes off: let
	// that speed work first (live, ENT1816 told 220 kt, then 210 kt three
	// seconds later).
	q.mu.Lock()
	absorbed := q.absorbed[cs]
	q.mu.Unlock()
	if !stopped && now.Sub(absorbed) < arrivalConflictRecheck && c.In > arrivalConflictSoon {
		recheck()
		return
	}
	q.mu.Lock()
	refused := q.refused[cs]
	q.mu.Unlock()
	if now.Sub(refused) < conflictRefusedWait {
		return // nothing approach can do for it yet (live: "slow refused" every 5 s)
	}
	// Slowed and vectored as far as it goes already, it is not held: holds
	// are for emergencies, weather and closures (the user). The level split
	// above and the next look keep them apart.
	mark := func(tx traffic.Transmission) traffic.Transmission { return w.marked(cs, tx) }
	err := q.approachSpace(trailer.it.ICAO, cs, spacingDelay(c, me), spacingWithinNM(c, me), mark)
	if err != nil {
		w.s.cc.log.printf("%-6s conflict with %s: slow refused: %v", cs, oth, err)
		q.mu.Lock()
		q.refused[cs] = now
		q.mu.Unlock()
		return
	}
	w.s.cc.log.printf("%-6s conflict with %s: loses time (arrival on its STAR)", cs, oth)
	recheck()
	w.mu.Lock()
	w.slowed[cs] = true
	w.mu.Unlock()
}

// An arrival in conflict with another below it stops its descent this far
// above it, for this far along its STAR.
const (
	arrivalLevelAboveFt = 1000.0
	// arrivalLevelWithFt: a trailer this little below the one ahead counts
	// as level with it; lower, its descent is not stopped under it.
	arrivalLevelWithFt = 200.0
	arrivalLevelForNM  = 20.0
	// arrivalLevelFromNM: the level is given only this far or more to go.
	arrivalLevelFromNM = 20.0
	// arrivalDescendMinFt: an arrival is sent down under another no lower
	// than this on its STAR.
	arrivalDescendMinFt = 4000.0
	// arrivalDescendingFpm: the one ahead descends away only going down at
	// least this fast.
	arrivalDescendingFpm = 300.0
)

// holdAboveDescending is where a trailer me, level with the one ahead or
// within the vertical minimum above it, stops its descent so the one ahead
// descends away from it: where it is, at or above the one ahead, only while
// that one is descending. Level (on its ILS intercept altitude) it never
// descends away, and the hold put under it was no separation (live, LKPR:
// DLH299 at 4800 ft told 4500 behind AFR971 level at 4600 ft on its 06
// intercept, 2.0 NM and 235 ft apart).
func holdAboveDescending(me, them traffic.TrackedAircraft) (float64, bool) {
	hold := math.Floor(me.AltFt/100) * 100
	if me.AltFt < them.AltFt-arrivalLevelWithFt || hold < arrivalDescendMinFt {
		return 0, false
	}
	if them.VSFpm > -arrivalDescendingFpm || hold < them.AltFt {
		return 0, false
	}
	return hold, true
}

// other is the other aircraft of conflict c.
func other(c traffic.Conflict, cs string) string {
	if c.A == cs {
		return c.B
	}
	return c.A
}

// restoreRoute sends cs on the route it had before it was stopped, from
// where it is now.
func (w *conflictWatch) restoreRoute(cs string, st stoppedLevel, aircraft []traffic.TrackedAircraft) error {
	var a traffic.TrackedAircraft
	for _, x := range aircraft {
		if x.Tail == cs {
			a = x
		}
	}
	if a.ObjectID == 0 {
		return errors.New("not seen")
	}
	route := append([]traffic.RoutePoint{{Position: a.Position, AltFt: a.AltFt, Kts: a.GroundKts}}, traffic.ProfileAhead(a.Position, st.planned)...)
	if it := w.s.cc.byTail(cs); it != nil && it.dep != nil && it.object() == a.ObjectID {
		return w.s.cc.do(func() error { return it.dep.Reroute(route) })
	}
	w.s.mu.Lock()
	var e *enrouteAC
	for _, x := range w.s.enroute {
		if x.objectID == a.ObjectID {
			e = x
		}
	}
	w.s.mu.Unlock()
	if e == nil {
		return errors.New("not ours")
	}
	_, wps, err := traffic.EnrouteStart(route)
	if err != nil {
		return err
	}
	if err := w.s.cc.do(func() error { return w.s.cc.sim.SetRoute(e.objectID, wps) }); err != nil {
		return err
	}
	w.s.mu.Lock()
	e.route = route
	w.s.mu.Unlock()
	return nil
}

// engaged reports that cs has to do with a conflict (#785): predicted in
// one now, flying a resolution, slowed, held level or stopped for traffic,
// or resolved within engagedAfter. A sequencer shortcut is not for it:
// shortening its way undoes the resolution (live, TVS979 sent direct
// RATEV 30 s after it was slowed for THY319; they closed to 0.7 NM).
func (w *conflictWatch) engaged(cs string, now time.Time) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, c := range w.now {
		if c.A == cs || c.B == cs {
			return true
		}
	}
	if until, ok := w.busy[cs]; ok && now.Before(until.Add(engagedAfter)) {
		return true
	}
	_, stopped := w.stopped[cs]
	for p := range w.leveled {
		if strings.HasPrefix(p, cs+"/") {
			return true
		}
	}
	return w.slowed[cs] || stopped
}

// engagedAfter: an aircraft counts as engaged this long after its
// resolution is flown.
const engagedAfter = 3 * time.Minute

// conflictRefusedWait: an arrival approach could do nothing for in a
// conflict is not asked again for this long.
const conflictRefusedWait = 2 * time.Minute

// forget drops what the watch remembers of a call sign, spawned again as a
// new flight (#75, #85).
func (w *conflictWatch) forget(tail string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.busy, tail)
	delete(w.slowed, tail)
	delete(w.asked, tail)
	for p := range w.leveled {
		if a, b, _ := strings.Cut(p, "/"); a == tail || b == tail {
			delete(w.leveled, p)
		}
	}
	delete(w.stopped, tail)
	delete(w.netHolds, tail)
	for k := range w.informed {
		if strings.Contains(k, tail) {
			delete(w.informed, k) // by pair
		}
	}
}

// A climb or descent stopped for traffic resumes once moving apart and
// resumeApartNM beyond the terminal minimum, or, its change run out,
// resumeTimedNM beyond it (or the traffic gone): at the minimum itself it
// met the traffic again at once.
const (
	resumeApartNM = 2.0
	resumeTimedNM = 1.0
)

// spacingDelay is what the trailer of conflict c loses to be in trail
// behind the other: the lateral minimum and a mile more, at its speed
// (half a minute to three).
func spacingDelay(c traffic.Conflict, me *traffic.TrackedAircraft) time.Duration {
	kts := spacingKts(me)
	d := time.Duration((c.MinNM + 1 - c.ClosestNM) / kts * float64(time.Hour))
	return min(max(d, 30*time.Second), 3*time.Minute)
}

// spacingWithinNM is how far along its route the trailer of conflict c
// still flies before the minima are lost: the time is lost before that.
func spacingWithinNM(c traffic.Conflict, me *traffic.TrackedAircraft) float64 {
	in := c.In
	if in <= 0 {
		in = c.ClosestIn
	}
	return spacingKts(me) * in.Hours()
}

// spacingKts is the trailer's ground speed, else the STAR speed.
func spacingKts(me *traffic.TrackedAircraft) float64 {
	if me != nil && me.GroundKts > 60 {
		return me.GroundKts
	}
	return traffic.ProcedureSpeedKts
}

// changedBefore reports whether every one of cs given a change for a
// conflict (and still flying it) was given it conflictRecheckAfter or more
// before now, and one was: time enough to see it is not working. w.mu held.
func (w *conflictWatch) changedBefore(now time.Time, cs ...string) bool {
	some := false
	for _, c := range cs {
		if !now.Before(w.busy[c]) {
			continue // not flying a change
		}
		at, ok := w.changed[c]
		if !ok || now.Sub(at) < conflictRecheckAfter {
			return false
		}
		some = true
	}
	return some
}

// crossInstead resolves conflict c with a crossing restriction on the SID
// of a departure of ours climbing in it (climbRestriction), said by the
// departure radar; false when neither is one or no fix will do.
func (w *conflictWatch) crossInstead(now time.Time, c traffic.Conflict, aircraft []traffic.TrackedAircraft, departed func(traffic.TrackedAircraft) *controlled) bool {
	for _, a := range aircraft {
		if a.Tail != c.A && a.Tail != c.B || a.VSFpm < 300 {
			continue
		}
		it := departed(a)
		if it == nil || !w.mayAct(it) { // the player's (#1096), unless the safety net's due
			continue
		}
		if it.tcasRA.Load() { // nothing over an RA (#1669)
			continue
		}
		w.mu.Lock()
		busy := now.Before(w.busy[a.Tail])
		w.mu.Unlock()
		if busy {
			continue
		}
		it.mu.Lock()
		ft := it.radarFt
		it.mu.Unlock()
		if ft <= 0 {
			ft = departureClimbFt
		}
		fix, below, route, ok := it.climbRestriction(ft)
		if !ok {
			continue
		}
		if err := w.s.cc.do(func() error { return it.dep.Reroute(route) }); err != nil {
			continue
		}
		tx := w.marked(it.Tail, traffic.CrossAt(traffic.PosDeparture, it.Tail, fix, below, w.s.cc.taOf(it.ICAO), false))
		w.s.cc.log.printf("%-6s conflict: cross %s at or below %.0f ft, clear of %s", it.Tail, fix, below, otherOf(c, it.Tail))
		w.mu.Lock()
		w.busy[it.Tail] = now.Add(conflictLookAhead)
		w.changed[it.Tail] = now
		w.mu.Unlock()
		w.s.cc.callAt(it.ICAO, traffic.PosDeparture, it.Tail, prioSeparation, func() { w.s.cc.radio.Transmit(it.ICAO, tx) })
		return true
	}
	return false
}

// conflictEdge: a conflict lost and closest within this of the
// look-ahead's end is left for the next look.
const conflictEdge = 20 * time.Second

// A conflict between aircraft not separated where they are (VFR in D, E,
// G) closer than vfrAvoidNM and vfrAvoidFt at its closest point is
// resolved as one that needs separation (vfrNearMiss).
const (
	vfrAvoidNM = 1.0
	vfrAvoidFt = 500.0
)

// separationLost: c is one to report as lost separation. Not separated where
// they are (VFR in D, E, G) there is none to lose, unless they nearly meet
// (live, LKTC: two VFR logged at 3.0 NM, 1001 ft, #1314).
func separationLost(needed bool, c traffic.Conflict) bool {
	return needed || vfrNearMiss(c)
}

// vfrNearMiss reports whether c would bring two aircraft within
// vfrAvoidNM and vfrAvoidFt.
func vfrNearMiss(c traffic.Conflict) bool {
	return c.ClosestNM < vfrAvoidNM && c.VerticalFt < vfrAvoidFt
}
