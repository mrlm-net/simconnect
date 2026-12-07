package traffic

import (
	"errors"
	"math"
	"sync"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/engine"
	"github.com/mrlm-net/simconnect/pkg/types"
)

// PushbackTug shows the tug of an injected pushback (#304). The departure
// calls Attach while the aircraft waits for pushback, Update on every frame
// until Done (with the aircraft's pose; pushing is false once the push has
// ended) and Remove if the departure is cancelled. SimObjectTug is the
// built-in implementation; a third-party integration (e.g. GSX) can take
// its place.
type PushbackTug interface {
	// Handle consumes the tug's own SimConnect messages.
	Handle(msg engine.Message) bool
	// Attach brings the tug to the aircraft, parked at pose.
	Attach(pose GroundPose) error
	// Update moves the tug with the aircraft while pushing, and away after.
	Update(pose GroundPose, pushing bool, dt float64) error
	// Done reports that the tug has left and needs no more updates.
	Done() bool
	// Remove takes the tug away at once.
	Remove() error
}

// SimObjectTug is a pushback tug spawned as a simulated object (a GSX
// FSDT_Pushback_* model, for example) and driven by the Injector: it sits on
// the nose gear during the push, then drives off and is removed.
type SimObjectTug struct {
	client engine.Client
	inj    *Injector
	title  string
	reqID  uint32
	prof   MotionProfile // the aircraft's: where its nose gear is
	// AheadMeters is how far the tug's reference point is ahead of the
	// aircraft's nose gear; YawDeg turns the tug against the aircraft
	// heading (0: the tug faces the way the aircraft does).
	AheadMeters, YawDeg float64
	// wayInBounded: its depot too far along the roads, it appeared on its
	// way in (TugWayInMaxMeters, or wayInMax).
	wayInBounded bool
	// wayInMax: its way in at most this long (SetWayInMax); 0
	// TugWayInMaxMeters.
	wayInMax float64
	// Layout is the airport, for the tug's way from its depot (the vehicle
	// parking spot nearest the stand, airport.Layout.VehicleDepots) to the
	// aircraft and back, on the vehicle roads (VehicleRoute). nil, or no
	// depot or road: it appears at the nose and drives off to the side.
	Layout       *airport.Layout
	vehicleYield // gives way to aircraft on its way (SetTraffic)

	mu        sync.Mutex
	objectID  uint32
	pose      GroundPose // last placed
	away      *GroundMover
	reversing bool    // backing off the nose, before driving away
	bar       float64 // tow bar direction, from the nose wheel to the tug
	haveBar   bool
	engine    vehicleEngine  // running, so its lights are on (tug_engine.go)
	lastNose  airport.LatLon // nose gear where it last moved
	haveNose  bool
	travelE   float64 // nose gear's way, east and north (m), its last tugTravelMeters counting most
	travelN   float64
	waitLeft  float64        // seconds to the drive-off after the push
	arrive    *GroundMover   // driving in from the depot; nil once at the nose
	depot     airport.LatLon // where it came from and goes back to
	haveDepot bool
	inPath    *GroundPath    // the way in planned (RetryCreate starts further on it)
	heldIn    float64        // seconds held on the way in, for aircraft or at gates
	retried   bool           // created again once (RetryCreate)
	stand     airport.LatLon // the nose gear on the stand, before the push
	stick     bool           // a stick tug (tug_bar.go): the tug turns on its bar
	rearAxle  float64        // a stick tug: its rear axle this far behind the model origin, bar straight
	barLen    float64        // a stick tug: the bar's pivot this far behind the model origin
	rel       float64        // a stick tug: its heading off the bar's, degrees clockwise
	barLimit  float64        // the bar off the aircraft axis at most (TowBarLimitDeg); 0: TugMaxBarDeg
	barSent   bool           // the bar's angle written once
	barShown  float64        // the bar's angle written last
	homing    bool           // driving back to the depot
	backMore  int            // backed off further, its way home too near the aircraft (#1693)
	err       error          // from the takeover, reported by Update
	done      bool
}

