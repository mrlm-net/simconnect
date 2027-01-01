package world

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/nav"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// The landing sequence on the map (#390): an approach sequencer per airport
// and arrival runway, fed every second with our arrivals (controlled on
// their STAR and approach, or en route to it) and, respected, the other
// traffic arriving there.
//
//	GET /api/sequence?icao=LKPR — the runways and their sequences

type sequences struct {
	cc *controlCenter
	s  *scheduler

	mu   sync.Mutex
	seq  map[string]*traffic.ApproachSequencer // by "ICAO runway"
	cond map[string]traffic.ApproachConditions // the conditions last logged, by sequencer
	// gapCould: whether an arrival of each sequencer could still lose a
	// departure gap, at its last pass (#1780).
	gapCould map[string]bool
	// absorbed: when each arrival last got a delay to absorb (#391).
	absorbed map[string]time.Time
	// refused: when approach could not resolve a conflict for an arrival
	// (not on a procedure: on the approach, or a real one off a STAR); not
	// asked again for conflictRefusedWait.
	refused map[string]time.Time
	// closedHolds: arrivals held or diverting for a closed airport (closures.go).
	closedHolds map[string]*closedHold
	// stacks: the holding stacks by airport and fix (#392).
	stacks map[string]*traffic.HoldStack
	// slowedFinal: when an arrival closing up on the final was told to fly
	// its final approach speed; brokeOff: sent around early for spacing.
	slowedFinal map[string]time.Time
	// finalDogLeg: an arrival on an injected final given its dog-leg
	// off it, or looked at for one (finalSpeedForGap).
	finalDogLeg map[string]bool
	brokeOff    map[string]bool
	// circuitWide: VFR circuit arrivals allowed CircuitWideExtendNM;
	// circuitFull: extended as far as they may and still early, planned
	// at their own time (Fixed) so the ones behind take the rest
	// (circuitShort).
	circuitWide, circuitFull map[string]bool
	// seqSaid: the last number and speed each arrival was told, and when:
	// nothing is said again unless one changed, and the number only once
	// an approach (live, AUA529 heard "number 2" with every call).
	seqSaid map[string]seqSaid
	// shortcutAt: when each arrival was last looked at for a shortcut.
	shortcutAt map[string]time.Time
	// noShortcut: why each arrival's last shortcut did not fit, logged on change.
	noShortcut map[string]string
	// seenAt: when each arrival joined the sequence (settling).
	seenAt map[string]time.Time
	// fixesAhead: each arrival's named fixes ahead at the last tick, for
	// the merge points a shortcut keeps (#788).
	fixesAhead map[string][]traffic.FixAhead
	// conflictHeld: arrivals holding for a conflict with another (the
	// conflict watch, #455): the sequence does not release them, however
	// small their delay, before conflictHoldMin has passed and inConflict
	// no longer predicts the pair to lose separation.
	conflictHeld map[string]conflictHold
	// changeGone: by runway end, when the other end's last departure was
	// last seen going after a runway change (runwayChangeGap); changeBy
	// when they all should have gone, set once at the change.
	changeGone map[string]time.Time
	changeBy   map[string]time.Time
	// oppGaps: by runway end, the gap planned in its arrivals for the
	// departures off its other end (oppositeGap, #1728).
	oppGaps map[string]*oppositePlan
	// playerGaps: by runway end, who the gap for the user aircraft coming
	// in to the other end is for, as last logged (player_opposite.go).
	playerGaps map[string]string
	// playerBreaks: by call sign, an arrival on its final looked at for a
	// break-off for the user aircraft (playerBreakOff), once.
	playerBreaks map[string]bool
	// depHeld: by runway end, the departures waiting there, held at their
	// most for depSlotsHold (heldSlots).
	depHeld map[string]heldCount
	// slowed: the arrivals told a speed for spacing (absorb), given their
	// normal speed back once the sequence no longer needs it (resumeSpeed).
	slowed map[string]float64 // the speed told (kt)
	// slowedAt: when each was last told a slower speed (speedWait).
	slowedAt   map[string]time.Time
	inConflict func(a, b string) bool
	// engaged: an aircraft in or just out of a conflict resolution gets no
	// shortcut (#785).
	engaged func(cs string, now time.Time) bool
}

type conflictHold struct {
	other string
	at    time.Time
	// manual: told by a controller to hold (#443): until released.
	manual bool
}

// conflictHoldMin is the least an arrival holds for a conflict.
const conflictHoldMin = 2 * time.Minute

// keepHolding reports that arrival cs holds for a conflict that is not
// over yet (conflictHeld); one that is over is forgotten.
func (q *sequences) keepHolding(now time.Time, cs string) bool {
	q.mu.Lock()
	h, ok := q.conflictHeld[cs]
	q.mu.Unlock()
	if !ok {
		return false
	}
	if h.manual {
		return true
	}
	if now.Sub(h.at) < conflictHoldMin || q.inConflict != nil && q.inConflict(cs, h.other) {
		return true
	}
	q.mu.Lock()
	delete(q.conflictHeld, cs)
	q.mu.Unlock()
	return false
}

func newSequences(cc *controlCenter, s *scheduler) *sequences {
	return &sequences{cc: cc, s: s, seq: map[string]*traffic.ApproachSequencer{}, cond: map[string]traffic.ApproachConditions{}, absorbed: map[string]time.Time{}, refused: map[string]time.Time{}, stacks: map[string]*traffic.HoldStack{},
		slowedFinal: map[string]time.Time{}, brokeOff: map[string]bool{}, circuitWide: map[string]bool{}, circuitFull: map[string]bool{}, seqSaid: map[string]seqSaid{}, shortcutAt: map[string]time.Time{}, noShortcut: map[string]string{}, seenAt: map[string]time.Time{}, conflictHeld: map[string]conflictHold{}}
}

// at is icao's landing sequences by runway.
func (q *sequences) at(icao string) map[string][]traffic.SequenceEntry {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := map[string][]traffic.SequenceEntry{}
	for k, s := range q.seq {
		if i, rwy, _ := strings.Cut(k, " "); i == icao {
			out[rwy] = s.Sequence()
		}
	}
	return out
}

// rejoin sequences an arrival at icao afresh after a go-around (#394).
func (q *sequences) rejoin(icao, tail string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	// A new approach: slowed and broken off afresh if need be.
	delete(q.slowedFinal, tail)
	delete(q.finalDogLeg, tail)
	delete(q.brokeOff, tail)
	delete(q.slowed, tail)
	delete(q.slowedAt, tail)
	delete(q.circuitWide, tail)
	delete(q.circuitFull, tail)
	delete(q.seqSaid, tail) // a new approach: its number is told again
	delete(q.absorbed, tail)
	for k, s := range q.seq {
		if i, _, _ := strings.Cut(k, " "); i == icao {
			s.Rejoin(tail)
		}
	}
}

// sequencer is the sequencer of an airport's runway, created on first use.
func (q *sequences) sequencer(icao, runway string) *traffic.ApproachSequencer {
	q.mu.Lock()
	defer q.mu.Unlock()
	k := icao + " " + runway
	if s := q.seq[k]; s != nil {
		return s
	}
	s := traffic.NewApproachSequencer(runway, traffic.SequencerOptions{MinSpacingNM: sepMinNM, OnChange: func(c traffic.SequenceChange) {
		e := c.Entry
		if e.Runway != "" {
			return // the adjacent final's: logged by its own sequence
		}
		switch {
		case c.Gone:
			q.cc.log.printf("%-6s sequence %s %s: out of the sequence", e.Callsign, icao, c.Runway)
		case c.Previous == 0:
			q.cc.log.printf("%-6s sequence %s %s: number %d%s, %.0f NM to go, delay %s", e.Callsign, icao, c.Runway, e.Number, behind(e), e.DistanceToGoNM, e.Delay.Round(time.Second))
		case c.Previous != e.Number:
			// A new place: from where, and whether it was fixed (live, LKPR:
			// OKXNU, gone around, number 1 with no delay, why not logged).
			fixed := ""
			if e.Fixed {
				fixed = ", fixed"
			}
			q.cc.log.printf("%-6s sequence %s %s: number %d (was %d)%s, %.1f NM to go%s, delay %s", e.Callsign, icao, c.Runway, e.Number, c.Previous, behind(e), e.DistanceToGoNM, fixed, e.Delay.Round(time.Second))
		default:
			q.cc.log.printf("%-6s sequence %s %s: number %d (was %d)%s, delay %s", e.Callsign, icao, c.Runway, e.Number, c.Previous, behind(e), e.Delay.Round(time.Second))
		}
	}})
	q.seq[k] = s
	return s
}

func behind(e traffic.SequenceEntry) string {
	if e.Leader == "" {
		return ""
	}
	why := ""
	if e.SpacingWhy != "" {
		why = " (" + e.SpacingWhy + ")"
	}
	return fmt.Sprintf(" behind %s, %s NM%s", e.Leader, strconv.FormatFloat(math.Round(e.SpacingNM*100)/100, 'f', -1, 64), why)
}

// Delays: absorbed from 30 s on, at most every absorbEvery per arrival so
// it has slowed before its delay is looked at again.
const (
	absorbFrom  = 30 * time.Second
	absorbEvery = 90 * time.Second
)

// speedCallEvery: an arrival told a slower speed is not told another for
// this long; what its delay grows by meanwhile is taken in one cut after
// (live, WZZ1042: 230, 210 and 180 kt within 3 minutes as the sequence
// ahead of it changed; offline, 10 s short let most re-cuts through). Nor
// is it given its normal speed back sooner, nor slowed again sooner after
// that. One speedWaitShortBy or more short of its leader is slowed at once.
const (
	speedCallEvery   = 3 * time.Minute
	speedWaitShortBy = time.Minute
)

// speedWait reports that an arrival slowed at last waits before the next
// absorption: told a speed less than speedCallEvery ago, and not
// speedWaitShortBy short of its leader.
func speedWait(now, last time.Time, e traffic.SequenceEntry) bool {
	return !last.IsZero() && now.Sub(last) < speedCallEvery && e.ShortBy < speedWaitShortBy
}

