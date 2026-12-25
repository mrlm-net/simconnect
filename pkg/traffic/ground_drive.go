package traffic

import (
	"fmt"
	"math"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
)

// groundDrive is the injected ground driving shared by arrivals and
// departures (#309, #320), so both follow the same rules: the mover, the
// phase lights with strobes and landing lights added while crossing a
// runway, the runway-crossing zones between hold-short lines and their
// clearance holds, and the taxi light a moment after the landing lights.
type groundDrive struct {
	injector *Injector
	object   uint32
	graph    *airport.Graph
	prof     MotionProfile
	clock    func() time.Time
	record   func(desc string, err error)

	// inbound: an arrival's, landed and taxiing in (GroundPicture
	// ReportInbound): it keeps priority over a departure coming the other
	// way.
	inbound bool

	mover    *GroundMover
	lastStep time.Time
	frameDt  float64 // seconds since the previous frame
	// simNow: the simulator's clock (SIMULATION TIME) of the frame being
	// handled; simLast, simAt: of the last frame stepped, at lastStep then.
	simNow, simLast float64
	simAt           time.Time
	// lead, when set, is how far along the path a follow-me car ahead lets
	// the aircraft go (#890); ok false: no limit.
	lead func() (at float64, ok bool)

	lights Lights // phase lights; logo and wing stay as the aircraft had them
	// noLogo: a light aircraft, with neither logo nor wing light (live,
	// OKFHP: an FSLTL King Air parked with its tail light flashing).
	noLogo   bool
	crossing bool // strobes and landing lights added for a runway crossing
	// ignoreRunway is excluded from the geometric crossing check (the runway
	// being vacated or lined up on); -1 for none.
	ignoreRunway int
	taxiLightAt  time.Time // the taxi light comes on then, once

	// stopBar: a lit stop bar its crew stops at though cleared past it
	// (HoldAtStopBar, #1765), in path distance; not a clearance limit, so
	// no clearance lifts it, only ClearStopBar.
	stopBar     float64
	stopBarNode airport.NodeID
	hasStopBar  bool

	crossZones      []crossZone
	nextCross       int  // next crossing zone ahead
	crossClears     int  // crossing clearances not used yet
	holdAtCrossings bool // stop short of crossings until cleared

	// Ground traffic (#334): the picture shared with the other aircraft,
	// and whether this one follows the traffic ahead (while taxiing).
	picture       *GroundPicture
	followTraffic bool
	// stopFloor: traffic stops it no nearer than this along its path: still
	// on the runway it backtracks, it brakes for what is ahead but never
	// stands on the runway for it (#1640). 0 none.
	stopFloor float64
	// runwayAhead: on its landing roll, not following the traffic, it
	// brakes for an aircraft on its way ahead, up to runwayTo along its path
	// (clear of the runway there; 0 all of it) (brakeForRunwayAhead, #1680).
	runwayAhead bool
	runwayTo    float64
	// headOn: on its landing roll it stands for one coming the other way
	// on the runway whose way off is behind it (brakeForRunwayAhead,
	// #1680): it vacates first where it can (ArrivalController).
	headOn bool
	// bodyFacing: following the traffic, the body it stops for faces it,
	// at bodyAt along its path (followAhead): a backtrack's way off beyond
	// it turns off sooner (ArrivalController.turnOffNearest, #1680).
	bodyFacing bool
	bodyAt     float64
	// seeStanding: not following traffic, it still stops for what stands on
	// its way (stopForStanding).
	seeStanding bool
	// planned is the way it will taxi, reported while it waits for its taxi
	// clearance (#452).
	planned []airport.LatLon
	// givingWay is the aircraft it gives way to now (followAhead), 0 none;
	// giveWayAt where it stops for it (hasGiveWayAt).
	givingWay    uint32
	giveWayAt    airport.LatLon
	hasGiveWayAt bool
	// blockedBy is the aircraft ahead it stops behind (followAhead), 0 none.
	blockedBy uint32
	// facing: blockedBy is oncoming, held clear of at a junction (#775).
	facing    bool
	trafficAt time.Time // last look ahead (every TrafficCheckEvery)
	// The head-on decision (oncoming) for onPath, made at onAt: where it
	// holds (onS along the path), for whom, and whether; way: wayPath
	// sampled every oncomingStep, its intent from where it is.
	onPath  *GroundPath
	onAt    time.Time
	onS     float64
	onOther uint32
	onHold  bool
	// onNear: where it stops short of the other's way, holding (nearWay).
	onNear  float64
	wayPath *GroundPath
	way     []airport.LatLon

	// A stop of its own on the path (a de-icing pad, #323), apart from the
	// clearance limit: no taxi clearance takes it away.
	padStop float64
	hasPad  bool

	// Progressive taxi (#322): the clearance limit on the current path.
	limit     float64
	hasLimit  bool
	limitNode airport.NodeID
	// holdSeen: a holding point's distance along the path (aheadOf).
	holdSeen holdOnRoute

	// cycle: the wait cycle it was last found in (reportWait), said in
	// stoppedBy; "" none.
	cycle  string
	waitOn uint32

	// ripple: how it moves up in a queue (ground_ripple.go).
	ripple queueRipple
}

