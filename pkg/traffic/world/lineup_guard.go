package world

import (
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// The crew's own look before it enters the runway (VECTOR.PRO #118). A
// line-up (or take-off) clearance is decided when it is given; the crew
// moves once it reaches its holding point, which can be a minute later.
// Meanwhile another departure may have lined up, an arrival landed or
// traffic started across. Before, the crew entered all the same: at LKPR
// EZY1391 and KLM276, told to line up 1.3 s apart, lined up 20 m apart,
// each take-off then held for the other for good; the AI's tower lined a
// departure up behind an arrival's rollout. Now each tick the crews of ours
// cleared onto a runway and not on it yet hold short (HoldLineUp) while
// anyone is on it or entering it in their way (runwayInWay), or while
// another of ours cleared onto it goes first (one a tick per runway, the
// one holding short before one taxiing, then the first cleared); the
// clearance stands, and they line up once it is clear.

// lineUpCand is a departure of ours at or taxiing to its runway, not on
// it yet.
type lineUpCand struct {
	it *controlled
	// rwy: its runway ("06/24"); at: when it was cleared to line up (or
	// for take-off), zero not cleared.
	rwy string
	at  time.Time
	// near: holding short of it, about to enter once cleared. Not one
	// taxiing to it: that one may be queued behind the one holding short
	// (the test's MTD2 behind MTD1), which would then wait for it for good.
	near bool
	// back: it enters to backtrack; held: who it is held short for now.
	back bool
	held string
}

// itemsAt is ours at icao.
func (cc *controlCenter) itemsAt(icao string) []*controlled {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	out := make([]*controlled, 0, len(cc.items))
	for _, it := range cc.items {
		if it.ICAO == icao {
			out = append(out, it)
		}
	}
	return out
}

// lineUpCands is the departures in items holding short of or taxiing to
// their runway (a holding point of a crossing runway is not theirs).
func (t *towers) lineUpCands(items []*controlled, l *airport.Layout) []lineUpCand {
	var out []lineUpCand
	for _, it := range items {
		if it.dep == nil || l == nil {
			continue
		}
		it.mu.Lock()
		v, held := it.view, it.lineUpHeld
		it.mu.Unlock()
		if v.Done || !v.OnGround {
			continue
		}
		own, ok := runwayOf(l, v.Runway)
		if !ok {
			continue
		}
		holding := v.State == traffic.TaxiHoldingShort.String()
		if holding && v.HoldingShortOf != "" {
			if x, ok := runwayOf(l, v.HoldingShortOf); !ok || x.Name() != own.Name() {
				continue // short of a runway it crosses
			}
		}
		if !holding && v.State != traffic.TaxiTaxiing.String() {
			continue
		}
		c := lineUpCand{it: it, rwy: own.Name(), at: it.dep.LineUpClearedAt(), held: held}
		if !c.at.IsZero() {
			c.near = holding
			c.back = it.dep.Backtracks()
		}
		out = append(out, c)
	}
	return out
}

// guardLineUps holds short the crews of ours at icao cleared onto a runway
// it is not free for, list the users of each runway now (by name).
func (t *towers) guardLineUps(icao string, l *airport.Layout, list func(rwy string) []traffic.RunwayUser) {
	items := t.cc.itemsAt(icao)
	cands := t.lineUpCands(items, l)
	why := make([]string, len(cands))
	for i, c := range cands {
		if c.at.IsZero() {
			continue
		}
		// Its own runway holding point's stop bar kept lit by a player
		// (#1765): the crew holds short of it whatever the clearance.
		if t.cc.lineUpBarLit(c.it) {
			why[i] = stopBarHeld
			continue
		}
		why[i] = t.runwayInWay(t.passedBy(c, list(c.rwy), l), c.it.Tail, false, c.back, true)
		if why[i] == "" {
			// Every one of ours lining up or lined up there, as it is now:
			// not only those this look saw on it (#132 d).
			why[i] = enteringNow(items, l, c.rwy, c.it.Tail)
		}
	}
	// One at a time, decided for each runway at once: of ours cleared onto
	// it and not held for anyone on it, one goes (firstOnto) and every
	// other holds short behind it, whether it holds short now or still
	// taxis. The crews move between two looks: before, only one holding
	// short was looked for, and two cleared while they taxied, at their
	// holding points within one tick, both entered (TFFJ WIA1486 and
	// WIA1297 on 10, at a simulation rate of 16 a tick being 16 s).
	first := map[string]int{} // by runway, the index of the one that goes
	for i, c := range cands {
		if c.at.IsZero() || why[i] != "" {
			continue
		}
		if j, ok := first[c.rwy]; !ok || firstOnto(c, cands[j]) {
			first[c.rwy] = i
		}
	}
	for i, c := range cands {
		if c.at.IsZero() || why[i] != "" {
			continue
		}
		if j := first[c.rwy]; j != i {
			why[i] = cands[j].it.Tail
		}
	}
	seen := map[*controlled]bool{}
	for i, c := range cands {
		seen[c.it] = true
		t.holdLineUp(c.it, why[i])
	}
	// Gone onto the runway (or anywhere else): no longer held.
	for _, it := range items {
		if !seen[it] && it.dep != nil {
			t.holdLineUp(it, "")
			t.mu.Lock()
			delete(t.behindPassed, it.Tail)
			t.mu.Unlock()
		}
	}
}

// firstOnto reports whether c, cleared onto its runway, goes before d,
// cleared onto the same: one holding short at it before one still
// taxiing to it (that one may be queued behind it, the test's MTD2 behind
// MTD1, and would then wait for it for good), then the first cleared.
func firstOnto(c, d lineUpCand) bool {
	if c.near != d.near {
		return c.near
	}
	if !c.at.Equal(d.at) {
		return c.at.Before(d.at)
	}
	return c.it.Tail < d.it.Tail
}

// passedBy is list without the landing aircraft c was told by the AI's
// tower to line up behind (behindPassed) while that one rolls on past c's
// way in, the same way, not to come back: the conditional line-up behind
// landing traffic (Doc 4444 12.3.4.9 c), entered as it passes. The
// player's own conditional line-up waits for it to be off (the game
// charges two on one runway to the player's tower).
func (t *towers) passedBy(c lineUpCand, list []traffic.RunwayUser, l *airport.Layout) []traffic.RunwayUser {
	if c.it.gates.Load() {
		return list
	}
	t.mu.Lock()
	arr, ok := t.behindPassed[c.it.Tail]
	t.mu.Unlock()
	if !ok {
		return list
	}
	c.it.mu.Lock()
	rwy, pos := c.it.view.Runway, c.it.view.Position
	c.it.mu.Unlock()
	mine := alongRunway(l, rwy, pos)
	out := make([]traffic.RunwayUser, 0, len(list))
	for _, u := range list {
		if u.Callsign == arr && u.Arrival && u.Phase == traffic.RunwayRolling && !u.Backtracks && u.End == rwy && u.AlongM > mine {
			continue
		}
		out = append(out, u)
	}
	return out
}

// holdLineUp holds it's crew short of its runway for who ("" lets it go)
// and shows it on ControlView.departHeld.
func (t *towers) holdLineUp(it *controlled, who string) {
	it.mu.Lock()
	was := it.lineUpHeld
	it.lineUpHeld = who
	if who != "" {
		it.view.DepartHeld = who
	} else if was != "" {
		it.view.DepartHeld = it.departHeld
	}
	it.mu.Unlock()
	if was == who {
		return
	}
	it.dep.HoldLineUp(who)
	if who == stopBarHeld {
		t.cc.log.printf("%-6s crew: holding short, cleared onto the runway, its stop bar lit", it.Tail)
	} else if who != "" {
		t.cc.log.printf("%-6s crew: holding short, cleared onto the runway, %s on it or entering", it.Tail, who)
	} else {
		t.cc.log.printf("%-6s crew: the runway clear, lining up", it.Tail)
	}
}

// clearLineUp is ClearToLineUp for one of ours, decided against the
// runway as the tower last saw it first: its crew holds short if someone
// has entered since (guardLineUps).
func (t *towers) clearLineUp(it *controlled) {
	t.preHold(it)
	it.dep.ClearToLineUp()
}

// preHold decides the hold of it, about to be cleared onto its runway,
// before the clearance reaches the crew.
func (t *towers) preHold(it *controlled) {
	g, err := t.cc.graph(it.ICAO)
	if err != nil {
		return
	}
	it.mu.Lock()
	rwy := it.view.Runway
	it.mu.Unlock()
	r, ok := runwayOf(g.Layout, rwy)
	if !ok {
		return
	}
	t.mu.Lock()
	list := t.users[it.ICAO+" "+r.Name()]
	t.mu.Unlock()
	who := t.runwayInWay(list, it.Tail, false, it.dep.Backtracks(), true)
	if who == "" {
		who = enteringNow(t.cc.itemsAt(it.ICAO), g.Layout, r.Name(), it.Tail) // since the last look (#132 d)
	}
	if who != "" {
		t.holdLineUp(it, who)
	}
}