// absorb has the arrivals of a sequence on their STAR lose their delay:
// speed, then a dog-leg; what is left waits for the hold (#392).
func (q *sequences) absorb(now time.Time, icao string, seq []traffic.SequenceEntry, items []*controlled) {
	dtg := map[string]float64{} // distance to go by call sign: the gap now
	for _, e := range seq {
		dtg[e.Callsign] = e.DistanceToGoNM
	}
	for _, e := range seq {
		if e.Runway != "" {
			continue // on the adjacent final: its own sequence handles it
		}
		var it *controlled
		for _, x := range items {
			if x.arr != nil && x.Tail == e.Callsign && x.ICAO == icao {
				it = x
				break
			}
		}
		if it == nil {
			continue
		}
		// Flying a TCAS RA: no speed, vector, hold, shortcut or diversion
		// until clear of conflict; it keeps its place (#1672).
		if it.tcasRA.Load() {
			continue
		}
		// Round a storm cell (weatherops.go): its way round is its route; a
		// dog-leg, hold or direct would take it off it. Sequenced again once
		// clear of weather.
		if q.cc.wxops().deviating(e.Callsign) {
			continue
		}
		// A crew diverting (#1411) flies it on a staffed station too: the
		// crew's decision, not a controller's. It stays the staffed tower's
		// after its go-around until the player hands it over, and skipped
		// here it flew back onto the final and landed uncleared (#1544).
		if q.flyDiversion(now, icao, it, e) {
			continue
		}
		// Under the player's control (manual, or on a staffed station: #1096):
		// no speeds or vectors from the AI; it stays in the sequence.
		if it.joinPending.Load() || it.gates.Load() {
			continue // VFR: told to join first (#711)
		}
		if q.settling(now, icao, e.Callsign, seq) {
			continue // its prediction is not settled yet: nothing decided on it
		}
		// The user aircraft coming in to the other end: broken off its final
		// to land after it when landing first would meet it
		// (player_opposite.go).
		if q.playerBreakOff(now, icao, it, e) {
			continue
		}
		// Looking ahead: an established arrival (fixed, it keeps its time)
		// acts only when predicted to land short of its spacing behind its
		// leader — closing up on a slower one ahead — before they meet.
		delay := e.Delay
		if e.Fixed {
			if e.ShortBy < spacingActFrom {
				continue
			}
			delay = e.ShortBy
		} else if e.ShortBy > delay {
			delay = e.ShortBy
		}
		// Going around with the tower, not handed back yet: approach has
		// nothing to say to it (live, FTHAB told "number 3, reduce speed to
		// 210 knots" 8 s into its go-around, on the tower's frequency).
		it.mu.Lock()
		withTower := it.atc == traffic.PosTower
		it.mu.Unlock()
		if withTower && it.circuit == nil && len(it.arr.ProcedureRoute()) > 0 { // not on its final: flying the go-around
			continue
		}
		if it.goAroundCalling.Load() { // handed to approach, not taken in yet
			continue
		}
		// The weather (weather_holds.go, opt-in): below its minima, a cell
		// on the final, the wind or the surface: held for weather
		// improvement, its fuel watched, diverted or released.
		if q.wxHolds(now, icao, it, e) {
			continue
		}
		// Every runway closed: held, then diverted (closures.go); open
		// again, released from the hold as below.
		if g, err := q.cc.graph(icao); err == nil && q.cc.core.allClosed(g.Layout) {
			if q.closedAirport(now, icao, it, e) {
				continue
			}
		} else {
			q.openAgain(icao)
		}
		// In a hold: released once its delay is down to holdRelease.
		if h, _, holding := it.arr.Holding(); holding {
			if e.Delay <= holdRelease && !q.keepHolding(now, e.Callsign) {
				_ = q.leaveHold(icao, it, h, e, q.cc.do) // logged there
			}
			continue
		}
		// Its way meeting the way of one landing before it: planned apart
		// before they get there (merge_plan.go).
		mergeNeed, mergeWithin, mergeLead := q.mergeAhead(e, seq, items)
		if mergeNeed > delay {
			delay = mergeNeed
		}
		if delay < absorbFrom && e.ShortBy < spacingActFrom && mergeNeed == 0 {
			if q.resumeSpeed(now, it, e, seq) {
				continue
			}
			q.shortcut(now, it, e, seq)
			continue
		}
		// A circuit arrival is looked at again soon: its downwind is short,
		// and once on base nothing delays it any more (live, OKJZE told to
		// follow the A220 turned base 21 s into a 90 s wait, in front of it:
		// TCAS RA, the A220 went around).
		every := absorbEvery
		if it.circuit != nil {
			every = circuitAbsorbEvery
		}
		q.mu.Lock()
		recent := now.Sub(q.absorbed[e.Callsign]) < every || speedWait(now, q.slowedAt[e.Callsign], e)
		q.mu.Unlock()
		if recent {
			continue
		}
		var a traffic.Absorption
		err := q.cc.do(func() (err error) {
			if mergeNeed > 0 {
				a, err = it.arr.AbsorbWithin(delay, mergeWithin) // lost before they meet
				return err
			}
			a, err = it.arr.AbsorbDelay(delay)
			return err
		})
		// On the final not yet fixed, its delay is how much it is short: its
		// final approach speed, and around at once when that cannot keep the
		// minimum (closingUp), as when fixed; it was left alone (offline
		// LKPR: a B738 direct to the final behind a TBM9, 5 min early).
		if errors.Is(err, traffic.ErrNotOnProcedure) && !e.Fixed && e.Leader != "" && e.Delay > e.ShortBy {
			e.ShortBy = e.Delay
		}
		if errors.Is(err, traffic.ErrNotOnProcedure) && e.ShortBy >= spacingActFrom {
			lead, ok := dtg[e.Leader]
			if !ok {
				lead = -1
			}
			q.closingUp(now, it, e, seq, e.DistanceToGoNM-lead, lead) // on the final: slower, else around early
			continue
		}
		if errors.Is(err, traffic.ErrNotOnProcedure) && !e.Fixed && e.Leader == "" && e.Delay >= absorbFrom {
			q.finalSpeedForGap(now, it, e) // a gap planned ahead of it, on its injected final
			continue
		}
		if errors.Is(err, traffic.ErrNotOnProcedure) || errors.Is(err, traffic.ErrHolding) {
			continue // on the final, not flying a STAR, or holding
		}
		q.mu.Lock()
		q.absorbed[e.Callsign] = now
		if err == nil && a.SpeedKts > 0 {
			if q.slowed == nil {
				q.slowed = map[string]float64{}
				q.slowedAt = map[string]time.Time{}
			}
			if was, ok := q.slowed[e.Callsign]; !ok || a.SpeedKts < was {
				q.slowedAt[e.Callsign] = now
			}
			q.slowed[e.Callsign] = a.SpeedKts
		}
		q.mu.Unlock()
		if err != nil {
			q.cc.log.printf("%-6s sequence: absorbing %s failed: %v", e.Callsign, delay.Round(time.Second), err)
			continue
		}
		if r := it.arr.ProcedureRoute(); len(r) > 0 {
			it.mu.Lock()
			it.approach = r // the route with its dog-leg: the distance to go
			it.mu.Unlock()
		}
		// Nothing changed (at that speed already, stretched as far as it
		// goes): nothing to say — live, CSA1389 heard "reduce speed to 210
		// knots" three times.
		if a == (traffic.Absorption{}) {
			continue
		}
		if e.ShortBy >= spacingActFrom {
			q.cc.log.printf("%-6s sequence: closing on %s, %s short of its spacing: %s", e.Callsign, e.Leader, e.ShortBy.Round(time.Second), a)
		}
		if mergeNeed > 0 {
			q.cc.log.printf("%-6s sequence: its way meets %s's in %.0f NM: %s to lose before, %s", e.Callsign, mergeLead, mergeWithin, mergeNeed.Round(time.Second), a)
		}
		if it.circuit != nil {
			// VFR in the circuit (#569): its downwind extended, said so with
			// whom it follows (12.3.4.14 b: the slower one fitted in behind,
			// #711); no speed for a light aircraft and no hold (12.3.4.15 c).
			// Only the downwind extended for the sequence, never another
			// circuit nor an orbit (the user; live OKQAK told to extend,
			// then to go round 20 s later): what it cannot take is left to
			// the base call and the ones behind.
			if a.ExtraNM > 0 && !it.extendSaid.Swap(true) {
				q.sayInCircuit(it, e, traffic.CircuitInstruction(e.Callsign, traffic.InstrExtendCallBase))
			}
			if a.Left > 0 {
				q.circuitShort(it, e, seq, a.Left)
			}
			continue
		}
		if say, n := q.sequenceCall(now, e.Callsign, e.Number, a.SpeedKts); say {
			tx := traffic.Sequenced(e.Callsign, n, delay, a)
			if n > 0 && q.spacingTold(e.Callsign) {
				tx = traffic.SpacingTold(tx)
			}
			// A vector due now (a dog-leg from where it is) in the same call,
			// not a second one right after (live, KLM868, #707). Left out
			// when another vector went out while this call waited: that one
			// is newer (live, AFR539 heard "fly heading 118" 26 s after
			// "resume own navigation direct PR742", the call 39 s late).
			v, vectored := it.arr.VectorDue()
			said, magVar := it.vectorsSaid.Load(), q.cc.magVar(it.ICAO)
			// In radio order on approach's frequency: after its arrival
			// clearance (KLM868 heard the speed and the vector before it).
			it.call(traffic.PosApproach, prioSpacing, func() {
				// Its place changed while the call waited for the frequency:
				// the number is no longer said, the speed still is (live,
				// LKPR: DFVKB told "number 1" 42 s after it was number 3 again).
				if n > 0 && !q.stillNumber(it.ICAO, e.Callsign, n) {
					q.unsayNumber(e.Callsign, n)
					tx = traffic.Transmission{}
					if a.SpeedKts > 0 {
						tx = traffic.Sequenced(e.Callsign, 0, delay, a)
					}
				}
				if vectored && it.vectorsSaid.Load() == said {
					vx := it.vectored(v, magVar)
					if tx.Text == "" {
						tx = vx
					} else {
						// The reason once, at the end: the vector's "for
						// spacing", not the speed's too (#1428).
						if strings.Contains(vx.Text, "for spacing") {
							tx = traffic.SpacingTold(tx)
						}
						tx = traffic.Joined(tx, vx)
					}
				} else if numberOnly(tx) {
					// A number with nothing to do is not a call: it goes
					// with the next instruction (#1428: "Speedbird 1971,
					// number 4", its heading 8 s later on its own).
					q.unsayNumber(e.Callsign, n)
					tx = traffic.Transmission{}
				}
				if tx.Text != "" {
					it.say(tx)
				}
			})
		}
		// Too much for speed and vectors now: asked again as it flies on, no
		// hold for the sequence — holds are for emergencies, weather and
		// closures (the user; live, FVLJX and EZY1907 held at PR707).
		if a.Left >= holdFrom {
			q.cc.log.printf("%-6s sequence: %s more to lose than speed and vectors take now", e.Callsign, a.Left.Round(time.Second))
		}
	}
}