// advance steps the mover to now and places the aircraft.
func (d *groundDrive) advance() (GroundPose, error) {
	now := d.clock()
	dt := d.frameStep(now)
	d.frameDt = dt
	d.followAhead(now)
	if d.lead != nil && !d.mover.reverse {
		// Behind the follow-me car, whatever the traffic ahead allows.
		if at, ok := d.lead(); ok && (!d.mover.hasTraffic || at < d.mover.trafficAt) {
			d.mover.SetTrafficStop(at)
		}
	}
	pose := d.mover.Step(fromRestStep(d.mover, dt))
	return pose, d.injector.Place(d.object, pose)
}

// fromRestStepSeconds: a step from a standstill moves on at most this long
// (#1735). Standing, the aircraft is driven every StillInterval+1 frames
// (Detail), and its first step as it started to roll took the whole gap
// since the last (up to MaxFrameStepSeconds): one placement carried a
// second's travel, 0.26 m in a frame at a written 1 kt (TNCM). Rolling, it
// is driven every frame from the next one on (its frame detail).
const fromRestStepSeconds = 0.1

// fromRestStep is dt for mover's step: at most fromRestStepSeconds from a
// standstill.
func fromRestStep(m *GroundMover, dt float64) float64 {
	if m.v == 0 {
		return math.Min(dt, fromRestStepSeconds)
	}
	return dt
}

// frameStep is how far to move on this frame, from now: the simulator's own
// clock since the last frame stepped, so each frame moves on exactly as
// much as the simulator's did (stepped by our clock as the frames came
// in, a take-off roll at 148 kt moved 2.0, 2.7, 0.3, 2.6 m on frames of
// 0.02 s: judder, live SWR109 2026-10-17). Our clock where the simulator's
// is unknown, or when the step was restarted since (lastStep set anew).
func (d *groundDrive) frameStep(now time.Time) float64 {
	dt := math.Max(0, math.Min(now.Sub(d.lastStep).Seconds(), MaxFrameStepSeconds))
	simStep := 0.0
	if d.simNow > 0 && d.simLast > 0 && d.simAt.Equal(d.lastStep) {
		if s := d.simNow - d.simLast; s >= 0 && s <= MaxFrameStepSeconds {
			dt, simStep = s, s
			if s > 0 {
				countFrame(d, s)
			}
		}
	}
	d.lastStep, d.simLast, d.simAt = now, d.simNow, now
	if d.injector != nil {
		d.injector.noteSimStep(d.object, simStep)
	}
	return dt
}

// setInjectedLights changes the phase lights; logo and wing lights stay as
// the aircraft had them.
func (d *groundDrive) setInjectedLights(l Lights, desc string) {
	l.Logo, l.Wing = d.lights.Logo, d.lights.Wing
	if d.noLogo {
		l.Logo, l.Wing = false, false
	}
	d.lights = l
	d.applyLights(desc)
}

// applyLights sends the phase lights, with strobes and landing lights on
// while crossing a runway: the aircraft must be conspicuous on it.
func (d *groundDrive) applyLights(desc string) {
	l := d.lights
	if d.crossing {
		l.Strobe, l.Landing = true, true
	}
	d.record(desc, d.injector.SetLights(d.object, l))
}

// taxiLightDue switches the taxi light on once taxiLightAt has passed.
func (d *groundDrive) taxiLightDue() {
	if !d.taxiLightAt.IsZero() && !d.lights.Taxi && !d.clock().Before(d.taxiLightAt) {
		d.setInjectedLights(LightsTaxi, "lights taxi")
	}
}

// checkCrossing switches the crossing lights: between the hold-short lines
// of a crossing, from just after the nose gear passes the first until a
// moment after the tail has passed the opposite one, and whenever the nose
// gear or the reference point is within RunwayClearMeters of a runway other
// than ignoreRunway.
func (d *groundDrive) checkCrossing(pose GroundPose) {
	on := false
	for _, z := range d.crossZones {
		if pose.Distance >= z.from+CrossingOnMeters && pose.Distance-d.prof.WheelbaseMeters-CrossingTailMeters <= z.to {
			on = true
		}
	}
	nose := NoseGear(pose.Position, pose.Heading, d.prof)
	for _, p := range []airport.LatLon{nose, pose.Position} {
		if r := d.graph.RunwayAt(p, RunwayClearMeters); r >= 0 && r != d.ignoreRunway {
			on = true
		}
	}
	if on != d.crossing {
		d.crossing = on
		desc := "lights runway crossing off"
		if on {
			desc = "lights runway crossing"
		}
		d.applyLights(desc)
	}
}

