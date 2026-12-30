package world

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// Ground holds a pushback while one of ours taxies through what the push
// will sweep: pushed first, the departure stood on that taxiway facing
// the traffic coming along it, and neither could pass (live, LKPR
// 2026-11-11: CSA1889 pushed from C26 onto H1 nose to nose with TVS1832
// taxiing in to C27; TVS1832 had given way to the push 245 m out). The
// push waits on its stand, told once ("standby, traffic passing behind"),
// and is answered once the traffic is by. Generic: any airport, any two.
const (
	// pushPassAheadM: traffic with the push area within this much of the
	// way ahead of it holds the push (a minute or two of taxiing).
	pushPassAheadM = 400.0
	// pushPassStepM: the way ahead is looked at in steps of this.
	pushPassStepM = 5.0
	// pushPassMaxWait: held this long, the push is answered anyway (the
	// traffic stopped for good, or for something else).
	pushPassMaxWait = 3 * time.Minute
	// pushPassRetry: a held push is asked about again after this.
	pushPassRetry = 10 * time.Second
	// pushLegM: the first this much of its taxi route, from the stand, is
	// the leg it taxis once pushed. An arrival coming the other way along
	// it while it pushes and taxis there holds the push too: pushed, it
	// would stand on that taxilane facing the arrival, and neither could
	// pass (#1574: XPLY, a single-lane apron loop, KLM1817 pushed facing
	// AFR919 coming in along it).
	pushLegM = 250.0
	// pushStartS: seconds from the push approved to taxiing (push, start,
	// taxi call), for when it is on its leg.
	pushStartS = 150.0
	// pushLegMarginS: the arrival comes to the leg no sooner than this
	// after the departure would be off it, or the push is held.
	pushLegMarginS = 60.0
	// rolloutMps: an arrival's mean speed from touchdown to its exit.
	rolloutMps = 30.0
	// pushLegMaxWait: held for an arrival coming along its leg,
	// pushPassMaxWait does not release it, this does: released after
	// pushPassMaxWait, it met the next one coming (#1574: LKPR, DP500 held
	// 3 minutes for AR500, then pushed onto H1 facing AR501).
	pushLegMaxWait = 10 * time.Minute
)

// passingBehind is one of ours at its airport taxiing with what its push
// will sweep on the next pushPassAheadM of its way, nil none.
func (it *controlled) passingBehind() *controlled {
	o, _ := it.passingFor()
	return o
}

// passingFor is passingBehind, or an arrival to come the other way along
// the leg it taxis once pushed (pushLegM) while it would be on it, with
// true; such an arrival first. Planned up front: when each comes is
// estimated from where it is (on approach, rolling out or taxiing) along
// its planned exit and taxi-in at planned speeds, against the push, the
// start and the taxi off the shared stretch (#1574: LKPR, DP301 pushed
// from C23 onto H1 as AR301 was on final for 06, to C31 along H1).
func (it *controlled) passingFor() (*controlled, bool) {
	if it.dep == nil {
		return nil, false
	}
	area, ok := it.dep.PushArea()
	if !ok || len(area.Points) == 0 {
		return nil, false
	}
	var behind *controlled
	var leg []airport.LatLon
	if r := it.dep.Route(); r != nil {
		leg = firstMeters(r.Points, pushLegM)
	}
	taxiMps := traffic.TaxiSpeedKts * 1852 / 3600
	for _, o := range it.cc.snapshotItems() {
		if o == it || o.ICAO != it.ICAO {
			continue
		}
		ahead := pushPassAheadM
		_, way, movable, ok := o.groundWay()
		before := 0.0
		if bt := o.backtrackWay(false); bt != nil {
			// Backtracking on the runway to its way off (#1563): its whole
			// taxi-in, the push not onto the one way it comes.
			way, movable, ok, ahead = bt, true, true, math.Inf(1)
		} else if !ok || !movable {
			way, before, ok = o.inboundWay()
			movable = ok
		}
		if !ok || !movable {
			continue
		}
		// Standing where a backtracking arrival can't come by: the order
		// is departureFirst's (#1641).
		if o.arr != nil && o.wayInBlockedBy(it) && it.departureFirst(o) {
			continue
		}
		o.mu.Lock()
		half := traffic.MotionProfileFor(o.view.Model).SpanMeters / 2
		o.mu.Unlock()
		reach := half + area.HalfSpan + traffic.HeadOnMarginMeters
		if fa, fb, ln, _, ok := traffic.OpposedStretch(way, leg, reach); ok && before+fa/taxiMps < pushStartS+(fb+ln)/taxiMps+pushLegMarginS {
			// One it goes before is held at its exit for it (VECTOR.PRO #151).
			if r := it.dep.Route(); o.arr != nil && it.goesBeforeOpposed(o, r, area.HalfSpan, opposedLegLet(before, fa, fb, ln, taxiMps)) {
				continue
			}
			return o, true
		}
		if before == 0 && wayMeets(way, area, reach, ahead) {
			if math.IsInf(ahead, 1) {
				return o, false
			}
			if behind == nil {
				behind = o
			}
		}
	}
	return behind, false
}