// sayInCircuit says tx, a delay in the circuit (extend downwind, orbit),
// to a VFR arrival with its place and whom it follows the first time
// (12.3.4.14 b): "number 2, follow the Citation on short final, orbit
// right" — not the orbit alone and the place after it (live, OKWEK).
func (q *sequences) sayInCircuit(it *controlled, e traffic.SequenceEntry, tx traffic.Transmission) {
	it.call(traffic.PosTower, prioLanding, func() { q.sayInCircuitNow(it, e, tx) })
}

// sayInCircuitNow is sayInCircuit said at once (its turn on the agenda).
func (q *sequences) sayInCircuitNow(it *controlled, e traffic.SequenceEntry, tx traffic.Transmission) {
	if n, tr, lead := it.circuitPlace(); n > 1 && tr != "" && int32(n) != it.placeSaid.Load() {
		tx = traffic.Joined(traffic.FollowTraffic(e.Callsign, n, tr), tx)
		it.placeSaid.Store(int32(n))
		if lead != "" && q.cc.followed != nil {
			q.cc.followed(it.ICAO, it.Tail, lead)
		}
	}
	it.say(tx)
	it.wakeCaution()
}

// circuitAbsorbEvery: how often a VFR circuit arrival's delay is acted on
// (absorbEvery for the others).
const circuitAbsorbEvery = 10 * time.Second

// busyFor has cs, sent on an orbit or another circuit taking d, left alone
// until it has flown it, its route (the distance to go) the new one.
func (q *sequences) busyFor(it *controlled, cs string, now time.Time, d time.Duration) {
	q.mu.Lock()
	q.absorbed[cs] = now.Add(d)
	q.mu.Unlock()
	if r := it.arr.ProcedureRoute(); len(r) > 0 {
		it.mu.Lock()
		it.approach = r
		it.mu.Unlock()
	}
}

// Spacing on the final: an arrival predicted spacingActFrom or more short
// of its spacing acts; still breakOffFrom short breakOffAfter it was
// slowed, and more than breakOffNM out, it is sent around then, not on the
// short final.
const (
	spacingActFrom = 10 * time.Second
	breakOffFrom   = 25 * time.Second
	breakOffAfter  = 20 * time.Second
	breakOffNM     = 3.0
)

// closingUp handles an arrival on its final closing up on its leader: first
// its final approach speed from now on ("reduce to final approach speed");
// still short of its spacing once that has had time to work and inside it
// already (gapNM, the track distance to its leader now: the prediction
// alone can overstate the closing), around early.
func (q *sequences) closingUp(now time.Time, it *controlled, e traffic.SequenceEntry, seq []traffic.SequenceEntry, gapNM, leadToGoNM float64) {
	q.mu.Lock()
	slowedAt, slowed := q.slowedFinal[e.Callsign]
	broke := q.brokeOff[e.Callsign]
	q.mu.Unlock()
	it.mu.Lock()
	pos := it.atc
	it.mu.Unlock()
	// VFR in the circuit behind an arrival established on the final:
	// another circuit while it can, else around; no speed for a light
	// aircraft (live, OKKSF on a short base ahead of AUA529 on a 5 NM
	// final) and no orbit (for emergencies only).
	if it.circuit != nil {
		if broke {
			return
		}
		if it.arr.ProcedureRoute() != nil { // still flying its circuit: its downwind further out, no other circuit
			var a traffic.Absorption
			if err := q.cc.do(func() (err error) { a, err = it.arr.AbsorbDelay(e.ShortBy); return err }); err != nil {
				return // on base already: the final decides
			}
			if a.Left > 0 {
				q.circuitShort(it, e, seq, a.Left) // as far out as it goes: wider, or the ones behind
			}
			if a.ExtraNM == 0 {
				return
			}
			q.cc.log.printf("%-6s sequence: %s short behind %s: downwind extended %.1f NM", e.Callsign, e.ShortBy.Round(time.Second), e.Leader, a.ExtraNM/2)
			if !it.extendSaid.Swap(true) {
				q.sayInCircuit(it, e, traffic.CircuitInstruction(e.Callsign, traffic.InstrExtendCallBase))
			}
			return
		} else if err := q.cc.do(func() error { return q.cc.goAround(it) }); err == nil {
			q.cc.log.printf("%-6s sequence: sent around for spacing behind %s at %.1f NM to go", e.Callsign, e.Leader, e.DistanceToGoNM)
			it.call(traffic.PosTower, prioUrgent, func() { it.say(it.goAround("spacing")) })
			q.cc.rejoin(it.ICAO, it.Tail)
		} else {
			return
		}
		q.mu.Lock()
		q.brokeOff[e.Callsign] = true
		q.mu.Unlock()
		return
	}
	if !slowed {
		var gain time.Duration
		if err := q.cc.do(func() (err error) { gain, err = it.arr.ReduceToFinalSpeed(); return err }); err != nil {
			return
		}
		q.mu.Lock()
		q.slowedFinal[e.Callsign] = now
		q.mu.Unlock()
		q.cc.log.printf("%-6s sequence: closing on %s on the final, %s short of its spacing: final approach speed gains %s", e.Callsign, e.Leader, e.ShortBy.Round(time.Second), gain.Round(time.Second))
		if gain > 0 {
			n := q.numberToSay(now, e.Callsign, e.Number)
			tx := traffic.SequencedFinalSpeed(pos, e.Callsign, n)
			if n > 0 && q.spacingTold(e.Callsign) {
				tx = traffic.SpacingTold(tx)
			}
			// Not said once it is going around (live, CSA814 told "number 2,
			// reduce to final approach speed" 15 s into its go-around).
			still := func() bool {
				q.mu.Lock()
				defer q.mu.Unlock()
				return !q.brokeOff[e.Callsign]
			}
			it.callIf(pos, prioLanding, still, nil, func() { it.say(tx) })
		}
		// The final speed takes it, or nearly: given its time. Far more short
		// than it gains: decided now, while there is room, not breakOffAfter
		// later and that much closer (offline LKPR: a B738 5 min short behind
		// a TBM9 gained 9 s, sent around 20 s later 1.6 NM behind it).
		if e.ShortBy < gain+breakOffFrom {
			return
		}
	}
	if broke || now.Sub(slowedAt) < breakOffAfter || e.ShortBy < breakOffFrom || e.DistanceToGoNM <= breakOffNM || gapNM >= e.SpacingNM {
		return
	}
	// Short of the compression buffer only: it still lands beyond the
	// minimum, the buffer is speed's to work off — around only for the
	// minimum itself (live, RYR270 sent around 6.2 NM behind OKZWR, a
	// PC-12, for the 7 NM of 5 and a 2 NM buffer).
	it.mu.Lock()
	kts := it.view.GroundSpeed
	it.mu.Unlock()
	if kts < 60 {
		kts = 140
	}
	// Where the two are now: the follower's distance to go when its leader
	// touches down, at their speeds. Around only below the minimum there,
	// not for a departure gap or buffer lost (live, CSA814 sent around 4.6 NM
	// behind a Citation 2.6 NM from touchdown, for the 6 NM of a departure
	// gap: it would have landed 3.8 NM behind, the minimum 3).
	// The minimum is the separation minimum, not the unit's spacing (offline
	// LKPR: THY1537 sent around 4.4 NM behind DLH1775 at 7.2 NM to go for
	// the 5 NM kept; the minimum was 3).
	sepNM := e.SeparationNM
	if sepNM <= 0 {
		sepNM = e.MinimumNM
	}
	if minNM := sepNM; minNM > 0 && leadToGoNM >= 0 {
		leadKts := 0.0
		if l := q.cc.byTail(e.Leader); l != nil {
			l.mu.Lock()
			leadKts = l.view.GroundSpeed
			l.mu.Unlock()
		}
		if leadKts >= 60 && spacingAtTouchdown(e.DistanceToGoNM, kts, leadToGoNM, leadKts) >= minNM {
			return
		}
	} else if sepNM > 0 && e.SpacingNM > sepNM {
		landsAt := e.SpacingNM - e.ShortBy.Hours()*kts
		if landsAt >= sepNM {
			return
		}
	}
	q.mu.Lock()
	q.brokeOff[e.Callsign] = true
	q.mu.Unlock()
	if err := q.cc.do(func() error { return q.cc.goAround(it) }); err != nil {
		q.cc.log.printf("%-6s sequence: go-around for spacing refused: %v", e.Callsign, err)
		return
	}
	q.cc.log.printf("%-6s sequence: sent around for spacing, %.1f NM behind %s (%.0f NM needed) at %.1f NM to go", e.Callsign, gapNM, e.Leader, e.SpacingNM, e.DistanceToGoNM)
	it.call(traffic.PosTower, prioUrgent, func() { it.say(it.goAround("spacing")) })
	q.cc.rejoin(it.ICAO, it.Tail)
}

// circuitWideClearNM: no arrival landing after a VFR circuit arrival may
// be this close to the threshold for its downwind to be extended to
// CircuitWideExtendNM: its base would cross the final where that one
// comes in.
const circuitWideClearNM = traffic.CircuitWideExtendNM + 4