// stoppedBy is why the aircraft stands still short of the end of its path,
// "" when it moves or has arrived: traffic ahead or given way to (with the
// object, "traffic ahead #123"), a crossing hold, its clearance limit, a
// de-icing pad, else where it stands against its stops — for the log, so a
// stuck aircraft says why (live, OKSTM stopped 39 m short of the holding
// point with nothing near).
func (d *groundDrive) stoppedBy(pose GroundPose) string {
	m := d.mover
	if m == nil || !pose.Stopped {
		return ""
	}
	s, end := pose.Distance, m.path.Length()
	if s >= end-1 {
		return ""
	}
	if m.hasTraffic && m.trafficAt <= m.hold && s >= m.trafficAt-2 {
		why := fmt.Sprintf("traffic ahead #%d", d.blockedBy)
		switch {
		case m.giveWay:
			why = fmt.Sprintf("giving way to #%d", d.givingWay)
		case d.facing:
			why = fmt.Sprintf("holding for oncoming #%d", d.blockedBy)
		}
		if d.cycle != "" {
			why += " (" + d.cycle + ")"
		}
		return why
	}
	if s >= m.hold-2 {
		switch {
		case d.hasPad && math.Abs(m.hold-d.padStop) < 0.5:
			return "de-icing pad"
		case d.hasLimit && math.Abs(m.hold-d.limit) < 0.5:
			return "clearance limit"
		case d.holdAtCrossings && d.nextCross < len(d.crossZones):
			return "hold short of runway " + d.crossZones[d.nextCross].runway + " (crossing)"
		}
		return fmt.Sprintf("hold at %.0f m of %.0f m", m.hold, end)
	}
	return fmt.Sprintf("stopped at %.0f m of %.0f m (hold %.0f m, traffic stop %v at %.0f m)", s, end, m.hold, m.hasTraffic, m.trafficAt)
}

// holdNextCrossing sets the hold short of the next runway crossing ahead,
// skipping crossings already cleared (holdAtCrossings).
func (d *groundDrive) holdNextCrossing() {
	for d.holdAtCrossings && d.nextCross < len(d.crossZones) && d.crossClears > 0 {
		d.crossClears--
		d.nextCross++
	}
	d.updateHold()
}

// updateHold holds the mover at the nearer of the next uncleared crossing
// (holdAtCrossings) and the clearance limit, or nowhere.
func (d *groundDrive) updateHold() {
	h := math.Inf(1)
	if d.holdAtCrossings && d.nextCross < len(d.crossZones) {
		h = d.crossZones[d.nextCross].from - HoldShortStopMeters
	}
	if d.hasLimit {
		h = math.Min(h, d.limit)
	}
	if d.hasPad {
		h = math.Min(h, d.padStop)
	}
	if d.hasStopBar {
		h = math.Min(h, d.stopBar)
	}
	if math.IsInf(h, 1) {
		d.mover.ClearHold()
	} else {
		d.mover.HoldAt(h)
	}
}

// setLimit clears the aircraft up to a route node on the current path (the
// nose gear stops on it, or HoldShortStopMeters short of a hold-short
// line). It fails for a node not ahead on the path.
func (d *groundDrive) setLimit(node airport.NodeID) error {
	if d.mover == nil || int(node) < 0 || int(node) >= len(d.graph.Nodes) {
		return ErrNotOnRoute
	}
	n := d.graph.Nodes[node]
	dist, off := d.mover.Path().DistanceTo(n.Position)
	if off > 15 || dist <= d.mover.Pose().Distance+1 {
		return ErrNotOnRoute
	}
	if n.HoldShort != nil {
		dist -= HoldShortStopMeters
	}
	d.limit, d.hasLimit, d.limitNode = dist, true, node
	d.updateHold()
	return nil
}

// clearLimit removes the clearance limit.
func (d *groundDrive) clearLimit() {
	d.hasLimit, d.limitNode = false, -1
	if d.mover != nil {
		d.updateHold()
	}
}

// atLimit reports whether the aircraft has stopped at its clearance limit.
func (d *groundDrive) atLimit(pose GroundPose) bool {
	return d.hasLimit && pose.Stopped && pose.Distance >= d.limit-0.5
}

// crossingCleared releases the hold short of the next crossing and sets the
// one after it.
func (d *groundDrive) crossingCleared() {
	d.nextCross++
	d.holdNextCrossing()
}

// atCrossingHold reports whether the aircraft has stopped at the hold-short
// line of the next crossing, and names its runway.
func (d *groundDrive) atCrossingHold(pose GroundPose) (string, bool) {
	if !d.holdAtCrossings || d.nextCross >= len(d.crossZones) || !pose.Stopped {
		return "", false
	}
	z := d.crossZones[d.nextCross]
	return z.runway, pose.Distance >= z.from-HoldShortStopMeters-1
}

// holdOnPath is a hold-short node on an injected path.
type holdOnPath struct {
	runway, index int
	node          airport.NodeID
	dist          float64
}

// crossZone is a runway crossing between two hold-short lines on the path,
// in path distance.
type crossZone struct {
	from, to float64
	runway   string
	// nodes are its hold-short nodes, where it enters and leaves the runway.
	nodes [2]airport.NodeID
}