// inboundWay is an arrival's taxi-in route from its exit on, before it
// taxis (on approach, landing, rolling out or vacating), and the seconds
// until it is at the exit: to touchdown at ApproachSpeedKts (along the way
// it still flies, toThresholdNM), then the rollout. ok false for any
// other.
func (it *controlled) inboundWay() (way []airport.LatLon, before float64, ok bool) {
	if it.arr == nil {
		return nil, 0, false
	}
	st := it.arr.State()
	if st != traffic.ArrivalApproaching && st != traffic.ArrivalLanding && st != traffic.ArrivalRollout && st != traffic.ArrivalVacating {
		return nil, 0, false
	}
	p := it.arr.Plan()
	if p == nil || p.Route == nil || p.VacateIndex < 0 || p.VacateIndex >= len(p.Route.Points)-1 {
		return nil, 0, false
	}
	if st == traffic.ArrivalApproaching || st == traffic.ArrivalLanding {
		// Along the way it still flies, as the towers count it
		// (toThresholdNM): in a straight line, one going around and flying
		// its circuit stayed a minute or two from landing for twenty, and
		// held a departure on its stand all that time (VECTOR.PRO #148,
		// TFFJ 28).
		it.mu.Lock()
		pos, hdg := it.view.Position, it.view.Heading
		it.mu.Unlock()
		before = it.toThresholdNM(pos, hdg, p.End, p.Runway.Length)*1852/(traffic.ApproachSpeedKts*1852/3600) + p.Exit.Along/rolloutMps
	}
	return p.Route.Points[p.VacateIndex:], before, true
}

// firstMeters is way up to meters along it from its first point.
func firstMeters(way []airport.LatLon, meters float64) []airport.LatLon {
	gone := 0.0
	for i := 1; i < len(way); i++ {
		gone += calc.HaversineMeters(way[i-1].Lat, way[i-1].Lon, way[i].Lat, way[i].Lon)
		if gone > meters {
			return way[:i+1]
		}
	}
	return way
}

// wayMeets reports whether the first ahead metres of way come within reach
// of any point of area.
func wayMeets(way []airport.LatLon, area airport.Occupied, reach, ahead float64) bool {
	near := func(p airport.LatLon) bool {
		for _, q := range area.Points {
			if calc.HaversineMeters(p.Lat, p.Lon, q.Lat, q.Lon) < reach {
				return true
			}
		}
		return false
	}
	gone := 0.0
	for i := 0; i+1 < len(way) && gone <= ahead; i++ {
		a, b := way[i], way[i+1]
		seg := calc.HaversineMeters(a.Lat, a.Lon, b.Lat, b.Lon)
		steps := int(math.Max(1, math.Ceil(seg/pushPassStepM)))
		for k := 0; k < steps && gone+float64(k)*seg/float64(steps) <= ahead; k++ {
			f := float64(k) / float64(steps)
			if near(airport.LatLon{Lat: a.Lat + f*(b.Lat-a.Lat), Lon: a.Lon + f*(b.Lon-a.Lon)}) {
				return true
			}
		}
		gone += seg
	}
	if len(way) > 0 && gone <= ahead {
		return near(way[len(way)-1])
	}
	return false
}

// holdPushForPassing is whether ground holds its push for traffic passing
// behind: told once, asked again after pushPassRetry. For one on the
// ground (landed, backtracking or taxiing) until it is by, or has made no
// way (pushProgressM) for pushPassMaxWait: stopped for good, or for
// something else. Released on a flat time while it still came along the
// leg, the departure pushed facing it and the two stood nose to nose
// (nightly v0.199.0, XDEC: XDD1 held for XDA1's roll to the far end and
// taxi in, 9.5 to 10.1 minutes of pushLegMaxWait's 10). For one still on
// approach, never longer than pushPassMaxWait in all (pushLegMaxWait
// along its leg): a stream of arrivals never holds it for good.
func (it *controlled) holdPushForPassing(req string) bool {
	o, leg := it.passingFor()
	now := it.cc.clock.Now()
	wait := pushPassMaxWait
	if leg {
		wait = pushLegMaxWait
	}
	down := o != nil && o.onGroundNow()
	var pos airport.LatLon
	model := ""
	if down {
		o.mu.Lock()
		pos, model = o.view.Position, o.view.Model
		o.mu.Unlock()
	}
	// An arrival held for: when it is by what the push sweeps, or along
	// its leg the leg (passingFor), as its mover drives.
	var by time.Duration
	byOK := false
	if o != nil && o.arr != nil {
		if area, ok := it.dep.PushArea(); ok {
			place := area
			if r := it.dep.Route(); leg && r != nil {
				place = airport.Occupied{Points: sampledWay(firstMeters(r.Points, pushLegM)), HalfSpan: area.HalfSpan}
			}
			by, byOK = arrivalByIn(o, place, false)
		}
	}
	it.mu.Lock()
	if o == nil || it.request != req {
		it.mu.Unlock()
		return false
	}
	if it.pushPassFrom.IsZero() {
		it.pushPassFrom = now
	}
	if down {
		if it.pushPassFor != o.Tail || calc.HaversineMeters(pos.Lat, pos.Lon, it.pushPassAt.Lat, it.pushPassAt.Lon) > pushProgressM {
			it.pushPassFor, it.pushPassAt, it.pushPassMoved = o.Tail, pos, now
		}
		if now.Sub(it.pushPassMoved) > pushPassMaxWait {
			it.mu.Unlock()
			return false
		}
	} else if now.Sub(it.pushPassFrom) > wait {
		it.mu.Unlock()
		return false
	}
	first := !it.spoken["standby passing"]
	it.spoken["standby passing"] = true
	it.view.GroundHeld = groundHeldPassingWhat + o.Tail // said why (#122 VECTOR.PRO)
	if o.arr != nil {
		it.showArrivalHeldBy(o.Tail, by, byOK) // VECTOR.PRO #148 c
	}
	it.mu.Unlock()
	if first {
		it.cc.log.printf("%-6s ground: pushback held — %s taxiing through the push", it.Tail, o.Tail)
		if down && it.cc.flowActive() {
			// With flow operations, CAP 413 §4.11's words: "negative. Expect
			// one minute delay due B747 taxiing behind" (flowops.go).
			it.say(traffic.PushbackHeldFor(it.Tail, pushDelayMin(by, byOK), typeOfTitle(model)))
		} else {
			it.say(traffic.Transmission{Position: traffic.PosGround, Callsign: it.Tail, Intent: traffic.IntentStandby,
				Text: it.Tail + ", standby, traffic passing behind"})
		}
	}
	it.cc.pending.later(now.Add(pushPassRetry), func() { it.askGround(req) })
	return true
}