// leaderTakesMinNM: the way before the final an arrival needs to lose time
// for a VFR put ahead of it (leaderTakes): room for a speed and a dog-leg.
const leaderTakesMinNM = 15.0

// circuitShort is a VFR circuit arrival with left still to lose behind its
// leader, its downwind extended as far as it may. By cost, as a tower
// does, never another circuit nor an orbit (the user): its downwind further
// out, to CircuitWideExtendNM, while the final behind it is clear; else
// ahead of its leader when that one can lose the time with speed (an IFR
// arrival not yet established); else at its own time, fixed in the
// sequence, the ones behind taking the rest.
func (q *sequences) circuitShort(it *controlled, e traffic.SequenceEntry, seq []traffic.SequenceEntry, left time.Duration) {
	q.mu.Lock()
	wide, full := q.circuitWide[e.Callsign], q.circuitFull[e.Callsign]
	q.mu.Unlock()
	if full {
		return
	}
	if !wide && finalClearBehind(e, seq) {
		q.mu.Lock()
		q.circuitWide[e.Callsign] = true
		q.mu.Unlock()
		var a traffic.Absorption
		err := q.cc.do(func() (err error) {
			it.arr.SetCircuitExtendMax(traffic.CircuitWideExtendNM)
			a, err = it.arr.AbsorbDelay(left)
			return err
		})
		if err == nil && a.ExtraNM > 0 {
			q.cc.log.printf("%-6s sequence: the final behind clear: downwind extended %.1f NM further", e.Callsign, a.ExtraNM/2)
			if r := it.arr.ProcedureRoute(); len(r) > 0 {
				it.mu.Lock()
				it.approach = r
				it.mu.Unlock()
			}
		}
		if err != nil || a.Left <= 0 {
			return
		}
		left = a.Left
	}
	q.mu.Lock()
	q.circuitFull[e.Callsign] = true
	q.mu.Unlock()
	if lead, need, ok := leaderTakes(e, seq, left); ok {
		if err := q.moveUp(it, e.Callsign); err == nil {
			q.cc.log.printf("%-6s sequence: %s more than its downwind takes: ahead of %s, which loses %s with speed", e.Callsign, left.Round(time.Second), lead, need.Round(time.Second))
			return
		}
	}
	q.cc.log.printf("%-6s sequence: %s more than its downwind takes: at its own time, the ones behind take the rest", e.Callsign, left.Round(time.Second))
}

// finalClearBehind reports whether no arrival landing after e is within
// circuitWideClearNM of the threshold.
func finalClearBehind(e traffic.SequenceEntry, seq []traffic.SequenceEntry) bool {
	for _, o := range seq {
		if o.Runway == "" && o.Number > e.Number && o.DistanceToGoNM < circuitWideClearNM {
			return false
		}
	}
	return true
}

// leaderTakes reports whether e's leader can land behind e instead, losing
// the time with speed and its path (an arrival not yet established, not a
// circuit's): e at the earliest its downwind allows (left before its
// planned landing), its leader the same gap behind it. It returns the
// leader and the time it loses.
func leaderTakes(e traffic.SequenceEntry, seq []traffic.SequenceEntry, left time.Duration) (string, time.Duration, bool) {
	for _, l := range seq {
		if l.Callsign != e.Leader || l.Fixed || l.Runway != "" {
			continue
		}
		g := e.Landing.Sub(l.Landing)
		need := 2*g - left
		if need <= 0 {
			need = time.Second
		}
		starNM := l.DistanceToGoNM - speedSpareFinalNM
		if starNM < leaderTakesMinNM {
			return "", 0, false
		}
		if traffic.PlanAbsorption(need, starNM, traffic.ProcedureSpeedKts, traffic.MinProcedureSpeedKts).Left > 0 {
			return "", 0, false
		}
		return l.Callsign, need, true
	}
	return "", 0, false
}

// moveUp puts tail one place earlier in its runway's sequence.
func (q *sequences) moveUp(it *controlled, tail string) error {
	it.mu.Lock()
	icao, rwy := it.ICAO, it.view.Runway
	it.mu.Unlock()
	return q.sequencer(icao, rwy).Move(tail, -1)
}

// fullCircuit reports whether a VFR circuit arrival lands at its own time
// (circuitShort): fixed in the sequence.
func (q *sequences) fullCircuit(tail string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.circuitFull[tail]
}

// spacingAtTouchdown is how far from the threshold a follower toGo NM out
// at kts is when its leader, leadToGo NM out at leadKts, touches down.
func spacingAtTouchdown(toGo, kts, leadToGo, leadKts float64) float64 {
	return toGo - leadToGo/leadKts*kts
}

// Holding (#392), the exception: an arrival with holdFrom or more left
// after speed and path stretching holds at the first STAR point holdFixNM
// or more from the threshold, in that fix's stack from holdBaseFt; it leaves once its delay
// is down to holdRelease, and the ones above step down.
// settleFor: an arrival new to the sequence is left alone this long. Its
// first predictions swing by minutes while it reports its first speed and
// route (live, LKPR: LOT1477 at 15 min 31 s, then 6 min 45 s seven
// seconds later, was sent to hold on the first; MRG1 told to expect 10
// minutes with 10 s left). Speed, a dog-leg or a hold is decided on the
// settled delay.
const settleFor = 30 * time.Second

// settling reports whether cs joined icao's sequence seq less than
// settleFor ago; those no longer in it are forgotten (a call sign flown
// again later settles again).
func (q *sequences) settling(now time.Time, icao, cs string, seq []traffic.SequenceEntry) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	for k := range q.seenAt {
		if rest, ok := strings.CutPrefix(k, icao+" "); ok && !slices.ContainsFunc(seq, func(e traffic.SequenceEntry) bool { return e.Callsign == rest }) {
			delete(q.seenAt, k)
		}
	}
	k := icao + " " + cs
	first, ok := q.seenAt[k]
	if !ok {
		q.seenAt[k] = now
		return true
	}
	return now.Sub(first) < settleFor
}

const (
	holdFrom    = 4 * time.Minute // one racetrack: less is left to speed and vectors, asked again
	holdRelease = time.Minute
	holdFixNM   = 15.0
	holdBaseFt  = 6000.0
)

// stack is the stack at a fix, created on first use.
func (q *sequences) stack(icao string, h traffic.Hold) *traffic.HoldStack {
	q.mu.Lock()
	defer q.mu.Unlock()
	k := fmt.Sprintf("%s %.3f %.3f", icao, h.Fix.Lat, h.Fix.Lon)
	if st := q.stacks[k]; st != nil {
		return st
	}
	st := &traffic.HoldStack{Hold: h, BaseFt: holdBaseFt}
	q.stacks[k] = st
	return st
}

// enterHold sends it into the hold, its error when it did not go (#78:
// only logged, the map and the conflict watch took it as held).
// send gives the hold to the aircraft (controlCenter.do, or the player's).
func (q *sequences) enterHold(now time.Time, icao string, it *controlled, e traffic.SequenceEntry, left time.Duration, send func(func() error) error) error {
	h, ok := it.arr.HoldFix(holdFixNM)
	if !ok {
		q.cc.log.printf("%-6s sequence: %s to lose, no fix to hold at", e.Callsign, left.Round(time.Second))
		return errors.New("no fix to hold at")
	}
	st := q.stack(icao, h)
	h = st.Hold // the stack's: the same racetrack for all
	alt := st.Assign(e.Callsign)
	var entry traffic.HoldEntry
	if err := send(func() (err error) { entry, err = it.arr.EnterHold(h, alt); return err }); err != nil {
		st.Release(e.Callsign)
		q.cc.log.printf("%-6s sequence: hold failed: %v", e.Callsign, err)
		return err
	}
	if r := it.arr.ProcedureRoute(); len(r) > 0 {
		it.mu.Lock()
		it.approach = r
		it.mu.Unlock()
	}
	tx := traffic.HoldAt(e.Callsign, fixName(h), entry, alt, now.Add(left), q.cc.taOf(icao))
	it.call(traffic.PosApproach, prioApproach, func() { it.say(tx) })
	return nil
}

func (q *sequences) leaveHold(icao string, it *controlled, h traffic.Hold, e traffic.SequenceEntry, send func(func() error) error) error {
	// One above flying a TCAS RA can't step down: this one waits in the
	// hold until clear of conflict, the stack kept as flown (#1672).
	mine := false
	for _, l := range q.stack(icao, h).Aircraft() {
		if l.Callsign == e.Callsign {
			mine = true
		} else if above := q.cc.byTail(l.Callsign); mine && above != nil && above.tcasRA.Load() {
			return errFlyingRA
		}
	}
	if err := send(it.arr.LeaveHold); err != nil {
		q.cc.log.printf("%-6s sequence: leaving the hold failed: %v", e.Callsign, err)
		return err
	}
	tx := traffic.LeaveHoldAt(e.Callsign, fixName(h), q.numberToSay(q.cc.clock.Now(), e.Callsign, e.Number))
	it.call(traffic.PosApproach, prioApproach, func() { it.say(tx) })
	if r := it.arr.ProcedureRoute(); len(r) > 0 {
		it.mu.Lock()
		it.approach = r
		it.mu.Unlock()
	}
	q.stackRelease(icao, h, e.Callsign)
	return nil
}

// stackRelease takes cs out of the stack at h: the ones above step down.
func (q *sequences) stackRelease(icao string, h traffic.Hold, cs string) {
	for cs, alt := range q.stack(icao, h).Release(cs) {
		if above := q.cc.byTail(cs); above != nil && above.arr != nil {
			if err := q.cc.do(func() error { return above.arr.HoldAltitude(alt) }); err == nil {
				tx := traffic.HoldDescend(cs, alt, q.cc.taOf(above.ICAO))
				above.call(traffic.PosApproach, prioApproach, func() { above.say(tx) })
			}
		}
	}
}

// fixName is a hold's name: the STAR fix ident when it has one.
func fixName(h traffic.Hold) string {
	if h.Ident != "" {
		return h.Ident
	}
	return fmt.Sprintf("%.3f %.3f", h.Fix.Lat, h.Fix.Lon)
}