// crossingHolds is where the crossings ahead hold the aircraft, s metres
// along its path (#1532): at, the hold-short node of the first crossing it
// is not cleared over (-1 none), and past, appended to, the hold-short nodes
// of the crossings before it that it is cleared over and has not passed.
func (d *groundDrive) crossingHolds(s float64, past []airport.NodeID) (airport.NodeID, []airport.NodeID) {
	for k, z := range d.crossZones {
		if d.holdAtCrossings && k >= d.nextCross {
			return z.nodes[0], past
		}
		if s < z.from {
			past = append(past, z.nodes[0])
		}
		if s < z.to {
			past = append(past, z.nodes[1])
		}
	}
	return -1, past
}

// crossingZones pairs consecutive hold-shorts of the same runway with the
// route crossing that runway between them (route holds the route points the
// hold indexes refer to).
func crossingZones(g *airport.Graph, route []airport.LatLon, holds []holdOnPath) []crossZone {
	var zones []crossZone
	for k := 1; k < len(holds); k++ {
		a, b := holds[k-1], holds[k]
		if a.runway != b.runway {
			continue
		}
		mid := airport.LatLon{Lat: (route[a.index].Lat + route[b.index].Lat) / 2, Lon: (route[a.index].Lon + route[b.index].Lon) / 2}
		crosses := g.RunwayAt(mid, 0) == a.runway
		for j := a.index + 1; j < b.index && !crosses; j++ {
			crosses = g.RunwayAt(route[j], 0) == a.runway
		}
		if crosses {
			zones = append(zones, crossZone{a.dist, b.dist, g.Layout.Runways[a.runway].Name(), [2]airport.NodeID{a.node, b.node}})
		}
	}
	return zones
}

// surfaceRamp moves a control surface (percent) towards target at rate
// percent per second.
type surfaceRamp struct{ pct, target, rate float64 }

// step moves the surface and reports whether it moved.
func (r *surfaceRamp) step(dt float64) bool {
	if r.pct == r.target || r.rate <= 0 {
		return false
	}
	if r.pct < r.target {
		r.pct = math.Min(r.target, r.pct+r.rate*dt)
	} else {
		r.pct = math.Max(r.target, r.pct-r.rate*dt)
	}
	return true
}

// offsetHeading returns the point d meters from p along heading (true
// degrees), in local meters.
func offsetHeading(p airport.LatLon, heading, d float64) airport.LatLon {
	h := heading * math.Pi / 180
	kx := metersPerDegree * math.Cos(p.Lat*math.Pi/180)
	return airport.LatLon{Lat: p.Lat + math.Cos(h)*d/metersPerDegree, Lon: p.Lon + math.Sin(h)*d/kx}
}

// alongHeading is how far q lies from p along heading (negative behind).
func alongHeading(p airport.LatLon, heading float64, q airport.LatLon) float64 {
	h := heading * math.Pi / 180
	kx := metersPerDegree * math.Cos(p.Lat*math.Pi/180)
	return (q.Lon-p.Lon)*kx*math.Sin(h) + (q.Lat-p.Lat)*metersPerDegree*math.Cos(h)
}

// pathLen is p's length in meters, at its first point's scale (an
// airport's paths: the scale changes by less than a part in ten thousand).
func pathLen(p []airport.LatLon) float64 {
	if len(p) < 2 {
		return 0
	}
	kx := metersPerDegree * math.Cos(p[0].Lat*math.Pi/180)
	d := 0.0
	for i := 1; i < len(p); i++ {
		dx, dy := (p[i].Lon-p[i-1].Lon)*kx, (p[i].Lat-p[i-1].Lat)*metersPerDegree
		d += math.Sqrt(dx*dx + dy*dy)
	}
	return d
}

// leadInAhead reports whether a route reaches (or leaves) the stand through
// a lead-in junction ahead of the parked aircraft (it faces the taxilane
// there): a departure then taxis straight out without a pushback and an
// arrival has to turn around on the apron to park. Stands can have lead-ins
// on both sides, so it depends on the route, not the stand alone.
func leadInAhead(g *airport.Graph, parking int, junction airport.LatLon) bool {
	p := g.Layout.Parking[parking]
	return alongHeading(p.Position, p.Heading, junction) > 0
}

// runwayClosingKts: how fast one coming the other way on the runway is
// taken to close in (backtracking or taxiing), for how far a landing roll
// looks ahead (brakeForRunwayAhead).
const runwayClosingKts = 20.0

