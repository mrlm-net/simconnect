package traffic

import (
	"math"
	"strings"

	"github.com/mrlm-net/simconnect/pkg/airport"
)

// Bus trips (#1767, #1768, #1769, #1772). A bus is in trip mode once its
// host gives it a stop (SetStop: the bus gate), more than one load
// (SetLoads) or asks it to wait for its passengers (SetLoads signals); else
// it drives depot → aircraft → depot as before. In trip mode it carries
// its loads between its base and the aircraft:
//
//   - boarding: base (passengers on) → aircraft (off) → base → … → home;
//   - deboarding: aircraft (passengers on) → base (off) → aircraft → … → home.
//
// Its base is its stop, else the nearest bus staging area of the layout
// (airport.Parking.BusStaging), else its depot: between trips it waits
// there, not at the depot (#1772). At each end it opens its doors once
// stopped and closes them before it moves (#1770); it goes on once its host
// says the load is on or off (Signal, #1769), or, not told, after
// BusDeboardTime (BusBoardingTime when it waits for its host). Told to
// leave (its aircraft's push is due), it goes home from wherever it is.

// BusKerbMeters: a bus at its stop stands this far out from the bus gate's
// door, its left side (its doors) to it. An estimate, by eye.
const BusKerbMeters = 2.5

// VehicleAtGate: a bus at its stop or staging area between trips (#1768).
const VehicleAtGate VehicleState = "at-gate"

// SetStop gives the bus its stop (#1768): door, the bus gate door's apron
// side, and heading, the way out of the building onto the apron. The bus
// parks BusKerbMeters out, parallel to the building, its doors to it.
func (b *SimObjectBus) SetStop(door airport.LatLon, heading float64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.stop = &GroundPose{Position: offsetHeading(door, heading, BusKerbMeters), Heading: normDeg(heading - 90)}
}

// SetLoads tells the bus its flight's loads (#1767): loads in all, by
// buses buses; this bus carries load n, n+buses, … (its N). signals: it
// waits for its host's Signal at each end (#1769).
func (b *SimObjectBus) SetLoads(loads, buses int, signals bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.loads, b.buses, b.signals = loads, max(1, buses), signals
}

// SetDeboarding makes the bus take passengers off its aircraft rather than
// bring them (a turnaround's or an arrival's deboarding bus).
func (b *SimObjectBus) SetDeboarding(on bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.deboarding = on
}

// Signal tells the bus that load trip (1: the flight's first) is "loaded"
// (all aboard the bus) or "empty" (all off it) (#1769). For another bus's
// trip, or said again, it changes nothing.
func (b *SimObjectBus) Signal(trip int, what string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.signalled == nil {
		b.signalled = map[int]string{}
	}
	b.signalled[trip] = strings.ToLower(what)
}

// Trip is the flight's load the bus carries now (1: the first) and how many
// loads the flight has; 0, 0 outside trip mode.
func (b *SimObjectBus) Trip() (trip, trips int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.tripModeLocked() {
		return 0, 0
	}
	return b.tripNo(), b.loads
}

// ManagesStay reports that the bus decides itself when it leaves its
// aircraft (trip mode): its controller's stay is not applied, only a
// deadline.
func (b *SimObjectBus) ManagesStay() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.tripModeLocked()
}

// Loads is how many of its flight's loads the bus carries (1 outside trip
// mode).
func (b *SimObjectBus) Loads() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.myTrips()
}

func (b *SimObjectBus) tripModeLocked() bool {
	if b.stop == nil && b.loads <= 1 && !b.signals {
		return false
	}
	_, ok := b.base()
	return ok
}

// myTrips is how many loads this bus carries: n, n+buses, … below loads.
func (b *SimObjectBus) myTrips() int {
	if b.loads <= 1 || b.buses < 1 || b.n >= b.loads {
		return 1
	}
	return (b.loads-b.n-1)/b.buses + 1
}

// tripNo is the flight's load this bus carries now, 1 the first.
func (b *SimObjectBus) tripNo() int { return b.n + b.k*max(1, b.buses) + 1 }

