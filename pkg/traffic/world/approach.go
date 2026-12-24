package world

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// Approach control on the map (#396): the controller's actions on an
// arrival in the landing sequence.
//
//	POST /api/approach/{icao}/{callsign}/{action}
//
// up, down: a place earlier or later in the landing order (kept);
// hold: hold now at the STAR's hold fix, on the stack; release: leave the
// hold; slow: lose another minute by speed and stretching; direct: direct
// to the join point on the final; heading: fly a magnetic heading off the route
// (#1414), turning left or right if told ({"turn":"left"}); climb: climb to
// a level and maintain it ({"ft":5000}); goaround: go around. On a staffed
// approach, speed, heading, climb and descend work on an arrival still en
// route too (#1419, enroute_told.go).

// unsequencedActions are the approach actions an arrival not (yet) in the
// sequence can be given: direct only to a point, joining the final needs a runway.
var unsequencedActions = []string{"speed", "heading", "descend", "climb", "direct"}

// approachSlowBy is what one "slow" asks the arrival to lose.
const approachSlowBy = time.Minute

// errNothingToSlow: an arrival told to lose time flies as slow and as long
// a way as it can already (AbsorbDelay changed nothing).
var errNothingToSlow = errors.New("nothing more to slow")

// entryOf is callsign's sequencer at icao and its entry in the sequence.
func (q *sequences) entryOf(icao, callsign string) (*traffic.ApproachSequencer, traffic.SequenceEntry, bool) {
	q.mu.Lock()
	var seqs []*traffic.ApproachSequencer
	for k, s := range q.seq {
		if i, _, _ := strings.Cut(k, " "); i == icao {
			seqs = append(seqs, s)
		}
	}
	q.mu.Unlock()
	for _, s := range seqs {
		for _, e := range s.Sequence() {
			if e.Callsign == callsign {
				return s, e, true
			}
		}
	}
	return nil, traffic.SequenceEntry{}, false
}

// approachAction does action for callsign at icao, and says it as ATC.
func (q *sequences) approachAction(icao, callsign, action string) error {
	return q.approachActionAt(icao, callsign, action, nil, 0, 0)
}

// approachActionAt is approachAction with a position picked on the map
// (#443): "direct" to it (a fix near it, else a vector), "holdat" a hold
// there.
func (q *sequences) approachActionAt(icao, callsign, action string, at *airport.LatLon, kts, ft float64) error {
	return q.approachDo(icao, callsign, action, at, kts, ft, spacing{})
}

// spacing is a "slow" for spacing behind another arrival: delay lost
// within the next withinNM of its route (AbsorbWithin); zero: a minute
// anywhere on its STAR.
type spacing struct {
	delay    time.Duration
	withinNM float64
	// mark: what is said for it, as the conflict watch marks it (the
	// safety net, #1096); nil as it is.
	mark func(traffic.Transmission) traffic.Transmission
	// expedite: a descent or a speed told to hurry, a descent only through
	// throughFt if set (#1331).
	expedite bool
	// heading: the magnetic heading of action "heading", 1 to 360.
	heading   float64
	throughFt float64
	// present: action "heading" is "continue present heading", the one it
	// flies; fix: action "direct" is to this fix of its route, by name.
	present bool
	fix     string
	// turn: action "heading" turns this way, traffic.TurnLeft or
	// traffic.TurnRight; "" the shorter turn.
	turn string
}

// approachSpace has callsign lose delay within withinNM, before it meets
// the arrival ahead, what it is told passed through mark (nil none).
func (q *sequences) approachSpace(icao, callsign string, delay time.Duration, withinNM float64, mark func(traffic.Transmission) traffic.Transmission) error {
	return q.approachDo(icao, callsign, "slow", nil, 0, 0, spacing{delay: delay, withinNM: withinNM, mark: mark})
}