// pushProgressM: one a push is held for that moves this far since last
// seen moving is making way (holdPushForPassing).
const pushProgressM = 10.0

// onGroundNow reports whether it is down on the ground and moving under
// its own control: an arrival landed (landing, rolling out, vacating,
// taxiing in), or a departure.
func (it *controlled) onGroundNow() bool {
	if it.arr == nil {
		return it.dep != nil
	}
	switch it.arr.State() {
	case traffic.ArrivalLanding, traffic.ArrivalRollout, traffic.ArrivalVacating, traffic.ArrivalAwaitingTaxi, traffic.ArrivalTaxiing, traffic.ArrivalParking:
		return true
	}
	return false
}

// backtrackWay is the way an arrival backtracking along its runway to its
// way off (#1563, ArrivalPlan.Backtrack) will taxi off the runway to its
// stand, while it lands, rolls and backtracks; with taxiIn, until it
// parks too (from where it is). nil otherwise.
func (it *controlled) backtrackWay(taxiIn bool) []airport.LatLon {
	if it.arr == nil {
		return nil
	}
	state := it.arr.State()
	switch state {
	case traffic.ArrivalLanding, traffic.ArrivalRollout:
	case traffic.ArrivalVacating, traffic.ArrivalAwaitingTaxi, traffic.ArrivalTaxiing:
		if !taxiIn {
			return nil
		}
	default:
		return nil
	}
	p := it.arr.Plan()
	if p == nil || !p.Backtrack || p.Route == nil || p.ClearAt() >= len(p.Route.Points)-1 {
		return nil
	}
	from := p.ClearAt()
	if state != traffic.ArrivalLanding && state != traffic.ArrivalRollout {
		it.mu.Lock()
		pos := it.view.Position
		it.mu.Unlock()
		best := math.Inf(1)
		for i := p.ClearAt(); i < len(p.Route.Points); i++ {
			q := p.Route.Points[i]
			if d := calc.HaversineMeters(pos.Lat, pos.Lon, q.Lat, q.Lon); d < best {
				from, best = i, d
			}
		}
		from = max(from-1, p.ClearAt()) // the edge it is on
	}
	return p.Route.Points[from:]
}

// Backtracking arrivals (#1563) come back along the one way between the
// runway and the apron where no taxiway runs beside the runway (TNCM):
// a departure going out along that way the other way is held on its
// stand, or where it is, till the arrival is by — told once, asked again
// every pushPassRetry. Only those arrivals: elsewhere the head-on check
// as before. Paired with it from its approach on, and wherever their ways
// meet (#1641, apron_pair.go: pairedArrival).

// backtrackOpposedM: a departure's route this near an arrival's way off,
// the other way, is held for it.
const backtrackOpposedM = 30.0

// waysOpposed reports whether ways a and b come within reach of each other
// heading at least 120° apart somewhere (sampled every pushPassStepM*2).
func waysOpposed(a, b []airport.LatLon, reach float64) bool {
	return len(opposedStretch(a, b, reach, true)) > 0
}

// opposedStretch is the points of way a within reach of way b heading at
// least 120° apart (sampled as waysOpposed); first: the first only.
func opposedStretch(a, b []airport.LatLon, reach float64, first bool) []airport.LatLon {
	type sample struct {
		p   airport.LatLon
		hdg float64
	}
	sampled := func(w []airport.LatLon) []sample {
		var out []sample
		for i := 0; i+1 < len(w); i++ {
			p, q := w[i], w[i+1]
			seg := calc.HaversineMeters(p.Lat, p.Lon, q.Lat, q.Lon)
			if seg < 0.5 {
				continue
			}
			h := calc.BearingDegrees(p.Lat, p.Lon, q.Lat, q.Lon)
			n := int(math.Max(1, math.Ceil(seg/(2*pushPassStepM))))
			for k := 0; k < n; k++ {
				f := float64(k) / float64(n)
				out = append(out, sample{airport.LatLon{Lat: p.Lat + f*(q.Lat-p.Lat), Lon: p.Lon + f*(q.Lon-p.Lon)}, h})
			}
		}
		return out
	}
	sa, sb := sampled(a), sampled(b)
	var out []airport.LatLon
	for _, x := range sa {
		for _, y := range sb {
			if math.Abs(math.Mod(y.hdg-x.hdg+540, 360)-180) >= 120 && calc.HaversineMeters(x.p.Lat, x.p.Lon, y.p.Lat, y.p.Lon) < reach {
				out = append(out, x.p)
				if first {
					return out
				}
				break
			}
		}
	}
	return out
}

// holdForBacktrack is whether ground holds its push or taxi (req) for a
// backtracking arrival it is paired with (pairedArrival): until that is
// parked, but for one still on approach no longer than pushLegMaxWait, or
// a stream of arrivals would hold it for good.
func (it *controlled) holdForBacktrack(req string) bool {
	o, approaching := it.pairedArrival()
	now := it.cc.clock.Now()
	by, byOK := arrivalByIn(o, airport.Occupied{}, true)
	it.mu.Lock()
	if o == nil {
		// Not reset here: between one arrival parked and the next paired
		// the wait goes on (#113 VECTOR.PRO, departureFirst).
		it.view.GroundHeld = ""
		it.mu.Unlock()
		return false
	}
	if it.request != req || approaching && !it.pairHeldFrom.IsZero() && it.pairHeldFor == req && now.Sub(it.pairHeldFrom) > pushLegMaxWait {
		it.view.GroundHeld = ""
		it.mu.Unlock()
		return false
	}
	if it.pairHeldFrom.IsZero() || it.pairHeldFor != req {
		it.pairHeldFrom, it.pairHeldFor = now, req
	}
	it.view.GroundHeld = "landing traffic to pass: " + o.Tail
	it.showArrivalHeldBy(o.Tail, by, byOK) // held till it is parked (VECTOR.PRO #148 c)
	first := !it.spoken["standby backtrack"]
	it.spoken["standby backtrack"] = true
	it.mu.Unlock()
	if first {
		it.cc.log.printf("%-6s ground: %s held — %s backtracking to its way in, coming the other way", it.Tail, req, o.Tail)
		it.say(traffic.Transmission{Position: traffic.PosGround, Callsign: it.Tail, Intent: traffic.IntentStandby,
			Text: it.Tail + ", standby, landing traffic to pass"})
	}
	it.cc.pending.later(now.Add(pushPassRetry), func() { it.askGround(req) })
	return true
}

