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
// until it is at the exit: to touchdown at ApproachSpeedKts, then the
// rollout. ok false for any other.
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
		it.mu.Lock()
		pos := it.view.Position
		it.mu.Unlock()
		th := p.End.LandingThreshold()
		before = calc.HaversineMeters(pos.Lat, pos.Lon, th.Lat, th.Lon)/(traffic.ApproachSpeedKts*1852/3600) + p.Exit.Along/rolloutMps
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
	if down {
		o.mu.Lock()
		pos = o.view.Position
		o.mu.Unlock()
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
	it.mu.Unlock()
	if first {
		it.cc.log.printf("%-6s ground: pushback held — %s taxiing through the push", it.Tail, o.Tail)
		it.say(traffic.Transmission{Position: traffic.PosGround, Callsign: it.Tail, Intent: traffic.IntentStandby,
			Text: it.Tail + ", standby, traffic passing behind"})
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

// holdPointArrival is the arrival whose way in passes departure it's
// holding point (the end of its route) while it would still wait there,
// nil none. The arrivals in the order they reach their exits: one the
// departure could not go ahead of (its taxi there, then the tower's own
// take-off rule, TakeoffNeed) keeps it at the holding point until that
// one is off the runway; one of those whose way in passes the holding
// point is waited for on the stand.
func (it *controlled) holdPointArrival() (*controlled, time.Duration) {
	if it.dep == nil {
		return nil, 0
	}
	switch it.dep.State() {
	case traffic.TaxiAwaitingPushback, traffic.TaxiAwaitingTaxi:
	default:
		return nil, 0
	}
	r := it.dep.Route()
	if r == nil || len(r.Points) < 2 {
		return nil, 0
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
	type coming struct {
		o      *controlled
		way    []airport.LatLon
		before float64
	}
	var list []coming
	for _, o := range it.cc.snapshotItems() {
		if o == it || o.ICAO != it.ICAO || o.arr == nil {
			continue
		}
		if way, before, ok := o.wayInAhead(); ok {
			o.mu.Lock()
			unknown := o.view.Position == (airport.LatLon{})
			o.mu.Unlock()
			if unknown {
				before = 0 // just appeared, where not known yet: as coming now
			}
			list = append(list, coming{o, way, before})
		}
	}
	slices.SortStableFunc(list, func(a, b coming) int { return cmp.Compare(a.before, b.before) })
	it.mu.Lock()
	taxi, ok := it.taxiFc[r]
	it.mu.Unlock()
	if !ok { // once per route: a mover's drive over it
		taxi = taxiForecast(r, model)
		it.mu.Lock()
		it.taxiFc = map[*airport.Route]float64{r: taxi}
		it.mu.Unlock()
	}
	at := taxi // at its holding point
	// The tower's own word on the first it could not go ahead of from
	// there, at the runway's state now (its entry distance and margins too).
	blocker := ""
	if it.cc.takeoffBlocker != nil {
		blocker = it.cc.takeoffBlocker(it, time.Duration(taxi*float64(time.Second))+it.dep.LineUpAtHold())
	}
	waited := blocker == ""
	for _, c := range list {
		if c.before >= at+need && waited {
			break // gone ahead of it, and of those after
		}
		waited = waited || c.o.Tail == blocker
		c.o.mu.Lock()
		oh, om := halfSpanOf(c.o.view.Model), c.o.view.Model
		c.o.mu.Unlock()
		in := apronWay{c.way, oh}
		// It waits for that one off the runway: its landing roll and, one
		// backtracking, its backtrack (as the sequence counts it).
		occ := traffic.RunwayOccupancyIn(traffic.WakeFor(om), true, traffic.RunwayDry)
		if p := c.o.arr.Plan(); p != nil && p.Backtrack {
			occ += traffic.BacktrackOccupancy(p.BacktrackMeters())
		}
		at = math.Max(at, c.before+occ.Seconds())
		// Meeting it on its way out, coming the other way along the same
		// pavement while it still taxis there (its taxi as its mover would
		// drive it, the arrival at its exit by then), or at the holding
		// point it would wait at, the arrival's only way in.
		// Only where the arrival has no way in clear of the departure's way
		// out (that single taxiway): elsewhere the two are kept apart as
		// they taxi (oncoming, #775). Before, at LKPR KLM406 was kept on its
		// stand 10 minutes for CSA1416, which had other ways in.
		opposed := false
		var met []airport.LatLon
		if c.before < taxi {
			if met = opposedStretch(r.Points, c.way, backtrackOpposedM, false); len(met) > 0 {
				opposed = c.o.onlyWayInPast(airport.Occupied{Points: met, HalfSpan: half})
			}
		}
		// Landed, swinging onto its stand across the departure's way out:
		// no way round it now (TNCM: WIA212 onto H2 across WIA682's way out
		// of H1, 8 m apart, as the hold ended).
		// Or taxiing in to swing onto it so (VECTOR.PRO #134, TNCM: WIA682
		// let go as WIA212 taxied the last metres to H2, 9 m apart): its
		// stand leg across the departure's way out, the arrival due there
		// before the departure, as their movers drive, is past it (one still
		// to push back is not: no forecast of its push).
		crossing := false
		depWay := airport.Occupied{Points: sampledWay(r.Points), HalfSpan: half}
		switch c.o.arr.State() {
		case traffic.ArrivalParking:
			// Its whole stand leg, not only what is left of it: the last
			// metres of its swing left nothing that met, and the departure
			// was let go 0.6 s before it stood (TNCM: WIA682 taxiing out of
			// H1 9 m from WIA212 still parking on H2).
			crossing = meetsPlace(in, depWay)
			if p := c.o.arr.Plan(); !crossing && p != nil && p.Route != nil {
				if leg, _ := standLeg(p.Route.Points); len(leg) >= 2 {
					crossing = meetsPlace(apronWay{leg, oh}, depWay)
				}
			}
		case traffic.ArrivalAwaitingTaxi, traffic.ArrivalTaxiing:
			if leg, to := standLeg(c.way); len(leg) >= 2 && meetsPlace(apronWay{leg, oh}, depWay) {
				legAt := airport.Occupied{Points: sampledWay(leg), HalfSpan: oh}
				crossing = it.dep.State() == traffic.TaxiAwaitingPushback ||
					it.driveOnce(driveKey{"drive", c.o.Tail, r, len(c.way), c.way[0], to}, func() float64 { return driveTime(c.way, to, om) }) <=
						it.driveOnce(driveKey{"leg", c.o.Tail, r, len(c.way), c.way[0], to}, func() float64 { return passTime(r.Points, half, legAt, model) })
			}
		}
		if !opposed && !crossing && (!meetsPlace(in, hold) || !c.o.onlyWayInPast(hold)) {
			continue
		}
		// Standing in that way in already, or with the arrival stopped
		// behind it: kept there it would stand in the arrival's way for
		// good; it goes first. Still on its stand (not pushed; started on
		// one it taxis out of, reported parked): passed as parked, it stays
		// (TNCM: WIA682 started on H1, WIA212's way in to H2 past it).
		st := it.dep.State()
		parked := st == traffic.TaxiAwaitingPushback || st == traffic.TaxiAwaitingTaxi && it.dep.FacesOut()
		if place, ok := it.placeNow(); !parked && ok && meetsPlace(in, place) || it.stoppedBehindMe(c.o) {
			continue
		}
		// When it will be by: at its exit (as counted above), then its own
		// drive along its way in until past where they meet.
		where := hold
		switch {
		case opposed:
			where = airport.Occupied{Points: met, HalfSpan: half}
		case crossing:
			where = depWay
		}
		what := "hold"
		switch {
		case opposed:
			what = "opposed"
		case crossing:
			what = "crossing"
		}
		pass := it.driveOnce(driveKey{what, c.o.Tail, r, len(c.way), c.way[0], 0}, func() float64 { return passTime(c.way, oh, where, om) })
		return c.o, time.Duration((c.before + pass) * float64(time.Second))
	}
	return nil, 0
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
// it asks again every pushPassRetry.
func (it *controlled) holdForWayIn(req string) bool {
	o, in := it.holdPointArrival()
	it.mu.Lock()
	if o == nil || it.request != req {
		if it.wayInHeld != "" {
			if it.view.DepartHeld == it.wayInHeld {
				it.view.DepartHeld = ""
			}
			if it.view.GroundHeld == "landing traffic to pass: "+it.wayInHeld {
				it.view.GroundHeld = ""
			}
			it.view.DepartHeldUntil = nil
			it.wayInHeld = ""
		}
		it.mu.Unlock()
		return false
	}
	it.wayInHeld = o.Tail
	it.view.GroundHeld, it.view.DepartHeld = "landing traffic to pass: "+o.Tail, o.Tail
	until := it.cc.clock.Now().Add(in)
	it.view.DepartHeldUntil = &until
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
