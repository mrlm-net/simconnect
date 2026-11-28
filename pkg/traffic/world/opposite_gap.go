package world

import (
	"time"

	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// oppositeLineUpGuess: the line-up of a departure still taxiing, before
// its controller knows the way onto the runway (offline XDEC: 1m49 for a
// DHC-6 backtracking from the 09 holding point).
const oppositeLineUpGuess = 90 * time.Second

// oppositeTaxiKts: the taxi speed planned for a departure's way to its
// holding point, turns and all (offline XDEC: a DHC-6 took 4m50 for
// 1437 m, 9.6 kt, against TaxiSpeedKts on the straight).
const oppositeTaxiKts = 9.0

// oppositeLate: a departure later than its plan by more than this is not
// ready in time.
const oppositeLate = 30 * time.Second

// oppositeApproachKts: the speed counted for an arrival inside
// OppositeArrivalNM, the slowest the runway rules count (oppositeTooSoon).
const oppositeApproachKts = 100.0

// oppositePlan is the gap planned in the arrivals to a runway end for the
// departures off its other end (#1728): by is when they are to be past
// the far end, ready when each is to be at its holding point. Planned
// once, re-planned once when one is not ready in time, then dropped until
// they are gone.
type oppositePlan struct {
	by        time.Time
	ready     map[string]time.Time
	replanned bool
	dropped   bool
}

// oppositeEst is a departure's estimate: at its holding point at ready,
// past the far end at gone; rolling once on its take-off; held when at
// the runway already.
type oppositeEst struct {
	tail        string
	ready, gone time.Time
	rolling     bool
	held        bool
}

// oppositeGap is the earliest landing on runway end k for the departures
// deps going off its other end: the arrival is to be outside
// OppositeArrivalNM until they are past the far end, as the runway rules
// clear them (OppositeDepartureTime). Plan up front: the gap is kept as
// planned, not recounted each look, so it neither opens nor closes on its
// own (a gap that showed and went was a plan bug, #1728). Zero none.
func (q *sequences) oppositeGap(now time.Time, k string, deps []*controlled) time.Time {
	var ests []oppositeEst
	for _, it := range deps {
		it.mu.Lock()
		v := it.view
		it.mu.Unlock()
		if it.dep == nil {
			continue
		}
		e := oppositeEst{tail: it.Tail, ready: now}
		w := traffic.WakeFor(v.Model)
		switch v.State {
		case "departing":
			e.gone, e.rolling = now, true
		case "lined up":
			e.gone, e.held = now.Add(traffic.OppositeDepartureTime(0, w, traffic.RunwayDry)), true
		case "taxiing":
			if v.TaxiRemainingM <= 0 {
				continue // its way not known yet
			}
			lineUp := it.dep.LineUpLeft()
			if lineUp <= 0 {
				lineUp = oppositeLineUpGuess
			}
			e.ready = now.Add(time.Duration(v.TaxiRemainingM / (oppositeTaxiKts * 0.514444) * float64(time.Second)))
			e.gone = e.ready.Add(traffic.OppositeDepartureTime(lineUp, w, traffic.RunwayDry))
		default:
			e.gone, e.held = now.Add(traffic.OppositeDepartureTime(it.dep.LineUpLeft(), w, traffic.RunwayDry)), true
		}
		ests = append(ests, e)
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(deps) == 0 {
		delete(q.oppGaps, k)
		return time.Time{}
	}
	if q.oppGaps == nil {
		q.oppGaps = map[string]*oppositePlan{}
	}
	p := q.oppGaps[k]
	if p == nil {
		if len(ests) == 0 {
			return time.Time{}
		}
		p = &oppositePlan{ready: map[string]time.Time{}}
		for _, e := range ests {
			p.ready[e.tail] = e.ready
			p.by = maxTime(p.by, e.gone)
		}
		q.oppGaps[k] = p
		q.cc.log.printf("sequence %s: gap planned for the departures off the other end, past it by %s", k, p.by.Format("15:04:05"))
	}
	if p.dropped {
		return time.Time{}
	}
	for _, e := range ests {
		ready, ok := p.ready[e.tail]
		if !ok {
			p.ready[e.tail] = e.ready
			if e.gone.After(p.by) {
				p.by = e.gone
				q.cc.log.printf("sequence %s: gap extended for %s, past it by %s", k, e.tail, p.by.Format("15:04:05"))
			}
			continue
		}
		// Late: still taxiing past the time it was to be at its holding
		// point, or at the runway with its take-off past the plan.
		late := !e.held && !e.rolling && now.After(ready.Add(oppositeLate)) ||
			e.held && e.gone.After(p.by.Add(oppositeLate))
		if !late {
			continue
		}
		if p.replanned {
			p.dropped = true
			q.cc.log.printf("sequence %s: gap dropped, %s not ready in time again", k, e.tail)
			return time.Time{}
		}
		p.replanned, p.ready[e.tail], p.by = true, e.ready, maxTime(p.by, e.gone)
		q.cc.log.printf("sequence %s: gap re-planned, %s not ready in time, past it by %s", k, e.tail, p.by.Format("15:04:05"))
	}
	return p.by.Add(time.Duration(traffic.OppositeArrivalNM / oppositeApproachKts * float64(time.Hour)))
}

// finalSpeedForGap has an arrival on its injected final with no one ahead
// and a delay to lose (a gap planned in front of it: OppositeGap, a runway
// change) fly its final approach speed from now on, once: it has no STAR
// to lose the time on, and it was left at its speed and landed in the gap
// (offline XDEC, #1728: the A320 40 NM out down before the DHC-6 off the
// other end had gone).
func (q *sequences) finalSpeedForGap(now time.Time, it *controlled, e traffic.SequenceEntry) {
	q.mu.Lock()
	at, slowed := q.slowedFinal[e.Callsign]
	q.mu.Unlock()
	if slowed {
		if now.Sub(at) >= finalDogLegAfter {
			q.finalDogLegFor(it, e)
		}
		return
	}
	var gain time.Duration
	if err := q.cc.do(func() (err error) { gain, err = it.arr.ReduceToFinalSpeed(); return err }); err != nil {
		return
	}
	q.mu.Lock()
	q.slowedFinal[e.Callsign] = now
	q.mu.Unlock()
	q.cc.log.printf("%-6s sequence: %s to lose on the final: final approach speed gains %s", e.Callsign, e.Delay.Round(time.Second), gain.Round(time.Second))
	if gain <= 0 {
		return
	}
	it.mu.Lock()
	pos := it.atc
	it.mu.Unlock()
	n := q.numberToSay(now, e.Callsign, e.Number)
	tx := traffic.SequencedFinalSpeed(pos, e.Callsign, n)
	still := func() bool {
		q.mu.Lock()
		defer q.mu.Unlock()
		return !q.brokeOff[e.Callsign]
	}
	it.callIf(pos, prioLanding, still, nil, func() { it.say(tx) })
}

// finalDogLegAfter: the dog-leg off an injected final comes this long
// after its final approach speed at the earliest (speed first, then the
// vector), not in the same breath.
const finalDogLegAfter = 30 * time.Second

// finalDogLegFor gives an arrival on its injected final, slowed already
// and still with delay to lose, its one vector off the final and back on
// (DogLegOnFinal, #1728). Looked at once: what it cannot take is left.
func (q *sequences) finalDogLegFor(it *controlled, e traffic.SequenceEntry) {
	q.mu.Lock()
	if q.finalDogLeg == nil {
		q.finalDogLeg = map[string]bool{}
	}
	done := q.finalDogLeg[e.Callsign]
	q.finalDogLeg[e.Callsign] = true
	q.mu.Unlock()
	if done {
		return
	}
	var a traffic.Absorption
	var v traffic.Vector
	if err := q.cc.do(func() (err error) { a, v, err = it.arr.DogLegOnFinal(e.Delay); return err }); err != nil {
		q.cc.log.printf("%-6s sequence: %s to lose on the final, no dog-leg: %v", e.Callsign, e.Delay.Round(time.Second), err)
		return
	}
	if v.HeadingDeg == 0 && v.For == "" {
		q.cc.log.printf("%-6s sequence: %s to lose on the final, too little for a dog-leg", e.Callsign, e.Delay.Round(time.Second))
		return
	}
	q.cc.log.printf("%-6s sequence: %s to lose on the final: dog-leg %s", e.Callsign, e.Delay.Round(time.Second), a)
	it.mu.Lock()
	pos := it.atc
	it.mu.Unlock()
	tx := it.vectored(v, q.cc.magVar(it.ICAO))
	tx.Position = pos
	it.call(pos, prioSpacing, func() { it.say(tx) })
}