// A departure's holding point on an arrival's way in (VECTOR.PRO #134,
// TNCM: from 10, H is the only exit with a way on to H2, and it runs
// through H's holding point; WIA682, sent there, stood in WIA212's way
// in, the two 17 m apart and then 1-3 m as it lined up). Ground keeps the
// departure off that holding point, on its stand or where it was pushed
// to, while an arrival's way in from the runway passes it: one still on
// its approach that is down before the departure could taxi there, line
// up and be off the runway (pairLeadS, rollThroughLineUp and its runway
// occupancy), or one landed until it is by. Found from the layout's
// routes: the arrival's planned way in against the holding point at the
// end of the departure's route; told as "landing traffic to pass" and
// named in departHeld.
//
// Let go into the first gap that fits (VECTOR.PRO #148, the user's
// decision 2026-12-24: "release into fitting gaps", not a fixed longest
// wait). Before, it was held for the first arrival it could not go ahead
// of, and looked at no gap after it: with arrivals closer than its taxi
// and take-off, a stream held it on its stand for good (TFFJ: WIA363 held
// 17 minutes for WIA551, WIA1653, WIA1699 and WIA1857 in turn), and the
// arrivals of another runway were counted as its own (LROP: BAW619 for
// 26R held 25 minutes for LOT659 and KLM572 landing 26L).

// wayInMarginS: a departure let go ahead of an arrival's way in reaches
// where the two meet no sooner than this after the arrival is by, as
// their movers drive (holdPointArrival): pushLegMarginS, what a push keeps
// the other way round (the arrival at the push's leg no sooner than this
// after the departure is off it).
const wayInMarginS = pushLegMarginS

// holdPointArrival is the arrival whose way in keeps departure it on its
// stand (or where it was pushed to), and when the departure is let go,
// from now; nil none. The arrivals in the order they reach their exits.
// Those landing on its own runway are gone ahead of, or waited for, by the
// tower's own take-off rule (TakeoffNeed, the ICAO runway separation of
// TakeoffArrival): it goes into the first gap between two of them where,
// at its holding point after the first is off the runway, it is past the
// runway end before the next crosses the threshold. Those of another
// runway only matter while it would stand at its holding point. Of those
// it would still meet (at its holding point, the arrival's only way in;
// on its way out, along the same pavement the other way; or across its
// way out onto its stand), each lets it go so that, as their movers drive,
// it is there no sooner than wayInMarginS after the arrival is by; the
// last of them is the one it is held for, and its release the forecast.
func (it *controlled) holdPointArrival() (*controlled, time.Duration) {
	o, in, _ := it.holdPointArrivalMet()
	return o, in
}