// NewSimObjectTug creates a tug of the given ground vehicle title for an
// aircraft moving with prof; reqID is the SimConnect request ID of its
// creation (one per tug).
func NewSimObjectTug(client engine.Client, inj *Injector, title string, reqID uint32, prof MotionProfile) *SimObjectTug {
	t := &SimObjectTug{client: client, inj: inj, title: title, reqID: reqID, prof: prof,
		AheadMeters: TugAheadMeters, YawDeg: TugYawDeg, waitLeft: TugDisconnectSeconds}
	if s, ok := stickTugFor(title); ok {
		t.stick, t.rearAxle, t.barLen = true, s.rearAxleM, s.barM
	}
	return t
}

// The tug is moved by its rear axle (t.pose: the point that tracks its way,
// so it never slides) and shown by its model origin. For a stick tug the
// origin is the bar's hook end: the bar's pivot on the tug is rearAxle -
// barLen ahead of the axle, the hook barLen on along the bar, which is rel
// off the tug's heading. For other tugs the axle and the origin are one.

// origin is where the model goes, and its heading, for the tug at p.
func (t *SimObjectTug) origin(p GroundPose) GroundPose {
	if !t.stick {
		return p
	}
	pivot := offsetHeading(p.Position, p.Heading, t.rearAxle-t.barLen)
	p.Heading = normDeg(p.Heading - t.rel)
	p.Position = offsetHeading(pivot, p.Heading, t.barLen)
	return p
}

// axle is the tug whose model origin is at o, its bar rel off its heading.
func (t *SimObjectTug) axle(o GroundPose) GroundPose {
	if !t.stick {
		return o
	}
	pivot := offsetHeading(o.Position, o.Heading+180, t.barLen)
	o.Heading = normDeg(o.Heading + t.rel)
	o.Position = offsetHeading(pivot, o.Heading+180, t.rearAxle-t.barLen)
	return o
}

// follow turns a stick tug on its bar as it pushes: the bar's pivot goes
// where the bar puts it and the rear axle trails it (it rolls, never slides),
// the tug at most TugMaxTugDeg off the bar. o is the model's new place on the
// nose wheel. t.mu held.
func (t *SimObjectTug) follow(o GroundPose) {
	pivot := offsetHeading(o.Position, o.Heading+180, t.barLen)
	heading := localBearing(t.pose.Position, pivot)
	if localDist(t.pose.Position, pivot) < 0.5 {
		heading = t.pose.Heading
	}
	t.rel = math.Max(-TugMaxTugDeg, math.Min(TugMaxTugDeg, headingDiff(o.Heading, heading)))
}

// easeBar brings a stick tug back in line with its bar once off the nose
// (the bar swings straight about its pivot). t.mu held.
func (t *SimObjectTug) easeBar(dt float64) {
	if t.rel == 0 {
		return
	}
	// The tug stays (t.pose, its axle and heading); the bar swings.
	t.rel *= math.Exp(-dt / TugBarEaseSeconds)
	if math.Abs(t.rel) < 0.05 {
		t.rel = 0
	}
}

// writeBar writes a stick tug's bar angle (WAGON BACK LINK ORIENTATION)
// once it is ours, and again when it has turned TugBarResendDeg since; a
// refused write is tried again on the next update. t.mu held.
func (t *SimObjectTug) writeBar() {
	if !t.stick || t.objectID == 0 {
		return
	}
	v := TugBarStraight + TugBarSign*t.rel
	if t.barSent && math.Abs(v-t.barShown) < TugBarResendDeg && (v != TugBarStraight || t.barShown == TugBarStraight) {
		return
	}
	if t.inj.SetTowbarAngle(t.objectID, v) == nil {
		t.barSent, t.barShown = true, v
	}
}