// approachDo is approachActionAt, a "slow" for spacing with sp.
func (q *sequences) approachDo(icao, callsign, action string, at *airport.LatLon, kts, ft float64, sp spacing) error {
	// En route, on a staffed approach: flown on its plan (#1419).
	if done, err := q.enrouteAction(icao, callsign, action, kts, ft, sp); done {
		return err
	}
	s, e, ok := q.entryOf(icao, callsign)
	if !ok {
		// Radar instructions need no place in the landing order (#1414).
		it := q.cc.byTail(callsign)
		if it == nil || it.arr == nil || !slices.Contains(unsequencedActions, action) || action == "direct" && at == nil {
			return traffic.ErrNotSequenced
		}
	}
	switch action {
	case "up", "down":
		places := -1
		if action == "down" {
			places = 1
		}
		if err := s.Move(callsign, places); err != nil {
			return err
		}
		q.cc.log.printf("%-6s approach: moved %s in the sequence to %s", callsign, action, s.Runway())
		return nil
	}
	it := q.cc.byTail(callsign)
	if it == nil || it.arr == nil {
		return errors.New("not one of our arrivals")
	}
	if it.tcasRA.Load() {
		return errFlyingRA
	}
	// Going around with the tower, not handed back: approach has nothing to
	// say to it yet (live, CSA1958 told "number 4, reduce speed to 210
	// knots" by the conflict watch 12 s into its go-around).
	it.mu.Lock()
	withTower := it.atc == traffic.PosTower
	it.mu.Unlock()
	if withTower && it.circuit == nil && action != "goaround" && len(it.arr.ProcedureRoute()) > 0 {
		return errors.New("going around with the tower: approach takes it once handed over")
	}
	// send is cc.do, refused if an RA has begun by then (#1669).
	send := func(f func() error) error { return q.cc.do(unlessRA(&it.tcasRA, f)) }
	// What it was told, for its card and the map (#443).
	told, toldAt := "", at
	defer func() {
		if told == "" {
			return
		}
		it.mu.Lock()
		it.view.Instruction, it.view.InstructionAt = told, toldAt
		it.mu.Unlock()
	}()
	switch action {
	case "speed":
		// A speed for the rest of the STAR; 0 resumes normal speed.
		now, id := 0.0, it.object()
		for _, a := range q.cc.world.Aircraft() {
			if a.ObjectID == id {
				now = a.GroundKts
			}
		}
		var set float64
		if err := send(func() (err error) { set, err = it.arr.AssignSpeed(kts); return err }); err != nil {
			return err
		}
		if kts > 0 {
			said := traffic.SpeedAssigned(callsign, set, now)
			if sp.expedite {
				said = traffic.Expedited(said, "")
			}
			it.say(said)
			told = fmt.Sprintf("speed %.0f kt", set)
		} else {
			it.say(traffic.SpeedAssigned(callsign, 0, now))
			told = "normal speed"
		}
		q.cc.log.printf("%-6s approach: %s (on the map)", callsign, told)
	case "hold":
		if _, _, holding := it.arr.Holding(); holding {
			return traffic.ErrHolding
		}
		if err := q.enterHold(q.cc.clock.Now(), icao, it, e, max(e.Delay, 2*time.Minute), send); err != nil {
			return err
		}
	case "release":
		h, _, holding := it.arr.Holding()
		if !holding {
			return traffic.ErrNotHolding
		}
		q.mu.Lock()
		held, was := q.conflictHeld[callsign]
		delete(q.conflictHeld, callsign) // a controller's hold (holdat) too
		q.mu.Unlock()
		if err := q.leaveHold(icao, it, h, e, send); errors.Is(err, errFlyingRA) {
			if was {
				q.mu.Lock()
				q.conflictHeld[callsign] = held
				q.mu.Unlock()
			}
			return err
		}
		told = "left the hold"
	case "joinfinal":
		// Join the final where a point picked on the map lies along it.
		if at == nil {
			return errors.New("joinfinal needs a point")
		}
		var nm float64
		var v traffic.Vector
		if err := send(func() (err error) { nm, v, err = it.arr.JoinFinal(*at); return err }); err != nil {
			return err
		}
		it.say(traffic.Vectored(callsign, v, q.cc.magVar(icao)))
		told = fmt.Sprintf("join the final at %.0f NM, heading %03.0f", nm, v.HeadingDeg)
		q.cc.log.printf("%-6s approach: join the final at %.0f NM (on the map)", callsign, nm)
	case "holdat":
		if at == nil {
			return errors.New("holdat needs a position")
		}
		if _, _, holding := it.arr.Holding(); holding {
			return traffic.ErrHolding
		}
		it.mu.Lock()
		pos, id := it.view.Position, it.objectID
		it.mu.Unlock()
		alt := 0.0
		for _, a := range q.cc.world.Aircraft() {
			if a.ObjectID == id {
				pos, alt = a.Position, a.AltFt
			}
		}
		name, fix := q.pointName(it, *at)
		h := traffic.Hold{Ident: name, Fix: fix, InboundTrue: calc.BearingDegrees(pos.Lat, pos.Lon, fix.Lat, fix.Lon)}
		altFt := math.Max(holdBaseFt, math.Floor(alt/1000)*1000) // its level, not up
		var entry traffic.HoldEntry
		if err := send(func() (err error) { entry, err = it.arr.EnterHold(h, altFt); return err }); err != nil {
			return err
		}
		q.mu.Lock()
		q.conflictHeld[callsign] = conflictHold{at: q.cc.clock.Now(), manual: true}
		q.mu.Unlock()
		it.say(traffic.HoldAt(callsign, name, entry, altFt, q.cc.clock.Now().Add(10*time.Minute), q.cc.taOf(icao)))
		told, toldAt = fmt.Sprintf("hold at %s, %.0f ft", name, altFt), &fix
		q.cc.log.printf("%-6s approach: hold at %s, %.0f ft (on the map)", callsign, name, altFt)
	case "slow":
		var a traffic.Absorption
		if err := send(func() (err error) {
			if sp.withinNM > 0 {
				a, err = it.arr.AbsorbWithin(sp.delay, sp.withinNM)
				return err
			}
			a, err = it.arr.AbsorbDelay(approachSlowBy)
			return err
		}); err != nil {
			return err
		}
		if a == (traffic.Absorption{}) {
			return errNothingToSlow // as slow and as long as it goes already
		}
		// The player's Slow that changes neither its speed nor its track: only
		// time left for a hold, nothing flown (#1762 b: SWR892 took ten, its
		// delay 3m50s throughout).
		if sp.delay == 0 && sp.withinNM == 0 && a.SpeedKts == 0 && a.ExtraNM == 0 {
			return errNothingToSlow
		}
		// The number once, as the sequence says it (live, AFR850 heard
		// "number 4" from a conflict that only stretched its route).
		if say, n := q.sequenceCall(q.cc.clock.Now(), callsign, e.Number, a.SpeedKts); say && (n > 0 || a.SpeedKts > 0) {
			tx := traffic.Sequenced(callsign, n, 0, a)
			if numberOnly(tx) {
				// No speed to give, its route stretched or the time left
				// to lose: a number alone is not a call, it goes with the
				// next instruction as the sequence's does (#1428; nightly
				// v0.199.0: "Ryanair 5E, number 4").
				q.unsayNumber(callsign, n)
				break
			}
			if n > 0 && q.spacingTold(callsign) {
				tx = traffic.SpacingTold(tx)
			}
			if sp.mark != nil {
				tx = sp.mark(tx)
			}
			// In radio order: after its arrival clearance (live, TVS554 told to
			// slow 21 s before it was cleared its STAR).
			it.call(traffic.PosApproach, prioApproach, func() { it.say(tx) })
		}
	case "direct":
		if sp.fix != "" {
			// To a fix of its route ahead, by name ("proceed direct OKLUK").
			var fix string
			if err := send(func() (err error) { fix, err = it.arr.DirectToFix(sp.fix); return err }); err != nil {
				return err
			}
			it.say(traffic.ClearedDirectTo(traffic.PosApproach, callsign, fix))
			told = "direct " + fix
			it.mu.Lock()
			for _, f := range it.fixes {
				if f.Ident == fix {
					p := f.LatLon
					toldAt = &p
				}
			}
			it.mu.Unlock()
			q.cc.log.printf("%-6s approach: direct %s", callsign, fix)
			break
		}
		if at != nil {
			// To a point picked on the map: a fix near it, else a vector.
			var fix string
			var v traffic.Vector
			if err := send(func() (err error) { fix, v, err = it.arr.DirectTo(*at); return err }); err != nil {
				return err
			}
			if fix != "" {
				it.say(traffic.ClearedDirectTo(traffic.PosApproach, callsign, fix))
				told = "direct " + fix
			} else {
				it.say(traffic.Vectored(callsign, v, q.cc.magVar(icao)))
				told = fmt.Sprintf("heading %03.0f to the point, then own navigation", v.HeadingDeg)
			}
			q.cc.log.printf("%-6s approach: direct %s (on the map)", callsign, map[bool]string{true: fix, false: "a point, on a vector"}[fix != ""])
			break
		}
		if err := send(it.arr.DirectToJoin); err != nil {
			return err
		}
		it.say(traffic.DirectToFinal(callsign, q.numberToSay(q.cc.clock.Now(), callsign, e.Number)))
		told = "direct to the final"
	case "heading":
		if sp.present {
			// Continue present heading: the one it flies, off its route.
			hdg, ok, id := 0.0, false, it.object()
			for _, a := range q.cc.world.Aircraft() {
				if a.ObjectID == id && id != 0 {
					hdg, ok = a.Heading, true
				}
			}
			if !ok {
				return errors.New("present heading: not in the air yet")
			}
			mv := q.cc.magVar(icao)
			var v traffic.Vector
			if err := send(func() (err error) { v, err = it.arr.FlyHeading(hdg); return err }); err != nil {
				return err
			}
			said := traffic.HeadingSaid(v.HeadingDeg, mv)
			it.say(traffic.PresentHeading(traffic.PosApproach, callsign, said))
			told = "present heading " + said
			q.cc.log.printf("%-6s approach: %s", callsign, told)
			break
		}
		if sp.heading < 1 || sp.heading > 360 {
			return errors.New("heading needs a magnetic heading, 1 to 360")
		}
		mv := q.cc.magVar(icao)
		var v traffic.Vector
		if err := send(func() (err error) { v, err = it.arr.FlyHeadingTurn(sp.heading-mv, sp.turn); return err }); err != nil {
			return err
		}
		it.say(traffic.Vectored(callsign, v, mv))
		told = "heading " + traffic.HeadingSaid(v.HeadingDeg, mv)
		if sp.turn != "" {
			told = "turn " + sp.turn + " " + told
		}
		q.cc.log.printf("%-6s approach: %s", callsign, told)
	case "descend":
		// A level on its STAR (#1164): only down, from where it is.
		if ft <= 0 {
			return errors.New("descend needs a level in feet")
		}
		alt, gs, id := 0.0, 0.0, it.object()
		for _, a := range q.cc.world.Aircraft() {
			if a.ObjectID == id {
				alt, gs = a.AltFt, a.GroundKts
			}
		}
		if alt > 0 && ft >= alt-100 {
			return fmt.Errorf("at %.0f ft: %.0f ft is no descent", alt, ft)
		}
		if t := sp.throughFt; t > 0 && (t <= ft || alt > 0 && t >= alt) {
			return fmt.Errorf("at %.0f ft, descending to %.0f ft: %.0f ft is not on the way", alt, ft, t)
		}
		fast := sp.throughFt
		if sp.expedite && fast == 0 {
			fast = ft
		}
		if err := send(func() error { return it.arr.DescendExpedited(alt, ft, fast, gs) }); err != nil {
			return err
		}
		ta := q.cc.taOf(icao)
		said := traffic.Descend(traffic.PosApproach, callsign, ft, ta)
		told = "descend to " + traffic.LevelSaidAbove(ft, ta)
		if sp.expedite {
			said = traffic.Expedited(said, throughSaid(sp.throughFt, ta))
			told = "expedite " + told
		}
		it.say(said)
		q.cc.log.printf("%-6s approach: %s (on the map)", callsign, told)
	case "climb":
		// Climb and maintain (#91 VECTOR.PRO): up from where it is, a
		// level its STAR is then flown at until told to descend.
		if ft <= 0 {
			return errors.New("climb needs a level in feet")
		}
		alt, gs, id := 0.0, 0.0, it.object()
		for _, a := range q.cc.world.Aircraft() {
			if a.ObjectID == id {
				alt, gs = a.AltFt, a.GroundKts
			}
		}
		if alt > 0 && ft <= alt+100 {
			return fmt.Errorf("at %.0f ft: %.0f ft is no climb", alt, ft)
		}
		if t := sp.throughFt; t > 0 && (t >= ft || alt > 0 && t <= alt) {
			return fmt.Errorf("at %.0f ft, climbing to %.0f ft: %.0f ft is not on the way", alt, ft, t)
		}
		fast := sp.throughFt
		if sp.expedite && fast == 0 {
			fast = ft
		}
		if err := send(func() error { return it.arr.ClimbExpedited(alt, ft, fast, gs) }); err != nil {
			return err
		}
		ta := q.cc.taOf(icao)
		said := traffic.Climb(traffic.PosApproach, callsign, ft, ta)
		told = "climb to " + traffic.LevelSaidAbove(ft, ta)
		if sp.expedite {
			said = traffic.Expedited(said, throughSaid(sp.throughFt, ta))
			told = "expedite " + told
		}
		it.say(said)
		q.cc.log.printf("%-6s approach: %s (on the map)", callsign, told)
	case "goaround":
		// On the connection's goroutine, as every SimConnect call.
		if err := send(func() error { return it.act("goaround", 0) }); err != nil {
			return err
		}
		it.say(it.goAround(""))
		q.s.st.mu.Lock()
		tw := q.s.st.towers
		q.s.st.mu.Unlock()
		if tw != nil {
			tw.forgetLanding(callsign) // a new approach, a new landing clearance (#486)
		}
	default:
		return errors.New("unknown action " + action)
	}
	if r := it.arr.ProcedureRoute(); len(r) > 0 {
		it.mu.Lock()
		it.approach = r
		it.mu.Unlock()
	}
	return nil
}