// holdPointArrivalMet is holdPointArrival, and the stretches of its way
// out along which the arrivals it waits for come the other way (wayInMeets
// "opposed"), each with that arrival's half span: what its way out may be
// planned round (wayOutRound, VECTOR.PRO #151).
func (it *controlled) holdPointArrivalMet() (*controlled, time.Duration, []airport.Occupied) {
	if it.dep == nil {
		return nil, 0, nil
	}
	switch it.dep.State() {
	case traffic.TaxiAwaitingPushback, traffic.TaxiAwaitingTaxi:
	default:
		return nil, 0, nil
	}
	r := it.dep.Route()
	if r == nil || len(r.Points) < 2 {
		return nil, 0, nil
	}
	// A landed arrival stopped behind it, in its way (VECTOR.PRO #148 d):
	// it goes first, whatever it would wait for. Before, it was let go only
	// for the arrival it was held for (LROP: BAW619 held for LOT659 and
	// KLM572 with TVS497 stopped behind it 14 minutes, then a stand-off).
	if it.landedStoppedBehind() {
		return nil, 0, nil
	}
	it.mu.Lock()
	half, model, rwy := halfSpanOf(it.view.Model), it.view.Model, it.view.Runway
	it.mu.Unlock()
	hold := airport.Occupied{Points: []airport.LatLon{r.Points[len(r.Points)-1]}, HalfSpan: half}
	need := pairLeadS + rollThroughLineUp.Seconds() + traffic.RunwayOccupancyIn(traffic.WakeFor(model), false, traffic.RunwayDry).Seconds()
	if it.cc.takeoffNeed != nil {
		// Its own line-up from there: a backtrack the length of the runway
		// at TNCM's H, not the tower's minute.
		need = it.cc.takeoffNeed(it.ICAO, rwy, traffic.RunwayUser{Callsign: it.Tail, Wake: traffic.WakeFor(model), Phase: traffic.RunwayHoldingShort, LineUpIn: it.dep.LineUpAtHold(), RollToEnd: it.dep.RollToEnd()}).Seconds()
	}
	own := it.ownRunway()
	var list []wayInComing
	for _, o := range it.cc.snapshotItems() {
		if o == it || o.ICAO != it.ICAO || o.arr == nil {
			continue
		}
		way, before, ok := o.wayInAhead()
		if !ok {
			continue
		}
		o.mu.Lock()
		unknown := o.view.Position == (airport.LatLon{})
		oh, om := halfSpanOf(o.view.Model), o.view.Model
		o.mu.Unlock()
		if unknown {
			before = 0 // just appeared, where not known yet: as coming now
		}
		c := wayInComing{o: o, way: way, before: before, half: oh, model: om, own: true}
		p := o.arr.Plan()
		// At the threshold: its rollout to its exit off (inboundWay).
		if st := o.arr.State(); p != nil && (st == traffic.ArrivalApproaching || st == traffic.ArrivalLanding) {
			c.lands = math.Max(0, before-p.Exit.Along/rolloutMps)
		}
		// Off the runway: its landing roll and, one backtracking, its
		// backtrack (as the sequence counts it).
		occ := traffic.RunwayOccupancyIn(traffic.WakeFor(om), true, traffic.RunwayDry)
		if p != nil && p.Backtrack {
			occ += traffic.BacktrackOccupancy(p.BacktrackMeters())
		}
		c.off = before + occ.Seconds()
		if own != "" && p != nil {
			if n := arrivalRunway(o, p); n != "" && n != own {
				c.own = false
			}
		}
		list = append(list, c)
	}
	slices.SortStableFunc(list, func(a, b wayInComing) int { return cmp.Compare(a.before, b.before) })
	it.mu.Lock()
	taxi, ok := it.taxiFc[r]
	it.mu.Unlock()
	if !ok { // once per route: a mover's drive over it
		taxi = taxiForecast(r, model)
		it.mu.Lock()
		it.taxiFc = map[*airport.Route]float64{r: taxi}
		it.mu.Unlock()
	}
	// The tower's own word on the first it could not go ahead of from
	// there, at the runway's state now (its entry distance and margins too):
	// no gap before that one.
	blocker := ""
	if it.cc.takeoffBlocker != nil {
		blocker = it.cc.takeoffBlocker(it, time.Duration(taxi*float64(time.Second))+it.dep.LineUpAtHold())
	}
	var ownList []int // of list, those of its own runway
	for i, c := range list {
		if c.own {
			ownList = append(ownList, i)
		}
	}
	gate := 0 // ownList[:gate] it cannot go ahead of (the tower's blocker)
	if blocker != "" {
		gate = len(ownList) // not one of these: none gone ahead of, as before
		for k, i := range ownList {
			if list[i].o.Tail == blocker {
				gate = k + 1
				break
			}
		}
	}
	// The slot: after ownList[:after], let go at release (s from now).
	after, release := gate, 0.0
	var heldFor *wayInComing
	var met []airport.Occupied
	for range 2*len(list) + 2 {
		at := release + taxi // at its holding point
		for _, i := range ownList[:after] {
			at = math.Max(at, list[i].off)
		}
		// Gone ahead of the next of its own runway: past the runway end
		// before that one crosses the threshold.
		if after < len(ownList) && list[ownList[after]].lands < at+need {
			after++
			continue
		}
		waits := map[int]bool{}
		for _, i := range ownList[:after] {
			waits[i] = true
		}
		moved := false
		for i := range list {
			c := &list[i]
			// Another runway's: met only while it stands at its holding point
			// or taxis out (at its exit before it is off that point).
			if !waits[i] && (c.own || c.before >= at) {
				continue
			}
			let, ok := it.wayInMeets(c, r, hold, half, model, taxi, release, &met)
			if ok && let > release {
				release, heldFor, moved = let, c, true
			}
		}
		if !moved {
			break
		}
	}
	if heldFor == nil || release <= 0 {
		return nil, 0, nil
	}
	return heldFor.o, time.Duration(release * float64(time.Second)), met
}

// wayInComing is an arrival holdPointArrival looks at: its way in still to
// go, in seconds from now when it is at its exit (before), crosses the
// threshold (lands, 0 landed) and is off the runway (off), whether it
// lands on the departure's own runway, and its half span and model.
type wayInComing struct {
	o                  *controlled
	way                []airport.LatLon
	before, lands, off float64
	own                bool
	half               float64
	model              string
}