// BarTurnDeg is a stick tug's heading off its bar (degrees clockwise: the
// tug's turn on its bar, which the simulator shows as WAGON BACK LINK
// ORIENTATION TugBarStraight + TugBarSign x it); ok false for a towbarless
// tug (#102 VECTOR.PRO).
func (t *SimObjectTug) BarTurnDeg() (float64, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.rel, t.stick
}

// ObjectID is the tug's simulated object, 0 until it has been created.
func (t *SimObjectTug) ObjectID() uint32 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.objectID
}

// at is where the tug is for an aircraft pose: its model origin
// AheadMeters from the nose gear along the bar (t.axle of it).
func (t *SimObjectTug) at(pose GroundPose) GroundPose {
	return t.axle(t.onNose(pose))
}

// onNose is where the tug's model goes for an aircraft pose: AheadMeters
// from the nose gear along the bar, turned YawDeg from it.
func (t *SimObjectTug) onNose(pose GroundPose) GroundPose {
	nose := NoseGear(pose.Position, pose.Heading, t.prof)
	bar := pose.Heading
	if t.haveBar {
		bar = t.bar
	}
	return GroundPose{Position: offsetHeading(nose, bar, t.AheadMeters), Heading: normDeg(bar + t.YawDeg), GroundSpeedKts: pose.GroundSpeedKts}
}

// steer turns the tow bar with the push: the tug pushes the nose wheel along
// the bar, so the bar points against the nose wheel's direction of travel
// (swinging out in the arc), within TugMaxBarDeg of the aircraft axis and
// eased over TugBarSeconds. The direction of travel is the nose wheel's way
// over its last tugTravelMeters, taken every frame: turned only once the
// nose wheel had moved 5 cm, by one frame's ease, the tug stood still every
// other frame of a push at 60 frames a second and swung on in the next.
func (t *SimObjectTug) steer(pose GroundPose, dt float64) {
	nose := NoseGear(pose.Position, pose.Heading, t.prof)
	if !t.haveNose {
		t.lastNose, t.haveNose = nose, true
		return
	}
	if step := localDist(t.lastNose, nose); step > 0 {
		b := localBearing(t.lastNose, nose) * math.Pi / 180
		w := math.Exp(-step / tugTravelMeters)
		t.travelE = t.travelE*w + math.Sin(b)*step
		t.travelN = t.travelN*w + math.Cos(b)*step
		t.lastNose = nose
	}
	if math.Hypot(t.travelE, t.travelN) < 0.05 {
		return // too little movement for a direction
	}
	want := math.Atan2(t.travelE, t.travelN)*180/math.Pi + 180
	limit := TugMaxBarDeg
	if t.barLimit > 0 {
		limit = t.barLimit // the type's towing steering limit (#102)
	}
	rel := math.Max(-limit, math.Min(limit, headingDiff(pose.Heading, want)))
	want = pose.Heading + rel
	k := 1 - math.Exp(-dt/TugBarSeconds)
	t.bar = normDeg(t.bar + headingDiff(t.bar, want)*k)
}

// tugTravelMeters is how far back the nose wheel's way counts for the
// direction it travels: its own small kinks smoothed, and still the way it
// goes in an arc (about 1° behind on a 25 m one).
const tugTravelMeters = 0.5

func normDeg(d float64) float64 {
	for d < 0 {
		d += 360
	}
	for d >= 360 {
		d -= 360
	}
	return d
}

func (t *SimObjectTug) Attach(pose GroundPose) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.bar, t.haveBar = pose.Heading, true
	t.pose = t.at(pose)
	t.stand = NoseGear(pose.Position, pose.Heading, t.prof)
	// From its depot when it has one: it appears there and drives in.
	if path, depot, ok := t.inbound(pose); ok {
		t.arrive, t.depot, t.haveDepot, t.inPath = NewGroundMoverFrom(path, tugRoadProfile(), localBearing(path.PointAt(0), path.PointAt(math.Min(5, path.Length()))), 0), depot, true, path
		t.pose = t.arrive.Pose()
	}
	o := t.origin(t.pose)
	return t.client.AICreateSimulatedObject(t.title, types.SIMCONNECT_DATA_INITPOSITION{
		Latitude: o.Position.Lat, Longitude: o.Position.Lon, Heading: o.Heading, OnGround: 1,
	}, t.reqID)
}