// tick feeds every sequencer with the arrivals now.
func (q *sequences) tick(now time.Time) {
	type key struct{ icao, rwy string }
	feed := map[key][]traffic.ApproachAircraft{}
	thresholds := map[key]airport.LatLon{}
	pos := map[uint32]traffic.TrackedAircraft{}
	for _, a := range q.cc.world.Aircraft() {
		pos[a.ObjectID] = a
	}
	threshold := func(icao, rwy string) (airport.LatLon, bool) {
		k := key{icao, rwy}
		if t, ok := thresholds[k]; ok {
			return t, true
		}
		g, err := q.cc.graph(icao)
		if err != nil {
			return airport.LatLon{}, false
		}
		_, end, ok := g.Layout.RunwayEnd(rwy)
		if ok {
			thresholds[k] = end.LandingThreshold()
		}
		return end.LandingThreshold(), ok
	}
	// flying: route starts at the point it flies to (DistanceVia); else it
	// is the planned route, found from where the aircraft is (DistanceToGo).
	fixesOf := map[string][]traffic.FixAhead{} // named fixes ahead: merge points (#788)
	occOf := map[string]time.Duration{}        // a backtrack after landing (#1563)
	fed := map[string]bool{}
	// Holding for the weather (weather_holds.go): out of the landing
	// sequence until released (CAP 493 S3 Ch1 §17.4: then "their place in
	// the normal landing sequence"), looked after on their own below.
	wxHeld := q.cc.wxops().heldSet()
	gustNow := q.cc.wxGustAdd() // gusts on the finals now (weather_shear.go)
	var wxItems []*controlled
	add := func(icao, rwy, cs, model string, p airport.LatLon, kts float64, route []airport.LatLon, flying, fixed, extendable bool) {
		t, ok := threshold(icao, rwy)
		if !ok {
			return
		}
		dtg := traffic.DistanceToGo(p, route, t)
		if flying {
			dtg = traffic.DistanceVia(p, route, t)
		}
		if fed[cs] {
			return // once: handed from en route to its arrival controller
		}
		fed[cs] = true
		prof := traffic.ProfileFor(model)
		feed[key{icao, rwy}] = append(feed[key{icao, rwy}], traffic.ApproachAircraft{Callsign: cs, Wake: traffic.WakeFor(model),
			DistanceToGoNM: dtg, GroundKts: kts, FinalKts: prof.Approach.ApproachKts + q.cc.wxGustFor(cs, gustNow), TopKts: prof.Approach.TransitionMaxKts, Fixed: fixed, Extendable: extendable, Fixes: fixesOf[cs], RunwayOccupancy: occOf[cs]})
	}
	// Controlled arrivals, airborne.
	q.cc.mu.Lock()
	items := make([]*controlled, 0, len(q.cc.items))
	for _, it := range q.cc.items {
		items = append(items, it)
	}
	q.cc.mu.Unlock()
	for _, it := range items {
		if it.arr == nil {
			continue
		}
		it.mu.Lock()
		v, route, id, fixes := it.view, it.approach, it.objectID, it.fixes
		it.mu.Unlock()
		if v.OnGround || v.Done || (v.State != "approaching" && v.State != "landing" && v.State != "spawning") {
			if v.CanHold {
				it.mu.Lock()
				it.view.CanHold = false
				it.mu.Unlock()
			}
			continue
		}
		p, kts := v.Position, v.GroundSpeed
		if a, ok := pos[id]; ok {
			p, kts = a.Position, a.GroundKts
		}
		if p == (airport.LatLon{}) && v.State == "spawning" && len(route) > 0 {
			p = route[0] // appearing, no position yet: where it appears, not out of the sequence for a look (live, BAW451)
		}
		if p == (airport.LatLon{}) {
			continue
		}
		_, _, holding := it.arr.Holding()
		_, fix := it.arr.HoldFix(holdFixNM)
		it.mu.Lock()
		it.view.CanHold = fix && !holding
		it.mu.Unlock()
		if wxHeld[v.Tail] {
			wxItems = append(wxItems, it)
			continue
		}
		if pl := it.arr.Plan(); pl != nil && pl.Backtrack {
			occOf[v.Tail] = traffic.RunwayOccupancyIn(traffic.WakeFor(v.Model), true, traffic.RunwayDry) + traffic.BacktrackOccupancy(pl.BacktrackMeters())
		}
		// On its procedure: what it still flies (dog-legs, a go-around's
		// circuit); on the final (flown by injection, or MSFS AI without a
		// procedure): straight to the threshold — the planned approach from
		// its nearest point put TST2 2 NM further out than it was.
		if r := it.arr.ProcedureRoute(); len(r) > 0 {
			fixesOf[v.Tail] = namedAhead(p, r, fixesAhead(fixes, r))
			full := it.circuit != nil && q.fullCircuit(v.Tail)
			// With none of its STAR to lose time on since it came onto it
			// (CanLoseTime): fixed, its slot its own, the delay and the
			// departure gaps for those that can fly them (VECTOR.PRO #133).
			add(it.ICAO, v.Runway, v.Tail, v.Model, p, kts, r, true, full || !it.arr.CanLoseTime(), it.circuit != nil && !full && it.arr.OnDownwind())
			continue
		}
		if v.State == "spawning" {
			add(it.ICAO, v.Runway, v.Tail, v.Model, p, kts, remaining(p, route), false, false, false)
			continue
		}
		add(it.ICAO, v.Runway, v.Tail, v.Model, p, kts, nil, true, !it.arr.CanLoseTime(), false)
	}
	// Enroute arrivals, on their way to the STAR entry.
	q.s.mu.Lock()
	var enroute []*enrouteAC
	for _, e := range q.s.enroute {
		if e.arrive != nil { // handing over too: never out of the sequence for a look (live, CSA253)
			enroute = append(enroute, e)
		}
	}
	q.s.mu.Unlock()
	// The user aircraft landing, as the host's ATC cleared it (#710): in the
	// sequence, never told anything; ours fit around it.
	if p, ok := q.cc.core.playerLanding(); ok {
		cs := p.Callsign
		if cs == "" {
			cs = playerTail
		}
		for _, a := range pos {
			if a.User && !a.OnGround {
				add(p.ICAO, p.Runway, cs, p.Model, a.Position, a.GroundKts, nil, true, false, false)
			}
		}
	} else if q.cc.core.prio.all()[playerTail] {
		// With priority (the host's emergency), not cleared to land yet: in
		// the sequence of the nearest airport, number one there.
		for _, a := range pos {
			if !a.User || a.OnGround {
				continue
			}
			best, bestNM := "", playerPriorityNM
			for _, icao := range q.s.mgr.Airports() {
				if g, err := q.cc.graph(icao); err == nil {
					if nm := calc.HaversineNM(a.Position.Lat, a.Position.Lon, g.Layout.Latitude, g.Layout.Longitude); nm < bestNM {
						best, bestNM = icao, nm
					}
				}
			}
			if g, err := q.cc.graph(best); err == nil && best != "" {
				add(best, q.cc.activeRunway(g, true), playerTail, a.Title, a.Position, a.GroundKts, nil, true, false, false)
			}
		}
	}
	for _, e := range enroute {
		a, ok := pos[e.objectID]
		if !ok {
			continue
		}
		var route []airport.LatLon
		for _, n := range e.arrive.route {
			route = append(route, n.Position)
		}
		rwy := ""
		if e.arrive.plan != nil {
			rwy = e.arrive.plan.ArrivalRunway
		}
		// The runway in use now: its plan, made at the spawn, is planned
		// again for a new runway only at the hand-over (enroute.go), and
		// was sequenced on the old one meanwhile (E29).
		if g, err := q.cc.graph(e.f.Airport); err == nil && !slices.ContainsFunc(q.cc.runwaysInUse(g, true), func(r airport.RunwayEnd) bool { return r.Name == rwy }) {
			if now := q.cc.activeRunway(g, true); now != "" {
				rwy = now
			}
		}
		var named []airFix
		for _, n := range e.arrive.route {
			if n.Ident != "" {
				named = append(named, airFix{Ident: n.Ident, LatLon: n.Position})
			}
		}
		fixesOf[e.f.Callsign] = namedAhead(a.Position, remaining(a.Position, route), named)
		add(e.f.Airport, rwy, e.f.Callsign, e.model, a.Position, a.GroundKts, route, false, false, false)
	}
	// Other traffic arriving, respected: it keeps its slot.
	if q.s.mgr.Options().Others == traffic.OtherRespect {
		for _, icao := range q.s.mgr.Airports() {
			g, err := q.cc.graph(icao)
			if err != nil {
				continue
			}
			rwy := q.cc.activeRunway(g, true)
			for _, a := range q.s.mgr.Others(icao) {
				if a.Phase == traffic.PhaseArriving {
					add(icao, rwy, nameOf(a), a.Title, a.Position, a.GroundKts, nil, false, true, false)
				}
			}
		}
	}
	// Dependent parallel approaches: each final's sequence also keeps the
	// adjacent final's arrivals, ParallelDiagonalNM away (fixed: that
	// final places them).
	q.mu.Lock()
	q.fixesAhead = fixesOf
	q.mu.Unlock()
	adjacent := map[key][]traffic.ApproachAircraft{}
	done := map[string]bool{}
	for k := range feed {
		if done[k.icao] {
			continue
		}
		done[k.icao] = true
		g, err := q.cc.graph(k.icao)
		if err != nil {
			continue
		}
		use, ok := q.cc.runwayUse(g)
		if !ok || use.Parallel != nav.ParallelDependent {
			continue
		}
		names := nav.Names(use.Arrivals)
		for _, r := range names {
			for _, o := range names {
				if o == r {
					continue
				}
				for _, a := range feed[key{k.icao, o}] {
					a.Runway, a.Fixed = o, true
					adjacent[key{k.icao, r}] = append(adjacent[key{k.icao, r}], a)
				}
			}
		}
	}
	for k, l := range adjacent {
		feed[k] = append(feed[k], l...)
	}
	// Every sequencer gets its arrivals, also none (they leave).
	q.mu.Lock()
	for k, s := range q.seq {
		i, r, _ := strings.Cut(k, " ")
		if _, ok := feed[key{i, r}]; !ok && len(s.Sequence()) > 0 {
			feed[key{i, r}] = nil
		}
	}
	q.mu.Unlock()
	var wx *nav.Weather
	if q.cc.weather != nil {
		wx = q.cc.weather()
	}
	// Departure slots: our departures waiting at a runway end (holding short
	// of it, lining up, lined up) each get a gap in its arrivals. A runway
	// for departures only has no arrivals to open one in.
	waiting := map[key]int{}
	backtrack := map[key]time.Duration{} // the longest line-up of those that backtrack
	// ready: those held on their stands for its arrivals (#1780).
	ready := map[key][]traffic.DepartureReady{}
	tails := map[key][]string{} // the departures waiting, in order: at the runway, then held (#1780)
	// A runway change: departures still going from the other end of a
	// runway the arrivals now land on finish there (the user: the
	// departures leave, the arrivals are given the spacing); by the arrival
	// end they go against.
	against := map[key]int{}
	opposite := map[key][]*controlled{} // the departures counted against
	for _, it := range items {
		it.mu.Lock()
		v := it.view
		it.mu.Unlock()
		if it.dep == nil || v.Done {
			continue
		}
		if v.State == "taxiing" || v.State == "holding short" || v.State == "lining up" || v.State == "lined up" || v.State == "departing" {
			if g, err := q.cc.graph(it.ICAO); err == nil {
				own, ok := runwayOf(g.Layout, v.Runway)
				for _, a := range nav.Names(q.cc.runwaysInUse(g, true)) {
					if r, ok2 := runwayOf(g.Layout, a); ok && ok2 && a != v.Runway && r.Name() == own.Name() {
						against[key{it.ICAO, a}]++
						opposite[key{it.ICAO, a}] = append(opposite[key{it.ICAO, a}], it)
					}
				}
			}
		}
		atRunway := v.State == "lining up" || v.State == "lined up" ||
			v.State == "holding short" && (v.HoldingShortOf == "" || strings.Contains(v.HoldingShortOf, v.Runway))
		// Taxiing there within departureGapLead: its gap opens now, while the
		// arrivals it goes between can still be slowed for it — not once
		// it waits at the runway and the ones close in are fixed.
		soon := v.State == "taxiing" && v.TaxiRemainingM > 0 && v.TaxiRemainingM <= departureGapLeadM
		if atRunway || soon {
			k := key{it.ICAO, v.Runway}
			waiting[k]++
			tails[k] = append(tails[k], it.Tail)
			if it.dep.Backtracks() {
				backtrack[k] = max(backtrack[k], it.dep.LineUpLeft())
			}
		} else if in, ok := it.departureReady(v); ok {
			k := key{it.ICAO, v.Runway}
			ready[k] = append(ready[k], traffic.DepartureReady{Callsign: it.Tail, At: now.Add(in)})
			tails[k] = append(tails[k], it.Tail)
		}
	}
	for k, list := range feed {
		if k.rwy == "" {
			continue
		}
		s := q.sequencer(k.icao, k.rwy)
		held := q.heldSlots(now, k.icao+" "+k.rwy, waiting[k])
		// Tower asked for more gaps than wait: those too (#1780).
		s.SetDepartureSlots(held + q.cc.gaps.requested(k.icao, k.rwy, held+len(ready[k])))
		s.SetDepartureBacktrack(backtrack[k])
		s.SetDepartureReady(ready[k])
		// Emergencies: number one (emergency.go); a VIP arrival too, its
		// landing protected, a VIP departure's window closed to arrivals
		// (specialops.go).
		prio, protect, closed := q.cc.specialSequence(now, k.icao, k.rwy, q.cc.core.prio.all())
		s.SetPriorities(prio)
		s.SetProtections(protect)
		s.SetClosedWindows(closed)
		s.SetNotBefore(maxTime(q.runwayChangeGap(now, k.icao+" "+k.rwy, against[k]), maxTime(q.oppositeGap(now, k.icao+" "+k.rwy, opposite[k]), q.playerGap(now, k.icao, k.rwy))))
		if wx != nil {
			if g, err := q.cc.graph(k.icao); err == nil {
				if _, end, ok := g.Layout.RunwayEnd(k.rwy); ok {
					c := q.cc.conditionsAt(k.icao, end, *wx)
					s.SetConditions(c)
					// Logged when what matters for spacing changes.
					q.mu.Lock()
					last, seen := q.cond[k.icao+" "+k.rwy]
					changed := !seen || last.LowVisibility() != c.LowVisibility() || last.ReducedAllowed() != c.ReducedAllowed() ||
						last.Surface != c.Surface || math.Abs(last.HeadwindKts-c.HeadwindKts) >= 5
					if changed {
						q.cond[k.icao+" "+k.rwy] = c
					}
					q.mu.Unlock()
					if changed {
						lvp := ""
						if c.LowVisibility() {
							lvp = ", low visibility procedures"
						}
						q.cc.log.printf("sequence %s %s: %s%s", k.icao, k.rwy, c, lvp)
					}
				}
			}
		}
		seq := s.Update(now, list)
		q.noteGaps(now, k.icao, k.rwy, s, seq, list, tails[k], items)
		q.absorb(now, k.icao, seq, items)
	}
	for _, it := range wxItems {
		if !it.tcasRA.Load() {
			q.wxHolds(now, it.ICAO, it, traffic.SequenceEntry{Callsign: it.Tail})
		}
	}
}