// wayInMeets is whether departure it, let go release seconds from now, its
// taxi to its holding point taxi seconds, would meet arrival c on route r:
// at its holding point hold, the arrival's only way in; on its way out,
// coming the other way along the same pavement while it still taxis there
// (the arrival at its exit by then); or across it as the arrival turns onto
// its stand; and if so, the soonest it may be let go, seconds from now: so
// that it is where they meet no sooner than wayInMarginS after the arrival
// is by, as their movers drive; across its way out, once it is by.
func (it *controlled) wayInMeets(c *wayInComing, r *airport.Route, hold airport.Occupied, half float64, model string, taxi, release float64, seen *[]airport.Occupied) (let float64, ok bool) {
	in := apronWay{c.way, c.half}
	// Only where the arrival has no way in clear of the departure's way out
	// (that single taxiway): elsewhere the two are kept apart as they taxi
	// (oncoming, #775). Before, at LKPR KLM406 was kept on its stand 10
	// minutes for CSA1416, which had other ways in.
	opposed := false
	var met []airport.LatLon
	if c.before < release+taxi {
		if met = opposedStretch(r.Points, c.way, backtrackOpposedM, false); len(met) > 0 {
			opposed = c.o.onlyWayInPast(airport.Occupied{Points: met, HalfSpan: half})
		}
	}
	// Landed, swinging onto its stand across the departure's way out: no
	// way round it now (TNCM: WIA212 onto H2 across WIA682's way out of H1,
	// 8 m apart, as the hold ended).
	// Or taxiing in to swing onto it so (VECTOR.PRO #134, TNCM: WIA682 let
	// go as WIA212 taxied the last metres to H2, 9 m apart): its stand leg
	// across the departure's way out, the arrival due there before the
	// departure, as their movers drive, is past it (one still to push back
	// is not: no forecast of its push).
	crossing := false
	depWay := airport.Occupied{Points: sampledWay(r.Points), HalfSpan: half}
	switch c.o.arr.State() {
	case traffic.ArrivalParking:
		// Its whole stand leg, not only what is left of it: the last metres
		// of its swing left nothing that met, and the departure was let go
		// 0.6 s before it stood (TNCM: WIA682 taxiing out of H1 9 m from
		// WIA212 still parking on H2).
		crossing = meetsPlace(in, depWay)
		if p := c.o.arr.Plan(); !crossing && p != nil && p.Route != nil {
			if leg, _ := standLeg(p.Route.Points); len(leg) >= 2 {
				crossing = meetsPlace(apronWay{leg, c.half}, depWay)
			}
		}
	case traffic.ArrivalAwaitingTaxi, traffic.ArrivalTaxiing:
		if leg, to := standLeg(c.way); len(leg) >= 2 && meetsPlace(apronWay{leg, c.half}, depWay) {
			legAt := airport.Occupied{Points: sampledWay(leg), HalfSpan: c.half}
			crossing = it.dep.State() == traffic.TaxiAwaitingPushback ||
				it.driveOnce(driveKey{"drive", c.o.Tail, r, len(c.way), c.way[0], to}, func() float64 { return driveTime(c.way, to, c.model) }) <=
					release+it.driveOnce(driveKey{"leg", c.o.Tail, r, len(c.way), c.way[0], to}, func() float64 { return passTime(r.Points, half, legAt, model) })
		}
	}
	if !opposed && !crossing && (!meetsPlace(in, hold) || !c.o.onlyWayInPast(hold)) {
		return 0, false
	}
	// Standing in that way in already, or with the arrival stopped behind
	// it: kept there it would stand in the arrival's way for good; it goes
	// first. Still on its stand (not pushed; started on one it taxis out
	// of, reported parked): passed as parked, it stays (TNCM: WIA682
	// started on H1, WIA212's way in to H2 past it).
	st := it.dep.State()
	parked := st == traffic.TaxiAwaitingPushback || st == traffic.TaxiAwaitingTaxi && it.dep.FacesOut()
	if place, ok := it.placeNow(); !parked && ok && meetsPlace(in, place) || it.stoppedBehindMe(c.o) {
		return 0, false
	}
	// When it will be by: at its exit, then its own drive along its way in
	// until past where they meet. Where the departure is then: at its
	// holding point after its taxi; on its way out, at the first of the
	// stretch they share, as its mover drives; across it, from the start
	// (no forecast of the arrival's swing, it waits it out).
	where, what := hold, "hold"
	switch {
	case opposed:
		where, what = airport.Occupied{Points: met, HalfSpan: half}, "opposed"
	case crossing:
		where, what = depWay, "crossing"
	}
	by := c.before + it.driveOnce(driveKey{what, c.o.Tail, r, len(c.way), c.way[0], 0}, func() float64 { return passTime(c.way, c.half, where, c.model) })
	switch what {
	case "opposed":
		reach := it.driveOnce(driveKey{"reach", c.o.Tail, r, len(met), met[0], 0}, func() float64 { return reachTime(r.Points, half, where, model) })
		let := by - reach + wayInMarginS
		// One it goes before is held at its exit for it (VECTOR.PRO #151).
		if let > release && !crossing && it.goesBeforeOpposed(c.o, r, half, let) {
			return 0, false
		}
		if seen != nil && let > release {
			*seen = append(*seen, airport.Occupied{Points: met, HalfSpan: c.half})
		}
		return let, true
	case "crossing":
		return math.Max(by, pushPassRetry.Seconds()), true // till it is by: looked at again then
	}
	return by - taxi + wayInMarginS, true
}

// landedStoppedBehind reports whether a landed arrival of ours at its
// airport stands stopped behind departure it, in its way
// (GroundPicture.Behind, stoppedBehindMe).
func (it *controlled) landedStoppedBehind() bool {
	for _, o := range it.cc.snapshotItems() {
		if o == it || o.ICAO != it.ICAO || o.arr == nil || !o.onGroundNow() {
			continue
		}
		if it.stoppedBehindMe(o) {
			return true
		}
	}
	return false
}

// ownRunway is the name of the runway departure it goes from ("08R/26L"),
// "" not known.
func (it *controlled) ownRunway() string {
	it.mu.Lock()
	rwy := it.view.Runway
	it.mu.Unlock()
	g := it.graph
	if g == nil && it.cc != nil && it.cc.graph != nil {
		g, _ = it.cc.graph(it.ICAO)
	}
	if g == nil || rwy == "" {
		return ""
	}
	if r, ok := runwayOf(g.Layout, rwy); ok {
		return r.Name()
	}
	return ""
}

// arrivalRunway is the name of the runway arrival o lands on as planned
// (p), "" not known.
func arrivalRunway(o *controlled, p *traffic.ArrivalPlan) string {
	if p.Runway.Primary.Name != "" {
		return p.Runway.Name()
	}
	g := o.graph
	if g == nil && o.cc != nil && o.cc.graph != nil {
		g, _ = o.cc.graph(o.ICAO)
	}
	if g == nil || p.End.Name == "" {
		return ""
	}
	if r, ok := runwayOf(g.Layout, p.End.Name); ok {
		return r.Name()
	}
	return ""
}

// wayInAhead is arrival it's way in still to go, from the runway to its
// stand, and how long before it reaches its exit (0 landed): landed,
// from where it is; false parked, gone or none planned.
func (it *controlled) wayInAhead() ([]airport.LatLon, float64, bool) {
	switch it.arr.State() {
	case traffic.ArrivalApproaching, traffic.ArrivalLanding, traffic.ArrivalRollout, traffic.ArrivalVacating:
		way, before, ok := it.inboundWay()
		if !ok {
			return nil, 0, false
		}
		if it.arr.State() == traffic.ArrivalVacating {
			way = it.fromHere(way)
		}
		return way, before, len(way) >= 2
	case traffic.ArrivalAwaitingTaxi, traffic.ArrivalTaxiing, traffic.ArrivalParking: // till parked (TNCM: WIA682 let go as WIA212 swung onto H2 beside it, 8 m)
		p := it.arr.Plan()
		if p == nil || p.Route == nil || len(p.Route.Points) < 2 {
			return nil, 0, false
		}
		way := it.fromHere(p.Route.Points)
		return way, 0, len(way) >= 2
	}
	return nil, 0, false
}