// RetryCreate creates the tug again, TugRetryAheadMeters further along its
// way in (another tug, just created at the depot, may stand where it was
// to appear: the sim then creates nothing — live, LKPR: seven tugs of the
// day never came, each when another had just set off). False when it was
// retried already or has an object.
func (t *SimObjectTug) RetryCreate() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	g := t.inPath
	if t.retried || t.objectID != 0 || !t.haveDepot || g == nil || g.Length() < 2*TugRetryAheadMeters {
		return false
	}
	t.retried = true
	pts := []airport.LatLon{g.PointAt(TugRetryAheadMeters)}
	for i, p := range g.pts {
		if g.cum[i] > TugRetryAheadMeters {
			pts = append(pts, p)
		}
	}
	path, err := NewGroundPath(pts, tugRoadProfile())
	if err != nil {
		return false
	}
	t.arrive = NewGroundMoverFrom(path, tugRoadProfile(), localBearing(path.PointAt(0), path.PointAt(math.Min(5, path.Length()))), 0)
	t.pose = t.arrive.Pose()
	o := t.origin(t.pose)
	if err := t.client.AICreateSimulatedObject(t.title, types.SIMCONNECT_DATA_INITPOSITION{
		Latitude: o.Position.Lat, Longitude: o.Position.Lon, Heading: o.Heading, OnGround: 1,
	}, t.reqID); err != nil {
		return false
	}
	return true
}

// roadBeyond reports whether join (where a way from stand meets the
// roads) lies beyond stand seen from p: through the stand is on the way.
func roadBeyond(p, stand, join airport.LatLon) bool {
	if localDist(stand, join) < 1 {
		return false
	}
	return math.Abs(headingDiff(localBearing(p, stand), localBearing(stand, join))) < 90
}

// TugWayInMaxMeters: a tug's way in from its depot is at most this long;
// from a depot further along the roads it appears on its way in, this far
// out (WayInBounded).
const TugWayInMaxMeters = 1000.0

// SetWayInMax bounds the tug's next way in (Attach) to meters of road, no
// more than TugWayInMaxMeters: a way in it can drive before the crew is
// ready for its push (TaxiController, VECTOR.PRO #99). 0: TugWayInMaxMeters.
func (t *SimObjectTug) SetWayInMax(meters float64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.wayInMax = meters
}

// WayInBounded reports that the tug's depot was more than
// TugWayInMaxMeters of road away: it appeared on its way in.
func (t *SimObjectTug) WayInBounded() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.wayInBounded
}

// lastOf is the last meters of route, from a point on it; ok false when
// the route is no longer than that.
func lastOf(route []airport.LatLon, meters float64) ([]airport.LatLon, bool) {
	if len(route) < 2 {
		return route, false
	}
	cum := make([]float64, len(route))
	for i := 1; i < len(route); i++ {
		cum[i] = cum[i-1] + localDist(route[i-1], route[i])
	}
	total := cum[len(cum)-1]
	if total <= meters {
		return route, false
	}
	from := total - meters
	start := pointAlong(route, cum, from)
	out := []airport.LatLon{start}
	for i := range route {
		if cum[i] > from+0.5 {
			out = append(out, route[i])
		}
	}
	return out, len(out) >= 2
}

// TugRetryAheadMeters: a tug created again appears this far along its way
// in (RetryCreate).
const TugRetryAheadMeters = 40.0