func nameOf(a traffic.TrackedAircraft) string {
	if a.Tail != "" {
		return a.Tail
	}
	return a.Title
}

// namedAhead are the fixes on route ahead of p, nearest first, with the
// track distance to each.
func namedAhead(p airport.LatLon, route []airport.LatLon, fixes []airFix) []traffic.FixAhead {
	var out []traffic.FixAhead
	for _, f := range fixesAhead(fixes, route) {
		nm, _ := traffic.AlongTo(p, route, f.LatLon)
		out = append(out, traffic.FixAhead{Name: f.Ident, NM: nm})
	}
	slices.SortStableFunc(out, func(a, b traffic.FixAhead) int { return cmp.Compare(a.NM, b.NM) })
	return out
}

// mergePoints are e's fixes ahead an arrival landing before it on the same
// runway still has to pass: where it follows in trail, never cut past by a
// shortcut (#788).
func (q *sequences) mergePoints(e traffic.SequenceEntry, seq []traffic.SequenceEntry) []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	var keep []string
	for _, f := range q.fixesAhead[e.Callsign] {
		for _, o := range seq {
			if o.Number >= e.Number || o.Runway != e.Runway {
				continue
			}
			if slices.ContainsFunc(q.fixesAhead[o.Callsign], func(g traffic.FixAhead) bool { return g.Name == f.Name }) {
				keep = append(keep, f.Name)
				break
			}
		}
	}
	return keep
}

// remaining is the part of route still ahead of p: from the point after
// the nearest one.
func remaining(p airport.LatLon, route []airport.LatLon) []airport.LatLon {
	if len(route) == 0 {
		return nil
	}
	best, at := -1.0, 0
	for i, r := range route {
		if d := dist(p, r); best < 0 || d < best {
			best, at = d, i
		}
	}
	return route[at:]
}

func dist(a, b airport.LatLon) float64 {
	dx, dy := a.Lat-b.Lat, a.Lon-b.Lon
	return dx*dx + dy*dy
}

type sequenceView struct {
	Runway     string                     `json:"runway"`
	Conditions traffic.ApproachConditions `json:"conditions"`
	LVP        bool                       `json:"lvp"`
	Arrive     []traffic.SequenceEntry    `json:"sequence"`
}

// departureSequenceView is a runway's departure order
// (GET /api/sequence?icao=&kind=departure, VECTOR.PRO ask #96): Departures
// as the runway works them (lined up, then at the holding points, each
// numbered, behind whom, the interval and why); Taxiing, ours still taxiing
// to it, the nearest first: not in the order yet.
type departureSequenceView struct {
	Runway     string                  `json:"runway"`
	Departures []traffic.DepartureSlot `json:"departures"`
	Taxiing    []taxiingDeparture      `json:"taxiing,omitempty"`
}

// taxiingDeparture is one of ours taxiing to its runway: End the runway end,
// RemainingM its taxi still to go.
type taxiingDeparture struct {
	Callsign   string  `json:"callsign"`
	End        string  `json:"end"`
	RemainingM float64 `json:"remainingM"`
}

// departureSequences are icao's departure orders, by runway.
func departureSequences(st *state, icao string) []departureSequenceView {
	st.mu.Lock()
	t, cc := st.towers, st.control
	st.mu.Unlock()
	by := map[string]*departureSequenceView{}
	if t != nil {
		for rwy, list := range t.departureOrders(icao) {
			by[rwy] = &departureSequenceView{Runway: rwy, Departures: list}
		}
	}
	if cc != nil {
		var l *airport.Layout
		if g, err := cc.graph(icao); err == nil && g != nil {
			l = g.Layout
		}
		for _, it := range cc.snapshotItems() {
			if it.dep == nil || it.ICAO != icao {
				continue
			}
			it.mu.Lock()
			v := it.view
			it.mu.Unlock()
			if v.State != traffic.TaxiTaxiing.String() || v.Runway == "" {
				continue
			}
			rwy := v.Runway
			if l != nil {
				if rr, ok := runwayOf(l, v.Runway); ok {
					rwy = rr.Name()
				}
			}
			if by[rwy] == nil {
				by[rwy] = &departureSequenceView{Runway: rwy, Departures: []traffic.DepartureSlot{}}
			}
			by[rwy].Taxiing = append(by[rwy].Taxiing, taxiingDeparture{Callsign: v.Tail, End: v.Runway, RemainingM: math.Round(v.TaxiRemainingM)})
		}
	}
	out := []departureSequenceView{}
	for _, v := range by {
		sort.SliceStable(v.Taxiing, func(i, j int) bool { return v.Taxiing[i].RemainingM < v.Taxiing[j].RemainingM })
		out = append(out, *v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Runway < out[j].Runway })
	return out
}

