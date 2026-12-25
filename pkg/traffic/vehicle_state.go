package traffic

import (
	"math"

	"github.com/mrlm-net/simconnect/pkg/airport"
)

// VehicleState is where a ground vehicle is in its service to an aircraft
// (#710: a host draws it as stated, not inferred).
type VehicleState string

const (
	VehicleWaiting  VehicleState = "waiting"  // asked for, not in the simulator yet
	VehicleInbound  VehicleState = "inbound"  // driving to the aircraft
	VehicleAttached VehicleState = "attached" // a tug on the nose gear: pushing or about to
	VehicleFuelling VehicleState = "fuelling" // a fuel truck parked at the wing
	VehicleOutbound VehicleState = "outbound" // backing off or driving home
	VehicleRemoved  VehicleState = "removed"  // gone from the simulator
)

// State is where the tug is in its push.
func (t *SimObjectTug) State() VehicleState {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch {
	case t.done:
		return VehicleRemoved
	case t.objectID == 0:
		return VehicleWaiting
	case t.arrive != nil:
		return VehicleInbound
	case t.away != nil || t.homing:
		return VehicleOutbound
	}
	return VehicleAttached
}

// Title is the tug's model.
func (t *SimObjectTug) Title() string { return t.title }

// State is where the fuel truck is in its service.
func (f *SimObjectFuelTruck) State() VehicleState {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case f.done:
		return VehicleRemoved
	case f.objectID == 0:
		return VehicleWaiting
	case f.arrive != nil:
		return VehicleInbound
	case f.away != nil || f.homing:
		return VehicleOutbound
	}
	return VehicleFuelling
}

// Title is the fuel truck's model.
func (f *SimObjectFuelTruck) Title() string { return f.title }

// Title is the stairs' ground vehicle title.
func (s *SimObjectStairs) Title() string { return s.title }

// State is where the stairs are in their service: VehicleFuelling at the
// door (#1766).
func (s *SimObjectStairs) State() VehicleState {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.done:
		return VehicleRemoved
	case s.objectID == 0:
		return VehicleWaiting
	case s.arrive != nil:
		return VehicleInbound
	case s.back != nil || s.away != nil:
		return VehicleOutbound
	}
	return VehicleFuelling
}

// Track is where the stairs are and the way they still drive; ok is false
// before they are created or once removed.
func (s *SimObjectStairs) Track() (pose GroundPose, route []airport.LatLon, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.objectID == 0 || s.done {
		return GroundPose{}, nil, false
	}
	m := s.arrive
	if m == nil {
		m = s.back
	}
	if m == nil {
		m = s.away
	}
	return s.pose, routeAhead(s.pose, m), true
}

// State is where the bus is in its service: VehicleFuelling at the
// aircraft (#1766).
func (b *SimObjectBus) State() VehicleState {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case b.done:
		return VehicleRemoved
	case b.objectID == 0:
		return VehicleWaiting
	case b.atBase && b.arrive == nil && b.away == nil:
		return VehicleAtGate
	case b.arrive != nil && b.toBase:
		return VehicleOutbound // to its stop for the next load
	case b.arrive != nil:
		return VehicleInbound
	case b.away != nil:
		return VehicleOutbound
	}
	return VehicleFuelling
}

// N is which of its aircraft's buses this is (0: the first).
func (b *SimObjectBus) N() int { return b.n }

// routeAhead is the way m still drives from pose: pose's position, then
// m's path points past the nearest; nil without m.
func routeAhead(pose GroundPose, m *GroundMover) []airport.LatLon {
	if m == nil {
		return nil
	}
	pts := m.Path().Points()
	near, best := 0, math.Inf(1)
	for i, p := range pts {
		if d := localDist(p, pose.Position); d < best {
			near, best = i, d
		}
	}
	return append([]airport.LatLon{pose.Position}, pts[min(near+1, len(pts)):]...)
}

// ObjectID is the stairs' simulated object, 0 until created.
func (s *SimObjectStairs) ObjectID() uint32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.objectID
}