// brakeForRunwayAhead stops a landing roll behind an aircraft standing or
// moving on its way ahead, at the traffic gap from its body (#1680: at
// TNCM a B738 rolled out at 43 kt through an A321 backtracking on the
// runway, 0.9 m apart). Only a body ahead: on the runway it gives way to
// nobody crossing. It looks as far as braking from its speed and the
// other's closing speed takes, so it is never found too near to brake at
// a rate.
//
// One past runwayTo, off the runway, it brakes for as a backtrack does
// (stopFloor, #1640): never to stand on the runway for it, unless the body
// leaves no room clear of it.
//
// One coming the other way along the runway to turn off it ahead of this
// one: it holds short of that way off, at the junction, for the other to
// turn off there (#775); were it past it already, the two would stand nose
// to nose with neither way off free, and headOn asks for it to vacate first.
func (d *groundDrive) brakeForRunwayAhead(now time.Time) {
	if d.picture == nil || d.mover == nil || now.Sub(d.trafficAt) < TrafficCheckEvery {
		return
	}
	d.trafficAt = now
	half := d.prof.SpanMeters / 2
	if half <= 0 {
		half = DefaultHalfSpanMeters
	}
	m := d.mover
	s0, path := m.Pose().Distance, m.Path()
	noseTip := (pushNoseFactor - 1) * d.prof.WheelbaseMeters
	vc := runwayClosingKts * ktsToMS
	decel := math.Max(m.p.Decel, 0.1)
	look := math.Max(TrafficLookMeters, m.v*m.v/(2*decel)+vc*m.v/decel+(m.v+vc)*SpeedResponseSeconds+noseTip+TrafficGapMeters)
	pose := m.Pose()
	body, who := d.picture.blockingAhead(d.object, pose.Position, pose.Heading, path, s0, look, half, now)
	d.facing, d.headOn = false, false
	stop := math.Inf(1)
	clearTo := runOnLimit(noseTip, body, math.Inf(1), 0, false)
	if !math.IsInf(body, 1) {
		stop = body - noseTip - TrafficGapMeters
		if d.runwayTo > 0 && body > d.runwayTo {
			stop = math.Max(stop, math.Min(d.runwayTo+backtrackClearM, clearTo))
		}
		d.blockedBy = who.id
		d.facing = math.Abs(headingDiff(who.hdg, localBearing(path.PointAt(math.Max(s0, body-5)), path.PointAt(body)))) >= oncomingDeg
	} else {
		d.blockedBy = 0
	}
	if path != d.onPath || now.Sub(d.onAt) >= OncomingCheckEvery {
		d.onPath, d.onAt = path, now
		d.onS, d.onOther, d.onHold = d.picture.oncoming(d.object, path, s0, half, now)
		d.onNear = d.onS
		if !math.IsInf(d.onS, 1) {
			d.onNear = d.picture.nearWay(d.onOther, path, s0, d.onS, half)
		}
	}
	held := false
	// Held there, it stays held, its stop behind its nose by then; one
	// found too near rolls on, braking, no further than the shared
	// stretch.
	if at := d.onS; !math.IsInf(at, 1) && at-s0 <= look && at > s0 && (d.runwayTo <= 0 || at <= d.runwayTo) {
		hs := d.junctionStopTo(path, s0, d.onNear-noseTip-TrafficGapMeters, noseTip, half+DefaultHalfSpanMeters+GiveWayMarginMeters, at)
		if hs < stop {
			stop, d.blockedBy, d.facing, held = hs, d.onOther, true, true
			clearTo = math.Min(clearTo, math.Max(hs+TrafficOverrunMeters, at-noseTip))
		}
	}
	if held {
		d.picture.ReportHeldFor(d.object, d.onOther)
	}
	// Stopped behind one in its way (not one held for): told to the one
	// ahead, which goes on for it (blockingAhead, #1761 c).
	behind := uint32(0)
	if !held && !d.facing && !math.IsInf(body, 1) {
		behind = who.id
	}
	d.picture.ReportBehind(d.object, behind)
	if math.IsInf(stop, 1) {
		m.ClearTrafficStop()
		return
	}
	// Nose to nose on the runway, its way off behind the other: neither
	// goes on (#1680).
	d.headOn = !held && d.facing && (d.runwayTo <= 0 || body <= d.runwayTo)
	m.SetTrafficStop(stop)
	m.runOnTo = math.Max(s0, math.Min(path.Length(), clearTo))
}