// fromHere is way from its point nearest arrival it now (the edge it is
// on) to its end.
func (it *controlled) fromHere(way []airport.LatLon) []airport.LatLon {
	it.mu.Lock()
	pos := it.view.Position
	it.mu.Unlock()
	from, best := 0, math.Inf(1)
	for i, q := range way {
		if d := calc.HaversineMeters(pos.Lat, pos.Lon, q.Lat, q.Lon); d < best {
			from, best = i, d
		}
	}
	return way[max(from-1, 0):]
}

// holdForWayIn is whether ground holds departure it's push or taxi (req)
// for an arrival whose way in passes its holding point (holdPointArrival);
// it asks again every pushPassRetry. Named in departHeld, its release
// forecast in departHeldUntil (VECTOR.PRO #148 b: the release after the
// last arrival it waits for, not when the first is by).
func (it *controlled) holdForWayIn(req string) bool {
	o, in, met := it.holdPointArrivalMet()
	// Held for arrivals coming the other way along its way out: planned
	// round their ways in where it can be, once a request (VECTOR.PRO #151).
	if o != nil && len(met) > 0 && it.wayOutRound(req, met) {
		o, in, _ = it.holdPointArrivalMet()
	}
	it.mu.Lock()
	if o == nil || it.request != req {
		it.clearArrivalHeld()
		it.mu.Unlock()
		return false
	}
	it.view.GroundHeld = "landing traffic to pass: " + o.Tail
	it.showArrivalHeldBy(o.Tail, in, true)
	first := !it.spoken["standby wayin "+o.Tail]
	it.spoken["standby wayin "+o.Tail] = true
	it.mu.Unlock()
	if first {
		it.cc.log.printf("%-6s ground: %s held — %s's way in passes its holding point (by in %s)", it.Tail, req, o.Tail, in.Round(time.Second))
		it.say(traffic.Transmission{Position: traffic.PosGround, Callsign: it.Tail, Intent: traffic.IntentStandby,
			Text: it.Tail + ", standby, landing traffic to pass"})
	}
	it.cc.pending.later(it.cc.clock.Now().Add(pushPassRetry), func() { it.askGround(req) })
	return true
}

// clearArrivalHeld takes back the arrival a ground hold named
// (wayInHeld) from departHeld, departHeldUntil and groundHeld. it.mu held.
// Called wherever ground answers or holds a request (answer), so a hold
// that ended, or another that answered first, leaves nothing behind
// (VECTOR.PRO #148 c: LROP BAW1291 showed departHeld DLH1988 "until about
// 07:28" to the session's end, DLH1988 parked at 07:42, while held for
// AUA867 passing behind).
func (it *controlled) clearArrivalHeld() {
	if it.wayInHeld == "" {
		return
	}
	if it.view.DepartHeld == it.wayInHeld {
		it.view.DepartHeld = ""
	}
	if it.view.GroundHeld == "landing traffic to pass: "+it.wayInHeld {
		it.view.GroundHeld = ""
	}
	it.view.DepartHeldUntil = nil
	it.wayInHeld = ""
}

// showArrivalHeldBy names arrival tail, which a ground hold keeps it for,
// in departHeld (wayInHeld, cleared again by clearArrivalHeld), and with
// known, departHeldUntil in from now. it.mu held.
func (it *controlled) showArrivalHeldBy(tail string, in time.Duration, known bool) {
	it.wayInHeld, it.view.DepartHeld = tail, tail
	it.view.DepartHeldUntil = nil
	if known {
		until := it.cc.clock.Now().Add(in)
		it.view.DepartHeldUntil = &until
	}
}

// arrivalByIn is when arrival o, still on its way in (wayInAhead), is past
// place as its mover drives (at its exit, then along its way in), or with
// parked, on its stand; false not an arrival on its way in.
func arrivalByIn(o *controlled, place airport.Occupied, parked bool) (time.Duration, bool) {
	if o == nil || o.arr == nil {
		return 0, false
	}
	way, before, ok := o.wayInAhead()
	if !ok {
		return 0, false
	}
	o.mu.Lock()
	oh, om := halfSpanOf(o.view.Model), o.view.Model
	o.mu.Unlock()
	var drive float64
	if parked {
		drive = driveTime(way, math.Inf(1), om)
	} else {
		drive = passTime(way, oh, place, om)
	}
	return time.Duration((before + drive) * float64(time.Second)), true
}