// inbound is the tug's way in for an aircraft at pose: from the nearest
// depot along the vehicle roads to a point TugApproachMeters in front of
// the nose, then straight on to the nose gear, facing the aircraft.
func (t *SimObjectTug) inbound(pose GroundPose) (*GroundPath, airport.LatLon, bool) {
	if t.Layout == nil {
		return nil, airport.LatLon{}, false
	}
	nose := NoseGear(pose.Position, pose.Heading, t.prof)
	// Straight on for the last TugApproachMeters to its rear axle's spot.
	front := offsetHeading(nose, pose.Heading, TugApproachMeters+t.rearAxle)
	depot, ok := nearestDepot(t.Layout, front)
	if !ok {
		return nil, airport.LatLon{}, false
	}
	route, err := arriveWay(t.Layout, depot, front, pose.Heading+180, pose, t.prof)
	if err != nil {
		return nil, airport.LatLon{}, false
	}
	// A depot far off along the roads (KLAX: every depot 1.3 km west of
	// the field, up to 4 km of road to a stand): the tug appears on its way
	// in TugWayInMaxMeters out, as one based on the apron would come, not
	// minutes of driving after the push is approved (#99, #105 VECTOR.PRO).
	t.wayInBounded = false
	limit := TugWayInMaxMeters
	if t.wayInMax > 0 && t.wayInMax < limit {
		limit = t.wayInMax // timed to the crew's readiness (#99)
	}
	if trimmed, ok := lastOf(route, limit); ok {
		route, t.wayInBounded = trimmed, true
	}
	// Round the aircraft, not through it: off the road to the nose, and where
	// the road itself passes under it.
	route = serviceWay(t.Layout, route, pose, t.prof)
	// The path is followed by the tug's front axle, its reference point a
	// wheelbase behind: the path ends that far past the attach point, so the
	// tug stops on it and is not snapped forward as it connects (live, a
	// 3 m hop at the nose).
	p := tugRoadProfile()
	end := offsetHeading(t.pose.Position, localBearing(front, t.pose.Position), p.WheelbaseMeters-p.RefAheadMeters)
	road := append(append([]airport.LatLon{}, route...), end)
	route = endFacing(route, localBearing(front, t.pose.Position), tugTurnMeters)
	route = append(route, end)
	arc, err := NewArcPath(route, p, tugTurnMeters)
	if err != nil {
		return nil, airport.LatLon{}, false
	}
	// Set off along its first 5 m, as Attach places it, turning on no less
	// than tugWayMeters from there (#1693), along the road, not endFacing's
	// turn of tugTurnMeters onto the nose: it lines up on its own, round
	// once where it must, off the aircraft.
	f := aircraftFrame{nose: NoseGear(pose.Position, pose.Heading, t.prof), hdg: pose.Heading, prof: t.prof}
	if way, ok := steerWay(route[0], localBearing(arc.PointAt(0), arc.PointAt(math.Min(5, arc.Length()))), road, tugWayMeters, true, f.clear); ok {
		if path, err := NewSmoothPath(way, p); err == nil {
			return path, depot, true
		}
	}
	return arc, depot, true
}

// throughStand is the tug's way home from p through the stand the
// aircraft now at pose has left, round that aircraft; false where the stand
// is no short cut (#1630): no road near it; none beyond it (with the road
// behind the tails, between the stand and the taxilane, it drove down to
// the stand and back up to the same road); the way on from it coming back
// past the aircraft pushed (LKPR C24); or the way over another stand (LROP
// 119B: the one facing it; LKPR C26: C27, on the way round the nose).
func (t *SimObjectTug) throughStand(p airport.LatLon, pose GroundPose) ([]airport.LatLon, bool) {
	if !t.Layout.NearVehicleRoad(t.stand) {
		return nil, false
	}
	via, err := t.Layout.VehicleRoute(t.stand, t.depot)
	if err != nil || len(via) < 2 || !roadBeyond(p, t.stand, via[1]) {
		return nil, false
	}
	f := aircraftFrame{nose: NoseGear(pose.Position, pose.Heading, t.prof), hdg: pose.Heading, prof: t.prof}
	for i := 1; i < len(via); i++ {
		if !f.clear(via[i-1], via[i]) {
			return nil, false
		}
	}
	way := serviceWay(t.Layout, append([]airport.LatLon{p}, via...), pose, t.prof)
	if wayAcrossStand(t.Layout, t.stand, way) {
		return nil, false
	}
	return way, true
}