// followAhead stops the mover behind the traffic ahead on its path, at a
// safe gap from its body, while taxiing (#334).
func (d *groundDrive) followAhead(now time.Time) {
	if d.mover != nil && d.mover.reverse {
		return // a pushback keeps its own traffic stop (holdPushForTraffic)
	}
	if d.picture == nil || !d.followTraffic || d.mover == nil {
		d.givingWay, d.cycle = 0, ""
		if d.picture != nil && d.object != 0 {
			d.picture.ReportWait(d.object, 0, WaitNone, now)
		}
		if d.mover != nil && !d.runwayAhead {
			d.mover.ClearTrafficStop()
			d.stopForStanding(now)
		}
		if d.picture != nil && d.object != 0 {
			d.picture.ReportIntent(d.object, nil) // not taxiing: no intent (#775)
			if !d.runwayAhead {
				d.picture.ReportBehind(d.object, 0) // on the runway: brakeForRunwayAhead's
			}
			d.picture.ReportHeldFor(d.object, 0)
			d.picture.ReportInbound(d.object, d.inbound)
			if len(d.planned) > 0 {
				d.picture.ReportPlanned(d.object, d.planned, d.prof.SpanMeters/2)
			} else {
				d.picture.ReportPath(d.object, nil, 0)
			}
		}
		if d.runwayAhead {
			d.brakeForRunwayAhead(now)
		}
		return
	}
	if now.Sub(d.trafficAt) < TrafficCheckEvery {
		return // the stop is a place on the path: it holds until the next look
	}
	d.trafficAt = now
	half := d.prof.SpanMeters / 2
	if half <= 0 {
		half = DefaultHalfSpanMeters
	}
	s0 := d.mover.Pose().Distance
	path := d.mover.Path()
	pose := d.mover.Pose()
	body, who := d.picture.blockingAhead(d.object, pose.Position, pose.Heading, path, s0, TrafficLookMeters, half, now)
	d.blockedBy, d.facing, d.bodyFacing, d.bodyAt = 0, false, false, body
	if !math.IsInf(body, 1) {
		d.blockedBy = who.id
	}
	stop := math.Inf(1)
	noseTip := (pushNoseFactor - 1) * d.prof.WheelbaseMeters // ahead of the nose gear
	if !math.IsInf(body, 1) {
		stop = body - noseTip - TrafficGapMeters - d.ripple.draw(d.object).gap // its own spacing
		// Facing an aircraft coming the other way, keep the last junction
		// before it clear: it turns off there (#444).
		if math.Abs(headingDiff(who.hdg, localBearing(path.PointAt(math.Max(s0, body-5)), path.PointAt(body)))) >= oncomingDeg {
			d.bodyFacing = true
			oh := who.half
			if oh <= 0 {
				oh = DefaultHalfSpanMeters
			}
			stop = math.Min(stop, d.junctionStop(path, s0, math.Min(stop, body), noseTip, math.Max(half, oh)+GiveWayMarginMeters))
		}
	}
	// One coming the other way along the same taxiway further on (#775):
	// the one further from the shared stretch holds at its last junction
	// before it, clear for the other to pass; the nearer goes on.
	// Decided on both whole ways every OncomingCheckEvery (a new path at
	// once); held at once it is within OncomingLookMeters.
	if path != d.onPath || now.Sub(d.onAt) >= OncomingCheckEvery {
		d.onPath, d.onAt = path, now
		d.onS, d.onOther, d.onHold = d.picture.oncoming(d.object, path, s0, half, now)
		d.onNear = d.onS
		if d.onHold && !math.IsInf(d.onS, 1) {
			d.onNear = d.picture.nearWay(d.onOther, path, s0, d.onS, half)
		}
	}
	d.picture.ReportInbound(d.object, d.inbound)
	heldFor := uint32(0)
	if at, o, hold := d.onS, d.onOther, d.onHold; hold && !math.IsInf(at, 1) && at-s0 <= OncomingLookMeters && !d.picture.Released(d.object, o, now) {
		heldFor = o
		hs := d.junctionStopTo(path, s0, d.onNear-noseTip-TrafficGapMeters, noseTip, half+DefaultHalfSpanMeters+GiveWayMarginMeters, at)
		if hs < stop {
			stop = hs
			d.blockedBy, d.facing = o, true
		}
	}
	d.picture.ReportHeldFor(d.object, heldFor)
	// Give way where routes cross or merge: stop short of the conflict
	// (its first point is already a half-span away from the other path).
	gw, whom := d.picture.giveWayTo(d.object, path, s0, GiveWayLookMeters, half, now)
	if whom != 0 && d.picture.Released(d.object, whom, now) {
		gw, whom = math.Inf(1), 0 // let go to break a wait cycle (ground_cycle.go)
	}
	giving := false // the give-way point is the stop, not traffic ahead
	if !math.IsInf(gw, 1) {
		at := gw - (pushNoseFactor-1)*d.prof.WheelbaseMeters - TrafficGapMeters
		// At the last junction before it, clear of it, as told: not turned
		// into the stretch the other comes along (live, LKPR: TVS770, told
		// to give way to TVS1309, turned into J and met it nose to nose).
		if at >= s0-1 {
			oh := DefaultHalfSpanMeters
			at = d.junctionStop(path, s0, at, noseTip, math.Max(half, oh)+GiveWayMarginMeters)
		}
		// In the junction already (past where it would have stopped): it
		// clears the junction rather than stopping in it — live, QTR1788 was
		// pulled up short inside a crossing. Short of the stop it still gives
		// way, and the traffic actually ahead on its path (body) still stops it.
		if at < s0-1 && !d.picture.pushingNow(whom) { // a pushback is given way to always
			whom, gw = 0, math.Inf(1)
		} else if at < stop {
			stop, giving = at, true
		}
	}
	if !giving && !d.facing && d.blockedBy != 0 {
		stop = d.ripple.hold(d.object, d.mover, s0, stop, now) // moves up only once the gap opened, after its reaction
	} else {
		d.ripple.reset()
	}
	d.givingWay = whom
	behind := uint32(0) // stopped behind one in its way (not one held for)
	if !d.facing {
		behind = d.blockedBy
	}
	d.picture.ReportBehind(d.object, behind)
	d.hasGiveWayAt = false
	clearTo := runOnLimit(noseTip, body, gw, d.onNear, d.onHold)
	if d.stopFloor > 0 {
		// Still on the runway only a body ahead stops it there: it has
		// priority over the ways that cross its way off.
		clearTo = runOnLimit(noseTip, body, math.Inf(1), 0, false)
	}
	floor := math.Inf(-1)
	if d.stopFloor > 0 {
		floor = math.Min(d.stopFloor, clearTo)
	}
	switch {
	case math.IsInf(stop, 1):
		d.mover.ClearTrafficStop()
	case giving:
		d.mover.SetGiveWayStop(math.Max(stop, floor))
		d.giveWayAt, d.hasGiveWayAt = path.PointAt(stop), true
	default:
		d.mover.SetTrafficStop(math.Max(stop, floor))
	}
	// Too near to brake onto at a rate, it may run on, never nearer to
	// what it stops for than its clearance (runOnLimit).
	d.mover.runOnTo = math.Max(s0, math.Min(path.Length(), clearTo))
	// Where this aircraft will drive next, for the others to give way: the
	// points ahead of it, none when it is not going anywhere (holding at a
	// limit or a hold-short takes no priority over moving traffic).
	to := math.Min(math.Min(d.mover.stop(), path.Length()), s0+GiveWayLookMeters)
	var ahead []airport.LatLon
	for s := s0 + trafficBodyStep; s <= to; s += trafficBodyStep {
		ahead = append(ahead, path.PointAt(s))
	}
	d.picture.ReportPath(d.object, ahead, half)
	// Where it means to go, past any stop, to the end of its way: oncoming
	// traffic holds clear. Sampled once per path, reported from here on.
	if d.wayPath != path {
		d.wayPath, d.way = path, d.way[:0:0]
		for s := 0.0; s < path.Length(); s += oncomingStep {
			d.way = append(d.way, path.PointAt(s))
		}
		d.way = append(d.way, path.PointAt(path.Length()))
	}
	d.picture.ReportIntent(d.object, d.way[min(int(s0/oncomingStep), len(d.way)-1):])
	d.reportWait(giving, whom, now)
}