func registerSequence(mux *http.ServeMux, st *state) {
	mux.HandleFunc("GET /api/sequence", func(w http.ResponseWriter, r *http.Request) {
		// ?kind=departure: the departure order (#96 VECTOR.PRO); the
		// landing sequence otherwise, as ever.
		if strings.EqualFold(r.URL.Query().Get("kind"), "departure") {
			writeJSON(w, departureSequences(st, strings.ToUpper(r.URL.Query().Get("icao"))))
			return
		}
		st.mu.Lock()
		q := st.sequences
		st.mu.Unlock()
		out := []sequenceView{}
		if q == nil {
			writeJSON(w, out)
			return
		}
		icao := strings.ToUpper(r.URL.Query().Get("icao"))
		q.mu.Lock()
		for k, s := range q.seq {
			if i, rwy, _ := strings.Cut(k, " "); i == icao {
				// Its own arrivals: not the adjacent final's it keeps spaced from.
				var seq []traffic.SequenceEntry
				for _, e := range s.Sequence() {
					if e.Runway == "" {
						seq = append(seq, e)
					}
				}
				if len(seq) > 0 {
					c := s.Conditions()
					out = append(out, sequenceView{Runway: rwy, Conditions: c, LVP: c.LowVisibility(), Arrive: seq})
				}
			}
		}
		q.mu.Unlock()
		sort.Slice(out, func(i, j int) bool { return out[i].Runway < out[j].Runway })
		writeJSON(w, out)
	})
}

// behind keeps tail landing after lead in icao's sequences (a VFR arrival
// told "number 2, follow …"; ApproachSequencer.Behind).
func (q *sequences) behind(icao, tail, lead string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for k, s := range q.seq {
		if i, _, _ := strings.Cut(k, " "); i == icao {
			s.Behind(tail, lead)
		}
	}
}

type seqSaid struct {
	number int
	kts    float64
	at     time.Time
	// spacing: told "for spacing" on this approach (spacingTold).
	spacing bool
	// pending: a new number not said yet, held since pendingAt
	// (numberSettle).
	pending   int
	pendingAt time.Time
}

// numberSettle: a new place in the sequence is said once it has held this
// long. After a go-around the order swung 2, 3, 1, 3 within a minute and
// every swing was said (live, LKPR: DFVKB around OKXNU's go-around).
const numberSettle = 45 * time.Second

// numberOnly reports whether t is a sequence call saying a number and
// nothing else.
func numberOnly(t traffic.Transmission) bool {
	p := t.Params
	return t.Intent == traffic.IntentSequence && p[traffic.ParamNumber] != "" && p[traffic.ParamSpeed] == "" &&
		p[traffic.ParamDelay] == "" && p[traffic.ParamFinalSpeed] == "" && p[traffic.ParamAlsoSaid] == ""
}

// numberFor is the number cs at icao is to be told with an instruction now:
// its place when not told it yet, else 0.
func (q *sequences) numberFor(icao, cs string) int {
	_, e, ok := q.entryOf(icao, cs)
	if !ok || e.Number == 0 {
		return 0
	}
	return q.numberToSay(q.cc.clock.Now(), cs, e.Number)
}

// stillNumber reports whether cs is number in icao's sequence now.
func (q *sequences) stillNumber(icao, cs string, number int) bool {
	_, e, ok := q.entryOf(icao, cs)
	return ok && e.Number == number
}

// unsayNumber forgets that number was said to cs (it was not, in the end):
// its place now is said next.
func (q *sequences) unsayNumber(cs string, number int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if last, ok := q.seqSaid[cs]; ok && last.number == number {
		last.number, last.pending = 0, 0
		q.seqSaid[cs] = last
	}
}

// sequenceCall is what cs is told now of its number and speed kts (and
// notes it): nothing when neither is new (say false); the number only the
// first time and when it changes, 0 otherwise — a repeated "number N" with
// every speed annoys. A speed of 0 after one told keeps that one.
func (q *sequences) sequenceCall(now time.Time, cs string, number int, kts float64) (say bool, sayNumber int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	last, ok := q.seqSaid[cs]
	if ok && last.number == number && last.pending != 0 {
		last.pending = 0 // back where it was told: nothing new
		q.seqSaid[cs] = last
	}
	// A new place is said once it has held numberSettle; a new speed meanwhile
	// goes out without it.
	if ok && last.number != 0 && last.number != number {
		if last.pending != number {
			last.pending, last.pendingAt = number, now
		}
		if now.Sub(last.pendingAt) < numberSettle {
			say := kts != 0 && kts != last.kts
			if say {
				last.kts = kts
			}
			q.seqSaid[cs] = last
			return say, 0
		}
	}
	told := ok && last.number == number
	if told && (kts == 0 || kts == last.kts) {
		return false, 0
	}
	if kts == 0 {
		kts = last.kts
	}
	q.seqSaid[cs] = seqSaid{number: number, kts: kts, at: now, spacing: last.spacing}
	if told {
		return true, 0
	}
	return true, number
}

// spacingTold reports whether cs was told "for spacing" on this approach
// already, and notes that it is now: the reason is said with its first
// number only.
func (q *sequences) spacingTold(cs string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	last := q.seqSaid[cs]
	was := last.spacing
	last.spacing = true
	q.seqSaid[cs] = last
	return was
}

// numberToSay is number when cs has not been told it yet (noting it), else 0.
func (q *sequences) numberToSay(now time.Time, cs string, number int) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	last, ok := q.seqSaid[cs]
	if ok && last.number == number {
		return 0
	}
	last.number, last.at = number, now
	q.seqSaid[cs] = last
	return number
}

// Shortcuts: an arrival with room ahead of it in the sequence — it could
// land shortcutFrom or more before it needs to behind its leader — is sent
// direct to a fix further on its STAR, using at most shortcutShare of that
// room and only where it can still descend (traffic.Shortcut); number 1
// saves up to shortcutMaxNM. Once each shortcutEvery.
const (
	shortcutFrom  = time.Minute
	shortcutShare = 0.7
	shortcutMaxNM = 15.0
	shortcutEvery = 3 * time.Minute
	shortcutFirst = 30 * time.Second
)

// shortcut squeezes it in when there is room (see the constants).
func (q *sequences) shortcut(now time.Time, it *controlled, e traffic.SequenceEntry, seq []traffic.SequenceEntry) {
	if e.Fixed || e.Delay > 0 || it.circuit != nil || it.gates.Load() {
		return
	}
	if q.engaged != nil && q.engaged(e.Callsign, now) {
		return // shortening its way would undo a resolution (#785)
	}
	if q.trafficNear(e.Callsign) {
		return // cutting across with traffic close by (live, OKGOZ direct PR517 2.6 NM from EZY131 at its level)
	}
	// Round a storm cell, or one within deciding distance: kept on the way
	// round it, not cut across it (weatherops.go).
	if x := q.cc.wxops(); x.active() {
		it.mu.Lock()
		p := it.view.Position
		it.mu.Unlock()
		if x.deviating(e.Callsign) || p != (airport.LatLon{}) && x.near(p, traffic.WxDecideNM) {
			return
		}
	}
	if who := q.mergingAhead(e, seq); who != "" {
		// One ahead of it in the sequence joins its route further on, close
		// enough that a shorter way meets it there: kept on its STAR, the
		// spacing at the merge left to the sequence (live, OKCMB direct PR517
		// behind CSA1305 on LOMK8S: 3 NM at the same level 5 min later).
		return
	}
	q.mu.Lock()
	first, seen := q.shortcutAt[e.Callsign]
	if !seen {
		// Just appeared (and settled): first looked at shortcutFirst on,
		// heading set and cleared for its STAR (live, TVS1442 sent direct
		// 2 s after it appeared, its heading still 0) — not shortcutEvery
		// on: by then the big saving is flown (live, TVS1796 and AUA1045
		// on VLM6T: direct AKEVA saves 12 NM at PR721, nothing at PR723).
		q.shortcutAt[e.Callsign] = now.Add(shortcutFirst - shortcutEvery)
	}
	recent := !seen || now.Sub(first) < shortcutEvery
	q.mu.Unlock()
	if recent {
		return
	}
	maxNM := shortcutMaxNM
	if e.Leader != "" {
		var lead *traffic.SequenceEntry
		for i := range seq {
			if seq[i].Callsign == e.Leader {
				lead = &seq[i]
			}
		}
		if lead == nil {
			return
		}
		earliest := lead.Landing.Add(traffic.SeparationTime(e.SpacingNM, 140))
		room := e.ETA.Sub(earliest)
		if room < shortcutFrom {
			return
		}
		it.mu.Lock()
		gs := it.view.GroundSpeed
		it.mu.Unlock()
		maxNM = min(maxNM, room.Hours()*max(gs, 180)*shortcutShare)
	}
	keep := q.mergePoints(e, seq)
	var fix string
	var saved float64
	err := q.cc.do(func() (err error) { fix, saved, err = it.arr.Shortcut(maxNM, keep); return err })
	q.mu.Lock()
	q.shortcutAt[e.Callsign] = now
	said := q.noShortcut[e.Callsign]
	if err != nil && err.Error() != said {
		q.noShortcut[e.Callsign] = err.Error()
	}
	q.mu.Unlock()
	if err != nil {
		// Why not, when that changes (live: TVS1796, number 1 with nothing
		// ahead, got no direct and the log said nothing).
		if errors.Is(err, traffic.ErrNoShortcut) && err.Error() != said {
			q.cc.log.printf("%-6s sequence: %v", e.Callsign, err)
		}
		return
	}
	if fix == "" {
		return
	}
	if r := it.arr.ProcedureRoute(); len(r) > 0 {
		it.mu.Lock()
		it.approach = r
		it.mu.Unlock()
	}
	q.cc.log.printf("%-6s sequence: room ahead, direct %s (%.1f NM shorter)", e.Callsign, fix, saved)
	tx := traffic.ClearedDirectTo(traffic.PosApproach, e.Callsign, fix)
	it.call(traffic.PosApproach, prioApproach, func() { it.say(tx) }) // after its STAR clearance
}