// base is where the bus loads and waits between trips: its stop, else the
// nearest bus staging area, else its depot (#1772).
func (b *SimObjectBus) base() (GroundPose, bool) {
	if b.stop != nil {
		return *b.stop, true
	}
	if b.Layout == nil {
		return GroundPose{}, false
	}
	near := b.aircraft.Position
	best, bestD := GroundPose{}, math.Inf(1)
	for _, i := range b.Layout.BusStagings() {
		p := b.Layout.Parking[i]
		if d := localDist(p.Position, near); d < bestD {
			best, bestD = GroundPose{Position: p.Position, Heading: p.Heading}, d
		}
	}
	if !math.IsInf(bestD, 1) {
		return best, true
	}
	if b.hasDepot {
		return GroundPose{Position: b.depot, Heading: localBearing(b.depot, near)}, true
	}
	if d, ok := nearestDepot(b.Layout, near); ok {
		return GroundPose{Position: d, Heading: localBearing(d, near)}, true
	}
	return GroundPose{}, false
}

// wantHere is the signal that ends the bus's wait where it stands: at its
// base passengers on boarding ("loaded"), off deboarding ("empty"); at the
// aircraft the other way round.
func (b *SimObjectBus) wantHere() string {
	if b.atBase != b.deboarding {
		return "loaded"
	}
	return "empty"
}

// updateTrips is Update in trip mode. b.mu held.
func (b *SimObjectBus) updateTrips(pose GroundPose, leave bool, dt float64) error {
	if b.arrive != nil {
		if leave && !b.toBase {
			return b.turnBack(pose) // due away before it got to the aircraft
		}
		b.check(b.arrive)
		b.pose = squaredIn(b.arrive.Step(dt), b.arrive, b.legHeading)
		if b.pose.Arrived {
			b.arrive, b.atBase, b.waitT = nil, b.toBase, 0
		}
		return b.place()
	}
	if b.away != nil {
		b.check(b.away)
		b.pose = b.away.Step(dt)
		if b.pose.Arrived {
			return b.finish()
		}
		return b.place()
	}
	// Standing at its base or at the aircraft.
	// Decided before the doors move: opened first each frame, they never
	// finished closing once told to go.
	done := leave
	if !done {
		b.waitT += dt
		timeout := BusDeboardTime
		if b.signals {
			timeout = BusBoardingTime
		}
		done = b.signalled[b.tripNo()] == b.wantHere() || b.waitT >= timeout.Seconds()
	}
	if !done {
		b.openDoors(dt)
		return b.place()
	}
	if !b.closeDoors(dt) {
		return b.place() // its doors closed before it moves (#1770)
	}
	last := b.k+1 >= b.myTrips()
	switch {
	case leave:
		return b.goHome()
	case b.atBase && !b.deboarding, !b.atBase && b.deboarding:
		// Loaded: to the other end.
		if b.atBase {
			return b.leg(BusSpotOn(b.Layout, b.n, b.aircraft, b.prof), false)
		}
		if base, ok := b.base(); ok {
			return b.leg(base, true)
		}
		return b.goHome()
	case last:
		return b.goHome()
	}
	// Emptied with loads to go: the next one.
	b.k++
	if b.atBase {
		return b.leg(BusSpotOn(b.Layout, b.n, b.aircraft, b.prof), false)
	}
	base, _ := b.base()
	return b.leg(base, true)
}

// startLeg puts the bus on its way from where it stands to spot (its base:
// toBase), along the vehicle roads and round the aircraft; false with no
// way there. b.mu held.
func (b *SimObjectBus) startLeg(spot GroundPose, toBase bool) bool {
	pts := b.leadOut()
	from := pts[len(pts)-1]
	before := offsetHeading(spot.Position, spot.Heading+180, BusApproachMeters)
	var mid []airport.LatLon
	if b.Layout != nil {
		if r, err := arriveWay(b.Layout, from, before, spot.Heading, b.aircraft, b.prof); err == nil {
			mid = r
		}
	}
	if len(mid) == 0 {
		mid = []airport.LatLon{from, before}
	}
	half := offsetHeading(spot.Position, spot.Heading+180, BusApproachMeters/2)
	front := offsetHeading(spot.Position, spot.Heading, busProfile().WheelbaseMeters)
	way := append(pts[:len(pts)-1:len(pts)-1], serviceWay(b.Layout, append(mid, half), b.aircraft, b.prof)...)
	path, err := NewArcPath(append(way, front), busProfile(), BusTurnMeters/2)
	if err != nil {
		return false
	}
	b.arrive = NewGroundMoverFrom(path, busProfile(), b.pose.Heading, 0)
	b.toBase, b.atBase, b.legHeading, b.waitT = toBase, false, spot.Heading, 0
	b.pose = b.arrive.Step(0)
	return true
}