func registerApproach(mux *http.ServeMux, st *state) {
	mux.HandleFunc("POST /api/approach/{icao}/{callsign}/{action}", func(w http.ResponseWriter, r *http.Request) {
		st.mu.Lock()
		q := st.sequences
		st.mu.Unlock()
		if q == nil {
			http.Error(w, "not connected", http.StatusServiceUnavailable)
			return
		}
		// Network play (#511): only the position working it.
		if as := positionOf(r); q.cc != nil {
			if it := q.cc.byTail(r.PathValue("callsign")); it != nil && !mayClear(as, it) {
				http.Error(w, it.Tail+" is not on your frequency ("+as+")", http.StatusForbidden)
				return
			}
			if q.enrouteForbidden(as, strings.ToUpper(r.PathValue("icao")), r.PathValue("callsign")) {
				http.Error(w, r.PathValue("callsign")+" is approach's ("+as+")", http.StatusForbidden)
				return
			}
		}
		// A position picked on the map (#443): {"lat":…,"lon":…}.
		var at *airport.LatLon
		var body struct {
			Lat, Lon *float64
			Kts      float64 // speed: the speed, 0 normal speed
			Ft       float64 // descend, climb: the level, feet (#1164)
			Heading  float64 // heading: magnetic, 1 to 360 (#1414)
			// heading: "left" or "right", the way to turn; "" the shorter turn.
			Turn string
			// descend, climb, speed: told to hurry; a descent or a climb only through ThroughFt (#1331).
			Expedite  bool
			ThroughFt float64
			// heading: continue present heading; direct: to this fix of its
			// route ahead, by name.
			Present bool
			Fix     string
		}
		if json.NewDecoder(r.Body).Decode(&body) == nil && body.Lat != nil && body.Lon != nil {
			at = &airport.LatLon{Lat: *body.Lat, Lon: *body.Lon}
		}
		turn, err := traffic.ParseTurn(body.Turn)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		err = q.approachDo(strings.ToUpper(r.PathValue("icao")), r.PathValue("callsign"), r.PathValue("action"), at, body.Kts, body.Ft,
			spacing{expedite: body.Expedite || body.ThroughFt > 0, throughFt: body.ThroughFt, heading: body.Heading,
				present: body.Present, fix: strings.ToUpper(strings.TrimSpace(body.Fix)), turn: turn})
		switch {
		case errors.Is(err, traffic.ErrNotSequenced):
			http.Error(w, err.Error(), http.StatusNotFound)
		case err != nil:
			http.Error(w, err.Error(), http.StatusConflict)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	})
}

// pointName names a point picked on the map as ATC says it (#443): a fix
// of its procedure within traffic.PointSnapNM (and that fix's position),
// else so many miles from the nearest one ("5 miles east of VLM").
func (q *sequences) pointName(it *controlled, p airport.LatLon) (string, airport.LatLon) {
	best, bestNM := airFix{}, math.Inf(1)
	it.mu.Lock()
	fixes := it.fixes
	it.mu.Unlock()
	for _, f := range fixes {
		if d := calc.HaversineNM(p.Lat, p.Lon, f.Lat, f.Lon); d < bestNM {
			best, bestNM = f, d
		}
	}
	if best.Ident == "" {
		return fmt.Sprintf("%.3f %.3f", p.Lat, p.Lon), p
	}
	if bestNM <= traffic.PointSnapNM {
		return best.Ident, best.LatLon
	}
	dirs := []string{"north", "north-east", "east", "south-east", "south", "south-west", "west", "north-west"}
	brg := calc.BearingDegrees(best.Lat, best.Lon, p.Lat, p.Lon)
	return fmt.Sprintf("%.0f miles %s of %s", math.Round(bestNM), dirs[int(math.Mod(brg+22.5, 360)/45)], best.Ident), p
}