// onlyWayInPast reports whether arrival it has no way in from its exit to
// its stand clear of place (a route search round it, looked at again
// every wayInLookEvery): only then is a departure kept off place for it.
// Elsewhere its way in is planned round one holding there, as it is
// round any aircraft standing on its exit (keepWayOffClear). Before, at
// TFFJ departures were kept on their stands for arrivals that had another
// way in, stuck 10 minutes and more.
func (it *controlled) onlyWayInPast(place airport.Occupied) bool {
	p := it.arr.Plan()
	if p == nil || it.graph == nil || len(place.Points) == 0 {
		return true
	}
	it.mu.Lock()
	stand, model := it.stand, it.view.Model
	key := fmt.Sprintf("%d %.6f %.6f", p.Exit.Node, place.Points[0].Lat, place.Points[0].Lon)
	if l, ok := it.onlyWayIn[key]; ok && it.cc.clock.Now().Sub(l.at) < wayInLookEvery {
		it.mu.Unlock()
		return l.only
	}
	it.mu.Unlock()
	if stand < 0 {
		return true
	}
	half := halfSpanOf(model)
	r, err := it.graph.RouteFromRunway(p.Exit, stand, airport.RouteOptions{HalfSpan: half, Occupied: []airport.Occupied{place}})
	// A way round only if it also clears the place as ground judges a
	// meeting (meetsPlace, the wingtip margin): the route search's own
	// clearance is looser, and at TNCM its "way round" H's holding point
	// still passed it.
	only := err != nil || r == nil || meetsPlace(apronWay{r.Points, half}, place)
	it.mu.Lock()
	if it.onlyWayIn == nil {
		it.onlyWayIn = map[string]wayInLook{}
	}
	it.onlyWayIn[key] = wayInLook{only, it.cc.clock.Now()}
	it.mu.Unlock()
	return only
}

// wayInLook is one onlyWayInPast search and when.
type wayInLook struct {
	only bool
	at   time.Time
}

// wayInLookEvery: an arrival's way in round a holding point is searched
// again this often.
const wayInLookEvery = 30 * time.Second

// taxiForecast is how long departure route r takes to taxi, as a mover
// drives it from a standstill (GroundMover.TimeTo: the profile's speeds and
// the route's turns), seconds; route length at taxi speed when no path.
func taxiForecast(r *airport.Route, model string) float64 {
	prof := traffic.MotionProfileFor(model)
	path, err := traffic.NewGroundPath(r.Points, prof)
	if err != nil {
		return r.Length / (traffic.TaxiSpeedKts * 1852 / 3600)
	}
	m := traffic.NewGroundMover(path, prof)
	return m.TimeTo(path.Length()-0.5, 30*time.Minute).Seconds()
}

// standLeg is the end of way an arrival drives onto its stand
// (traffic.ParkingLegMeters), and how far along way it starts.
func standLeg(way []airport.LatLon) ([]airport.LatLon, float64) {
	total := 0.0
	for i := 1; i < len(way); i++ {
		total += calc.HaversineMeters(way[i-1].Lat, way[i-1].Lon, way[i].Lat, way[i].Lon)
	}
	from := total - traffic.ParkingLegMeters
	if from <= 0 {
		return way, 0
	}
	run := 0.0
	for i := 1; i < len(way); i++ {
		a, b := way[i-1], way[i]
		d := calc.HaversineMeters(a.Lat, a.Lon, b.Lat, b.Lon)
		if run+d >= from {
			f := (from - run) / d
			start := airport.LatLon{Lat: a.Lat + f*(b.Lat-a.Lat), Lon: a.Lon + f*(b.Lon-a.Lon)}
			return append([]airport.LatLon{start}, way[i:]...), from
		}
		run += d
	}
	return nil, total
}

// driveTime is how long an aircraft of model takes, as a mover drives way
// from its start, to cover meters of it, seconds.
func driveTime(way []airport.LatLon, meters float64, model string) float64 {
	if meters <= 0 || len(way) < 2 {
		return 0
	}
	prof := traffic.MotionProfileFor(model)
	path, err := traffic.NewGroundPath(way, prof)
	if err != nil {
		return 0
	}
	return traffic.NewGroundMover(path, prof).TimeTo(math.Min(meters, path.Length()), 30*time.Minute).Seconds()
}

// passTime is how long an aircraft of model takes, as a mover drives way
// from its start, until it is past every point of way that comes within
// reach of place (meetsPlace), seconds; 0 none of it does.
func passTime(way []airport.LatLon, half float64, place airport.Occupied, model string) float64 {
	last := -1
	for i := 0; i+1 < len(way); i++ {
		if meetsPlace(apronWay{way[i : i+2], half}, place) {
			last = i + 1
		}
	}
	if last < 1 {
		return 0
	}
	prof := traffic.MotionProfileFor(model)
	path, err := traffic.NewGroundPath(way[:last+1], prof)
	if err != nil {
		return 0
	}
	return traffic.NewGroundMover(path, prof).TimeTo(path.Length()-0.5, 30*time.Minute).Seconds()
}

// reachTime is how long an aircraft of model takes, as a mover drives way
// from its start, until it comes within reach of place at all
// (meetsPlace), seconds; 0 at once or none of it does.
func reachTime(way []airport.LatLon, half float64, place airport.Occupied, model string) float64 {
	first := -1
	for i := 0; i+1 < len(way); i++ {
		if meetsPlace(apronWay{way[i : i+2], half}, place) {
			first = i
			break
		}
	}
	if first < 1 {
		return 0
	}
	prof := traffic.MotionProfileFor(model)
	path, err := traffic.NewGroundPath(way[:first+1], prof)
	if err != nil {
		return 0
	}
	return traffic.NewGroundMover(path, prof).TimeTo(path.Length()-0.5, 30*time.Minute).Seconds()
}

// driveKey is one of holdPointArrival's mover forecasts: what, for which
// arrival and the departure's route, along the arrival's way as it is now
// (its points left and first point), to how far.
type driveKey struct {
	what, tail string
	route      *airport.Route
	n          int
	first      airport.LatLon
	to         float64
}

// driveOnce is the forecast under k, f stepped only the first time.
func (it *controlled) driveOnce(k driveKey, f func() float64) float64 {
	it.mu.Lock()
	v, ok := it.driveFc[k]
	it.mu.Unlock()
	if ok {
		return v
	}
	v = f()
	it.mu.Lock()
	if it.driveFc == nil || len(it.driveFc) >= driveFcMax {
		it.driveFc = map[driveKey]float64{}
	}
	it.driveFc[k] = v
	it.mu.Unlock()
	return v
}

// driveFcMax: driveOnce keeps this many forecasts, then starts afresh.
const driveFcMax = 64