// reportWait reports what it stands stopped for now (GroundPicture
// ReportWait) and breaks a wait cycle through it (BreakWaitCycle, #112
// VECTOR.PRO): the cycle is said in stoppedBy.
func (d *groundDrive) reportWait(giving bool, whom uint32, now time.Time) {
	pose, m := d.mover.Pose(), d.mover
	on, kind := uint32(0), WaitNone
	if pose.Stopped && m.hasTraffic && pose.Distance >= m.stop()-2 {
		switch {
		case giving && whom != 0:
			on, kind = whom, WaitGiveWay
		case d.facing && d.blockedBy != 0:
			on, kind = d.blockedBy, WaitOncoming
		case d.blockedBy != 0:
			on, kind = d.blockedBy, WaitBehind
		}
	}
	d.picture.ReportWait(d.object, on, kind, now)
	if on != d.waitOn {
		d.waitOn, d.cycle = on, "" // another wait: the cycle said was another's
	}
	if on == 0 {
		return
	}
	if said, _ := d.picture.BreakWaitCycle(d.object, now); said != "" {
		d.cycle = said
		if d.record != nil {
			d.record(said, nil)
		}
	}
}

// runOnLimit is how far along its path an aircraft with its nose tip
// noseTip ahead may run on braking at a rate (GroundMover.runOnTo): its
// nose stays the clearance of the latest stop for traffic (the gap less
// TrafficOverrunMeters) from the body ahead, from the point it gives way
// at and from an oncoming one's way.
func runOnLimit(noseTip, body, giveWay, oncoming float64, holds bool) float64 {
	at := math.Min(body, giveWay)
	if holds {
		at = math.Min(at, oncoming)
	}
	return at - noseTip - (TrafficGapMeters - TrafficOverrunMeters)
}

// stopForStanding stops it short of what stands on its way
// (ReportStanding) where it follows no traffic, on the rollout (#1632: an
// arrival drove through the fire trucks on its exit). As behind traffic:
// seen as far ahead and, found too near to stop the gap short of, braked
// for at a rate, running on no nearer than its clearance (runOnLimit).
func (d *groundDrive) stopForStanding(now time.Time) {
	if !d.seeStanding || d.picture == nil || !d.picture.anyStanding(now) {
		return
	}
	half := d.prof.SpanMeters / 2
	if half <= 0 {
		half = DefaultHalfSpanMeters
	}
	s0, path := d.mover.Pose().Distance, d.mover.Path()
	body, _ := d.picture.blockingOf(d.object, path, s0, TrafficLookMeters, half, true, now)
	if math.IsInf(body, 1) {
		return
	}
	noseTip := (pushNoseFactor - 1) * d.prof.WheelbaseMeters
	d.mover.SetTrafficStop(body - noseTip - TrafficGapMeters)
	d.mover.runOnTo = math.Max(s0, math.Min(path.Length(), runOnLimit(noseTip, body, math.Inf(1), 0, false)))
}

// oncomingDeg is how far from the path's heading an aircraft ahead faces to
// count as coming the other way.
const oncomingDeg = 120.0