// tugTurnMeters is the radius a tug turns on (its own way: tugWayMeters).
const tugTurnMeters = 6.0

// endFacing has route reach its last point travelling along to: the turn made
// on the way, not left for the few meters after it (a tug coming from the
// aircraft's side was still facing away at the nose, and turned 180° and hopped
// 6 m in one frame as it connected, live LKMT stands 4 and 5, offline a third of
// LOWW's). The route as it is when it already comes that way, or no such turn.
func endFacing(route []airport.LatLon, to, radius float64) []airport.LatLon {
	n := len(route)
	if n < 2 {
		return route
	}
	a, b := route[n-2], route[n-1]
	in := localBearing(a, b)
	if math.Abs(headingDiff(in, to)) <= 5 {
		return route
	}
	turn := calc.Dubins(a.Lat, a.Lon, in, b.Lat, b.Lon, to, radius, 1, 0)
	if len(turn) < 2 {
		return route
	}
	out := append([]airport.LatLon(nil), route[:n-1]...)
	for _, q := range turn {
		out = append(out, airport.LatLon{Lat: q[0], Lon: q[1]})
	}
	return out
}

// nearestDepot is the vehicle parking spot of l nearest p.
func nearestDepot(l *airport.Layout, p airport.LatLon) (airport.LatLon, bool) {
	best, bestD := airport.LatLon{}, math.Inf(1)
	for _, i := range l.VehicleDepots() {
		if d := localDist(l.Parking[i].Position, p); d < bestD {
			best, bestD = l.Parking[i].Position, d
		}
	}
	return best, !math.IsInf(bestD, 1)
}

// ArriveWithin is how long the tug may take to reach the nose: its way in
// (and VehicleGateAllowance for each gate on it, its calls to ground)
// at its planned speeds, slower in the turns (#1651), and half as long
// again, and at least TugArriveTimeout
// (#736: from the depot far off the LKPR S apron, 2.6–2.9 km, it takes six
// minutes).
func (t *SimObjectTug) ArriveWithin() time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.inPath == nil {
		return TugArriveTimeout
	}
	drive := time.Duration(t.inPath.planSeconds() * 1.5 * float64(time.Second))
	if t.layout != nil && t.atc != nil {
		// Each gate on its way: its call to ground and the answer.
		drive += time.Duration(len(vehicleGates(t.layout, t.inPath))) * VehicleGateAllowance
	}
	// Not counting the time it has been held on its way: a tug waiting for
	// departures queuing behind the stand is late, not lost (live, KLM999
	// at C18 waited 20 minutes for them and then pushed without its tug).
	return max(TugArriveTimeout, drive) + time.Duration(t.heldIn*float64(time.Second))
}

// Connected reports that the tug is at the nose: the push may start. A
// tug without a depot is there as soon as it appears.
func (t *SimObjectTug) Connected() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.objectID != 0 && t.arrive == nil
}