// leg starts the bus from where it stands to spot (its base: toBase) and
// shows it; with no way there, home. b.mu held.
func (b *SimObjectBus) leg(spot GroundPose, toBase bool) error {
	if !b.startLeg(spot, toBase) {
		return b.goHome()
	}
	return b.place()
}

// startTrips puts a boarding bus in trip mode, just attached, at its depot
// on its way to its base first; a base that is its depot (or no depot
// known), there at once. b.mu held.
func (b *SimObjectBus) startTrips() {
	base, _ := b.base()
	b.arrive, b.atBase = nil, true
	if !b.hasDepot || localDist(b.depot, base.Position) < BusApproachMeters {
		b.pose = base
		return
	}
	b.pose = GroundPose{Position: b.depot, Heading: localBearing(b.depot, base.Position)}
	if !b.startLeg(base, true) {
		b.pose, b.arrive = base, nil
	}
}

// leadOut is how the bus pulls out of where it stands: at the aircraft,
// round to its right away from it (outbound's turn); elsewhere straight
// ahead. From its front axle.
func (b *SimObjectBus) leadOut() []airport.LatLon {
	p, h := b.pose.Position, b.pose.Heading
	nose := offsetHeading(p, h, busProfile().WheelbaseMeters)
	if b.atBase {
		return []airport.LatLon{nose, offsetHeading(nose, h, BusApproachMeters/2)}
	}
	out := h + 90
	p1 := offsetHeading(nose, out, BusTurnMeters/2)
	p2 := offsetHeading(p, out, BusTurnMeters)
	return []airport.LatLon{nose, p1, p2, offsetHeading(p2, h+180, BusApproachMeters)}
}

// goHome sends the bus to its depot from where it stands: from the
// aircraft as before (outbound); from its base along the roads, or, the
// base its depot or no depot known, it is put away there. b.mu held.
func (b *SimObjectBus) goHome() error {
	if !b.atBase {
		path, err := b.outbound()
		if err != nil {
			return b.finish()
		}
		b.away = NewGroundMoverFrom(path, busProfile(), b.pose.Heading, 0)
		b.pose = b.away.Step(0)
		return b.place()
	}
	if !b.hasDepot || b.Layout == nil || localDist(b.pose.Position, b.depot) < BusApproachMeters {
		return b.finish()
	}
	pts := b.leadOut()
	route, err := homeWay(b.Layout, pts[len(pts)-1], b.pose.Heading, b.depot, b.aircraft, b.prof)
	if err != nil {
		return b.finish()
	}
	path, err := NewArcPath(append(pts[:len(pts)-1:len(pts)-1], serviceWay(b.Layout, route, b.aircraft, b.prof)...), busProfile(), BusTurnMeters/2)
	if err != nil {
		return b.finish()
	}
	b.away, b.atBase = NewGroundMoverFrom(path, busProfile(), b.pose.Heading, 0), false
	b.pose = b.away.Step(0)
	return b.place()
}

// turnBack turns a bus still driving in round for home (#1761). b.mu held.
func (b *SimObjectBus) turnBack(pose GroundPose) error {
	shown := lane(b.pose, b.arrive)
	path, err := NewArcPath(turnBackWay(b.Layout, shown, busProfile().WheelbaseMeters, pose.Position, b.depot, b.hasDepot), busProfile(), 8)
	b.arrive = nil
	if err != nil {
		return b.finish()
	}
	b.away = NewGroundMoverFrom(path, busProfile(), shown.Heading, b.pose.GroundSpeedKts)
	b.check(b.away)
	b.pose = b.away.Step(0)
	return b.place()
}