// junctionCutMeters: a path turning at a junction passes this near its
// node at most (junctionStop).
const junctionCutMeters = 12.0

// junctionStop is where to stop, at most at stop, facing an oncoming
// aircraft further along path (#444): with the body, nose tip noseTip
// ahead of the reference, at least clear from every other branch of the
// last junction on the path before stop, so the oncoming aircraft can turn
// off there (LKPR, live: CSA273 stopped at the gap behind WZZ1529 with its
// nose over the Z junction WZZ1529 was to turn through; neither moved
// again). stop when there is no junction; s0, where it is, when no place
// behind is clear.
func (d *groundDrive) junctionStop(path *GroundPath, s0, stop, noseTip, clear float64) float64 {
	return d.junctionStopTo(path, s0, stop, noseTip, clear, stop+noseTip)
}

// junctionStopTo is junctionStop with the junction looked for up to upTo
// along path (at least the nose tip at the stop): holding for one coming
// the other way, the junction where the shared stretch begins, which the
// other turns off through (#1574).
func (d *groundDrive) junctionStopTo(path *GroundPath, s0, stop, noseTip, clear, upTo float64) float64 {
	g := d.graph
	if g == nil || stop <= s0 {
		return stop
	}
	upTo = math.Min(math.Max(upTo, stop+noseTip), path.Length())
	// The last junction on the path between here and the stop (well, within
	// the nose ahead of it: the stop is where the reference halts).
	const step = 2.0
	junction, sJ := airport.NodeID(-1), 0.0
	from, to := path.PointAt(s0), path.PointAt(upTo)
	reach := localDist(from, to) + upTo - s0 // a bound on how far the path strays
	for id, n := range g.Nodes {
		if n.Kind == airport.NodeParking || len(g.Adj[id]) < 3 || localDist(from, n.Position) > reach {
			continue
		}
		// Turning there, the path cuts the corner: the junction is where it
		// passes nearest, within junctionCutMeters (#1574: XPLY, AR2001
		// turning into the apron loop's leg held in its mouth, the junction
		// not seen).
		near, sNear := math.Inf(1), 0.0
		for s := s0; s <= upTo; s += step {
			dn := localDist(path.PointAt(s), n.Position)
			if dn <= 3 {
				near, sNear = dn, s
				break
			}
			if dn < near {
				near, sNear = dn, s
			}
		}
		if (near <= 3 || near <= junctionCutMeters && sNear > s0 && sNear+step <= upTo) && (sNear > sJ || junction < 0) {
			junction, sJ = airport.NodeID(id), sNear
		}
	}
	if junction < 0 {
		return stop
	}
	// Its other branches: those leaving it off the path (not back along it,
	// not on along it), walked a stretch as an aircraft turning there would.
	jp := g.Nodes[junction].Position
	back := localBearing(jp, path.PointAt(math.Max(0, sJ-10)))
	on := localBearing(jp, path.PointAt(math.Min(path.Length(), sJ+10)))
	var branch []airport.LatLon
	for _, e := range g.Adj[junction] {
		b := localBearing(jp, g.Nodes[e.To].Position)
		if !pushEdge(g, e) || math.Abs(headingDiff(b, back)) < 20 || math.Abs(headingDiff(b, on)) < 20 {
			continue
		}
		prev := jp
		for _, q := range walkTaxiway(g, junction, e.To, junctionBranchMeters) {
			for f := step; f < localDist(prev, q); f += step {
				branch = append(branch, offsetHeading(prev, localBearing(prev, q), f))
			}
			branch = append(branch, q)
			prev = q
		}
	}
	if len(branch) == 0 {
		return stop
	}
	for s := math.Min(stop, sJ); s > s0; s -= step {
		free := true
		for x := s; free; x += step {
			x = math.Min(x, s+noseTip) // up to the nose tip itself
			p := path.PointAt(x)
			for _, q := range branch {
				if localDist(p, q) < clear {
					free = false
					break
				}
			}
			if x >= s+noseTip {
				break
			}
		}
		if free {
			return s
		}
	}
	return s0
}

// reportGround puts this aircraft in the ground picture.
func (d *groundDrive) reportGround(id uint32, pos airport.LatLon, hdg float64, now time.Time) {
	if d.picture != nil && id != 0 {
		d.picture.Report(id, pos, hdg, d.prof, now)
	}
}

// applyPendingLimit sets a clearance limit given before the taxi path
// existed (during the pushback, the approach or the rollout). A limit no
// longer ahead (passed during the push or on the runway exit) holds the
// aircraft where it is, never beyond its clearance, and returns
// ErrNotOnRoute for the caller to report: it waits for a new clearance.
func (d *groundDrive) applyPendingLimit(node airport.NodeID) error {
	err := d.setLimit(node)
	if err == nil || d.mover == nil {
		return err
	}
	d.limit, d.hasLimit, d.limitNode = d.mover.Pose().Distance, true, node
	d.updateHold()
	return fmt.Errorf("%w: node %d was passed before the taxi started; holding for a new clearance", ErrNotOnRoute, node)
}