func (t *SimObjectTug) Handle(msg engine.Message) bool {
	if msg.SIMCONNECT_RECV == nil || types.SIMCONNECT_RECV_ID(msg.DwID) != types.SIMCONNECT_RECV_ID_ASSIGNED_OBJECT_ID {
		return false
	}
	m := msg.AsAssignedObjectID()
	if uint32(m.DwRequestID) != t.reqID {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	// Removed before it existed, or a second one from a retry: away at once
	// (#90: adopted and frozen for good, the first of a retry left behind).
	if id := uint32(m.DwObjectID); t.done || t.objectID != 0 && t.objectID != id {
		if t.objectID == 0 {
			t.objectID = id
		}
		t.err = t.client.AIRemoveObject(id, t.reqID)
		return true
	}
	t.objectID = uint32(m.DwObjectID)
	// Frozen and placed by the injector, like the aircraft; an error comes
	// back from the next Update.
	t.err = t.inj.Takeover(t.objectID)
	if t.err == nil {
		// Engine on at once, so its lights burn (tug_engine.go).
		t.engine.keep(t.inj, t.objectID, 0)
		t.writeBar()
	}
	return true
}

func (t *SimObjectTug) Update(pose GroundPose, pushing bool, dt float64) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done || t.objectID == 0 {
		return nil
	}
	if err := t.err; err != nil {
		t.err = nil
		return err
	}
	// Engine on, so its lights burn (tug_engine.go).
	t.engine.keep(t.inj, t.objectID, dt)
	defer t.writeBar()
	// Driving in from the depot; once there, on the nose.
	if t.arrive != nil {
		if t.check(t.arrive) {
			t.heldIn += dt
		}
		t.pose = t.arrive.Step(dt)
		if t.pose.Arrived {
			t.arrive, t.pose = nil, t.at(pose)
		}
		return t.place()
	}
	if pushing {
		t.steer(pose, dt)
		if t.stick {
			t.follow(t.onNose(pose))
		}
		t.pose = t.at(pose)
		return t.place()
	}
	t.easeBar(dt)
	// Disconnected: stand a moment, back away from the nose (the tug faces
	// the aircraft), then turn off to the side and leave.
	if t.away == nil {
		if t.waitLeft -= dt; t.waitLeft > 0 {
			return t.place()
		}
		p := t.pose.Position
		back := offsetHeading(p, t.pose.Heading+180, TugBackOffMeters)
		path, err := NewArcPath([]airport.LatLon{p, back}, tugProfile(), 6)
		if err != nil {
			return t.finish()
		}
		t.away, t.reversing = NewPushbackMover(path, tugProfile(), t.pose.Heading), true
	}
	// Backing off too: it backs into the space in front of the nose, where
	// taxiing traffic passes (offline LKPR: the tug of CSA311 backed off
	// 5 m from TVS698 taxiing past).
	t.check(t.away)
	t.pose = t.away.Step(dt)
	if !t.pose.Arrived {
		return t.place()
	}
	if !t.reversing {
		return t.finish() // driven off, or home at the depot
	}
	// Backed off: home to the depot along the vehicle roads, where it has
	// one (it disappears there). With a road near the stand, back through
	// the stand the aircraft has left and onto the road: not along the
	// taxiway among the aircraft.
	if t.haveDepot && !t.homing {
		p, h := offsetHeading(t.pose.Position, t.pose.Heading, tugProfile().WheelbaseMeters), t.pose.Heading
		route, err := homeWay(t.Layout, p, h, t.depot, pose, t.prof)
		if err == nil && len(route) >= 2 {
			// From the nose to the road: round the aircraft just pushed.
			route = serviceWay(t.Layout, route, pose, t.prof)
		}
		if via, ok := t.throughStand(p, pose); ok {
			route, err = via, nil
		}
		if err == nil {
			// Its turns onto the way home on no less than tugWayMeters:
			// where they take it under the aircraft, it backs off further
			// first, as a driver backs and fills (LKPR N54: through the
			// stand, under the wing).
			f := aircraftFrame{nose: NoseGear(pose.Position, pose.Heading, t.prof), hdg: pose.Heading, prof: t.prof}
			if way, ok := steerWay(p, h, route, tugWayMeters, false, nil); ok && !clearWay(way, f.clear) && t.backMore < tugBackMoreTimes {
				q := t.pose.Position
				if path, err := NewArcPath([]airport.LatLon{q, offsetHeading(q, t.pose.Heading+180, tugBackMoreMeters)}, tugProfile(), 6); err == nil {
					t.backMore++
					t.away = NewPushbackMover(path, tugProfile(), t.pose.Heading)
					return t.place()
				}
			}
			path, err := steerPath(p, h, route, tugRoadProfile(), tugWayMeters, false, nil)
			if err == nil {
				t.away, t.reversing, t.homing = NewGroundMoverFrom(path, tugRoadProfile(), h, 0), false, true
				return t.place()
			}
		}
	}
	// Backed off: drive forward, turning TugDriveOffTurnDeg away.
	// Forward, the mover places it a wheelbase behind the path's start:
	// the path starts that far ahead, so it drives off from where it
	// stands (it jumped a wheelbase back as it turned away).
	p, h := offsetHeading(t.pose.Position, t.pose.Heading, tugProfile().WheelbaseMeters), t.pose.Heading
	ahead := offsetHeading(p, h, 5)
	off := offsetHeading(ahead, h+TugDriveOffTurnDeg, TugDriveOffMeters)
	path, err := steerPath(p, h, []airport.LatLon{p, ahead, off}, tugProfile(), tugWayMeters, false, nil)
	if err != nil {
		return t.finish()
	}
	t.away, t.reversing = NewGroundMoverFrom(path, tugProfile(), h, 0), false
	return t.place()
}