// departureGapLeadM: a departure taxiing this close to its runway (about 5
// min at taxi speed) already counts for a departure gap in the arrivals.
const departureGapLeadM = 2500.0

// forget drops what the sequence remembers of a call sign: spawned again,
// it is a new flight (#75: a reused call sign kept "broke off", a manual
// hold, the numbers said; and the maps only grew).
func (q *sequences) forget(tail string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	delete(q.absorbed, tail)
	delete(q.refused, tail)
	delete(q.slowedFinal, tail)
	delete(q.finalDogLeg, tail)
	delete(q.slowed, tail)
	delete(q.slowedAt, tail)
	delete(q.circuitWide, tail)
	delete(q.circuitFull, tail)
	delete(q.brokeOff, tail)
	delete(q.seqSaid, tail)
	delete(q.shortcutAt, tail)
	delete(q.noShortcut, tail)
	delete(q.seenAt, tail)
	delete(q.fixesAhead, tail)
	delete(q.conflictHeld, tail)
}

// mergingAhead is the first aircraft ahead of e in seq (same runway) whose
// route ahead shares a fix with e's and that is within shortcutMergeNM of
// it; "" none.
func (q *sequences) mergingAhead(e traffic.SequenceEntry, seq []traffic.SequenceEntry) string {
	q.mu.Lock()
	mine := q.fixesAhead[e.Callsign]
	var ahead []string
	for _, o := range seq {
		if o.Number >= e.Number || o.Runway != e.Runway {
			continue
		}
		theirs := q.fixesAhead[o.Callsign]
		if slices.ContainsFunc(mine, func(f traffic.FixAhead) bool {
			return slices.ContainsFunc(theirs, func(g traffic.FixAhead) bool { return g.Name == f.Name })
		}) {
			ahead = append(ahead, o.Callsign)
		}
	}
	q.mu.Unlock()
	if len(ahead) == 0 {
		return ""
	}
	air := q.cc.world.Aircraft()
	pos := map[string]airport.LatLon{}
	for _, a := range air {
		pos[a.Tail] = a.Position
	}
	me, ok := pos[e.Callsign]
	if !ok {
		return ""
	}
	for _, cs := range ahead {
		if p, ok := pos[cs]; ok && calc.HaversineNM(me.Lat, me.Lon, p.Lat, p.Lon) < shortcutMergeNM {
			return cs
		}
	}
	return ""
}

// shortcutMergeNM: no shortcut with an aircraft ahead in the sequence whose
// route joins this one's within this (whatever its level: both descend to
// the same ones by the merge).
const shortcutMergeNM = 25.0

// shortcutClearNM, shortcutClearFt: no shortcut with another aircraft
// within this of it.
const (
	shortcutClearNM = 10.0
	shortcutClearFt = 2000.0
)

// trafficNear: another aircraft within shortcutClearNM and shortcutClearFt
// of cs.
func (q *sequences) trafficNear(cs string) bool {
	air := q.cc.world.Aircraft()
	var me *traffic.TrackedAircraft
	for i := range air {
		if air[i].Tail == cs {
			me = &air[i]
		}
	}
	if me == nil {
		return false
	}
	for _, a := range air {
		if a.ObjectID == me.ObjectID || a.OnGround {
			continue
		}
		if math.Abs(a.AltFt-me.AltFt) < shortcutClearFt && calc.HaversineNM(me.Position.Lat, me.Position.Lon, a.Position.Lat, a.Position.Lon) < shortcutClearNM {
			return true
		}
	}
	return false
}

// After a runway change the old direction's departures go before the
// new direction's first landing, as a planned changeover: they have
// changeDepEvery each from the change, a deadline set once (one still at
// its holding point after it is re-cleared to the new runway,
// runwaychange.go), and the first landing comes changeGapMargin after the
// last has gone — far enough out as it rolls to be no traffic for its
// climb (live, ENT1744 off 06 into TVS1113 on the 24 approach, 18:31).
// Sliding with every look, the arrivals were never planned for: they came
// on as the departures took ten minutes.
const (
	changeDepEvery  = 150 * time.Second
	changeGapMargin = 5 * time.Minute
)

// runwayChangeGap is the time before which no arrival lands on the
// runway end k ("LKPR 06") while n departures still go from its other
// end, and changeGapMargin after the last; zero none.
func (q *sequences) runwayChangeGap(now time.Time, k string, n int) time.Time {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.changeGone == nil {
		q.changeGone, q.changeBy = map[string]time.Time{}, map[string]time.Time{}
	}
	if n > 0 {
		q.changeGone[k] = now // still going: the margin from the last seen
		by, ok := q.changeBy[k]
		if !ok {
			by = now.Add(time.Duration(n) * changeDepEvery)
			q.changeBy[k] = by
		}
		return maxTime(by, now).Add(changeGapMargin)
	}
	if gone, ok := q.changeGone[k]; ok {
		if until := gone.Add(changeGapMargin); now.Before(until) {
			// The deadline kept until the changeover is over: a look that
			// counted none for a moment set a new one later (live, LKPR:
			// OKBWJ number 1 with its delay up 40 s a look, 16 s to 4m15).
			return until
		}
		delete(q.changeGone, k)
	}
	delete(q.changeBy, k)
	return time.Time{}
}

// changeDeadline is when the departures still going from the other end
// of the arrival runway end k should have gone (runwayChangeGap); false
// none.
func (q *sequences) changeDeadline(k string) (time.Time, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	t, ok := q.changeBy[k]
	return t, ok
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// heldCount is a count held at its most since at.
type heldCount struct {
	n  int
	at time.Time
}

// depSlotsHold: the departures waiting at a runway are counted at their
// most for this long before fewer count: the departure gaps in the
// arrivals stay as planned while departures come and go near the runway
// (live, LKPR: TVS555 behind ENT891 at 6.4 NM and 10.5 NM by turns every
// few seconds, a single and a double gap as two and three waited; its
// delay 1s and 1m46s, a dog-leg it did not need).
const depSlotsHold = 2 * time.Minute

// heldSlots is n, the departures waiting at runway end k now, held at
// the most seen within depSlotsHold.
func (q *sequences) heldSlots(now time.Time, k string, n int) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.depHeld == nil {
		q.depHeld = map[string]heldCount{}
	}
	h, ok := q.depHeld[k]
	if !ok || n >= h.n || now.Sub(h.at) >= depSlotsHold {
		q.depHeld[k] = heldCount{n, now}
		return n
	}
	return h.n
}

// resumeAfter: an arrival slowed for spacing is given its normal speed
// back once it would land this much later than its spacing behind its
// leader asks (or, number one, with no delay to lose).
const resumeAfter = 90 * time.Second

// resumeMinNM: closer in than this an arrival keeps a speed for spacing
// (resumeSpeed).
const resumeMinNM = 35.0

// keepsSpeed: e, slowed for spacing, keeps its speed this near the airport.
func keepsSpeed(e traffic.SequenceEntry) bool { return e.DistanceToGoNM < resumeMinNM }

// speedSpareFinalNM: a speed for spacing is flown to the final, this far
// out (the sequencer's FinalNM); on it every arrival slows to its
// approach speed.
const speedSpareFinalNM = 10.0

// speedSpare reports whether e, told kts for spacing behind lead, would
// still land resumeAfter later than its spacing asks at its normal speed.
// The speed's own cost over the way to go counts: at its normal speed it
// lands that much sooner, else it is slowed again a moment later (peak
// bed, RYR1616: 190 kt, normal, 180 kt, normal, then 4 NM behind OKDME on
// the final and sent around). Up to the final only (speedSpareFinalNM):
// on it both speeds come down to the approach speed alike.
func speedSpare(e, lead traffic.SequenceEntry, kts float64) bool {
	gap := time.Duration(e.SpacingNM / traffic.ProcedureApproachSpeedKts * float64(time.Hour))
	cost := time.Duration(0)
	if nm := e.DistanceToGoNM - speedSpareFinalNM; kts > 0 && kts < traffic.ProcedureSpeedKts && nm > 0 {
		cost = time.Duration(nm * (1/kts - 1/traffic.ProcedureSpeedKts) * float64(time.Hour))
	}
	return e.Landing.Sub(lead.Landing) >= gap+resumeAfter+cost
}

// resumeSpeed gives an arrival told a speed for spacing its normal speed
// back once the sequence no longer needs it: "resume normal speed" (the
// user: the least speed only with a reason; live, ENT379 at 180 kt behind
// a departure gap that no longer needed it). True when it did.
func (q *sequences) resumeSpeed(now time.Time, it *controlled, e traffic.SequenceEntry, seq []traffic.SequenceEntry) bool {
	q.mu.Lock()
	kts, slowed := q.slowed[e.Callsign]
	recent := now.Sub(q.absorbed[e.Callsign]) < absorbEvery || speedWait(now, q.slowedAt[e.Callsign], e)
	q.mu.Unlock()
	// Not near the airport: there it slows for the approach soon anyway,
	// and the spacing ahead still settles (the user, live: RYR1647 at 210
	// kt, "resume normal speed", 90 s later "reduce speed to 180 knots"; 37
	// of 62 resumes that evening were taken back within 4 minutes).
	if !slowed || recent || e.Delay > 0 || keepsSpeed(e) {
		return false
	}
	if e.Leader != "" {
		var lead *traffic.SequenceEntry
		for i := range seq {
			if seq[i].Callsign == e.Leader {
				lead = &seq[i]
			}
		}
		if lead == nil {
			return false
		}
		if !speedSpare(e, *lead, kts) {
			return false // the spacing still needs it
		}
	}
	if err := q.cc.do(func() error { _, err := it.arr.AssignSpeed(0); return err }); err != nil {
		return false
	}
	q.mu.Lock()
	delete(q.slowed, e.Callsign)
	q.absorbed[e.Callsign] = now
	q.slowedAt[e.Callsign] = now // a speed call: none again for speedCallEvery
	q.mu.Unlock()
	q.cc.log.printf("%-6s sequence: speed no longer needed, normal speed", e.Callsign)
	it.call(traffic.PosApproach, prioApproach, func() { it.say(traffic.SpeedAssigned(e.Callsign, 0, 0)) })
	return true
}