func (t *SimObjectTug) place() error {
	// On the roads in its lane; reported to the other vehicles.
	var road *GroundMover
	if t.arrive != nil {
		road = t.arrive
	} else if t.away != nil && !t.reversing {
		road = t.away
	}
	shown := lane(t.pose, road)
	t.report(t.objectID, shown, tugProfile().WheelbaseMeters+1)
	err := t.inj.PlaceMoving(t.objectID, t.origin(shown))
	if errors.Is(err, ErrGroundUnknown) {
		return nil
	}
	return err
}

// finish removes the tug once it has driven off.
func (t *SimObjectTug) finish() error {
	t.done = true
	obj := t.objectID
	t.forget(obj)
	t.inj.Forget(obj)
	return t.client.AIRemoveObject(obj, t.reqID)
}

// Track is where the tug is and the way it still drives (to the nose from
// its depot, or off and home after the push): none while on the nose or
// gone. ok is false before it is created or once removed.
func (t *SimObjectTug) Track() (pose GroundPose, route []airport.LatLon, ok bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.objectID == 0 || t.done {
		return GroundPose{}, nil, false
	}
	m := t.arrive
	if m == nil {
		m = t.away
	}
	if m != nil {
		pts := m.Path().Points()
		// From the point it is nearest on: the way still ahead.
		near, best := 0, math.Inf(1)
		for i, p := range pts {
			if d := localDist(p, t.pose.Position); d < best {
				near, best = i, d
			}
		}
		route = append([]airport.LatLon{t.pose.Position}, pts[min(near+1, len(pts)):]...)
	}
	return t.pose, route, true
}

// Clear reports that the tug is off the aircraft: backed away and driving
// off or home. The aircraft may start and taxi; the tug may still be on
// its way to the depot.
func (t *SimObjectTug) Clear() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.done || t.homing || t.away != nil && !t.reversing
}

func (t *SimObjectTug) Done() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.done
}

func (t *SimObjectTug) Remove() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done || t.objectID == 0 {
		t.done = true
		return nil
	}
	return t.finish()
}

// tugRoadProfile drives a tug on the vehicle roads, to and from its depot.
func tugRoadProfile() MotionProfile {
	p := tugProfile()
	p.CruiseKts = TugRoadKts
	return p
}

// tugProfile moves a tug: short wheelbase, brisk but not fast.
func tugProfile() MotionProfile {
	p := DefaultMotionProfile()
	p.WheelbaseMeters, p.RefAheadMeters = 3, 0
	p.CruiseKts, p.MinTurnKts, p.Accel, p.Decel = TugDriveOffKts, 3, 0.6, 0.8
	p.SpanMeters, p.TailMeters = 3, 3
	return p
}
