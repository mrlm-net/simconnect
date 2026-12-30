package traffic

import (
	"errors"
	"fmt"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/convert"
	"github.com/mrlm-net/simconnect/pkg/types"
)

// A departure of ours back to a stand from its taxi (the ground
// disruptions' return to stand, world/groundops.go): its TaxiController
// lets it go where it stands (Release) and an ArrivalController takes it
// on from there (ArrivalRequest.Ground, PlanReturn), a taxi-in from where
// it is with no landing. The aircraft stays under the injector the whole
// time, frozen where it stands: nothing moves at the switch.

// GroundHandover is an aircraft of ours handed on standing on the ground:
// its object, where it stands (its mover's pose) and its lights.
type GroundHandover struct {
	ObjectID uint32     `json:"objectId"`
	Pose     GroundPose `json:"pose"`
	Lights   Lights     `json:"lights"`
}

// ErrNotReleasable: the departure cannot be handed on now (Release): not
// taxiing or waiting to, still moving, or its tug or a service vehicle
// still driven with it.
var ErrNotReleasable = errors.New("traffic: departure not to be handed on now")

// groundReturnSkipM: the first route node ahead of the nose this close is
// passed over (PlanReturn's path starts at the nose).
const groundReturnSkipM = 3.0

// Release hands the aircraft on where it stands: a departure of ours
// standing still on a taxiway, pushed back and waiting to taxi or taxiing
// (stopped by a hold position), with no vehicle of its own still driven.
// It stays under the injector, frozen; the controller stops reading and
// moving it and ends (TaxiReleased), its vehicles given back. Cancel after
// it no longer removes the aircraft: the next controller's
// (ArrivalRequest.Ground). ErrNotReleasable when not now.
func (c *TaxiController) Release() (GroundHandover, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch c.state {
	case TaxiAwaitingTaxi, TaxiTaxiing:
	default:
		return GroundHandover{}, fmt.Errorf("%w: %s", ErrNotReleasable, c.state)
	}
	if c.inj == nil || c.mover == nil || c.objectID == 0 {
		return GroundHandover{}, ErrNotInjected
	}
	pose := c.mover.Pose()
	if !pose.Stopped || pose.GroundSpeedKts > 0.1 {
		return GroundHandover{}, fmt.Errorf("%w: moving at %.1f kt", ErrNotReleasable, pose.GroundSpeedKts)
	}
	if c.req.Tug != nil && c.tugAttached && !c.req.Tug.Done() || c.fuelDriving() || c.stairsDriving() {
		return GroundHandover{}, fmt.Errorf("%w: a vehicle of its own still with it", ErrNotReleasable)
	}
	h := GroundHandover{ObjectID: c.objectID, Pose: pose, Lights: c.lights}
	c.stopMonitor()
	c.note("released where it stands", nil)
	c.setState(TaxiReleased, nil)
	c.objectID = 0 // the next controller's now
	return h, nil
}

// PlanReturn plans an aircraft of ours standing on the ground at pose
// back to stand parking (the ground disruptions' return to stand): from
// the taxiway edge it stands on (as a route re-planned from where it is),
// onward, to the stand. A way that turns back on itself (a turn on the
// spot) is refused: airport.ErrNoRoute. runwayEnd is only named (its
// plan's Runway and End; nothing of it flown). The plan is Ground: Exit
// is the route's first node, no landing waypoints.
func PlanReturn(g *airport.Graph, runwayEnd string, parking int, pose GroundPose, prof MotionProfile, o ArrivalOptions) (*ArrivalPlan, error) {
	if g == nil {
		return nil, fmt.Errorf("%w: a graph", ErrBadTaxiRequest)
	}
	if o.NoseOffset <= 0 {
		o.NoseOffset = DefaultNoseOffsetMeters
	}
	rwy, end, ok := g.Layout.RunwayEnd(runwayEnd)
	if !ok {
		return nil, airport.ErrUnknownRunway
	}
	if parking < 0 || parking >= len(g.Layout.Parking) {
		return nil, airport.ErrUnknownParking
	}
	from, to, err := edgeHere(g, withDefaults(prof, DefaultMotionProfile()), pose)
	if err != nil {
		return nil, err
	}
	r, err := g.RouteToParkingFrom(to, from, parking, o.Route)
	if err != nil {
		return nil, err
	}
	full, err := g.RouteFromNodes(append([]airport.NodeID{from}, r.Nodes...))
	if err != nil {
		return nil, err
	}
	full.Tight, full.Occupied = r.Tight, r.Occupied
	if g.TurnsBack(full) {
		return nil, fmt.Errorf("%w: the way back to stand %s turns back on itself", airport.ErrNoRoute, g.Layout.Parking[parking].Label())
	}
	first := full.Nodes[0]
	p := &ArrivalPlan{Runway: rwy, End: end, Route: full, Ground: true,
		Exit: airport.RunwayExit{RunwayNode: first, Node: first, Path: []airport.NodeID{first}, HoldShort: -1, ILSHoldShort: -1}}
	elev := convert.MetersToFeet(g.Layout.Altitude)
	p.Spawn = types.SIMCONNECT_DATA_INITPOSITION{Latitude: pose.Position.Lat, Longitude: pose.Position.Lon, Altitude: elev, Heading: pose.Heading, OnGround: 1}
	in, err := taxiIn(g, full, groundAlt{feet: elev, agl: o.GroundAGL}, o.NoseOffset, o.StandSide, 0)
	if err != nil {
		return nil, err
	}
	p.TaxiWaypoints = in
	if p.Stop, err = standStop(g, full, o.NoseOffset, o.StandSide); err != nil {
		return nil, err
	}
	return p, nil
}

// startGround is Start for req.Ground (c.mu held): planned from where it
// stands, it is ours at once, waiting to taxi.
func (c *ArrivalController) startGround(req ArrivalRequest) error {
	if c.inj == nil {
		return fmt.Errorf("%w: Ground needs ArrivalWithInjector", ErrBadTaxiRequest)
	}
	h := *req.Ground
	if h.ObjectID == 0 || req.ObjectID != 0 && req.ObjectID != h.ObjectID {
		return fmt.Errorf("%w: Ground needs its object (ObjectID unset or the same)", ErrBadTaxiRequest)
	}
	req.ObjectID = h.ObjectID
	plan, err := PlanReturn(req.Graph, req.Runway, req.Parking, h.Pose, req.Profile, ArrivalOptions{Route: req.Options, GroundAGL: req.GroundAGL, NoseOffset: req.NoseOffset, StandSide: req.StandSide})
	if err != nil {
		return err
	}
	client := c.fleet.clientOrNil()
	if client == nil {
		return ErrNotConnected
	}
	if err := c.defineData(client); err != nil {
		return err
	}
	c.sent = map[uint32]string{}
	c.standHeading = req.Graph.Layout.Parking[req.Parking].Heading
	c.tngLeft = 0
	c.req, c.plan = req, plan
	c.track = newRouteTracker(plan.Route)
	c.setState(ArrivalSpawning, nil)
	c.onGround(h)
	return nil
}

// onGround takes the aircraft on where it stands: watched every frame,
// its path from its nose to the stand, held where it is until cleared to
// taxi (or its dwell).
func (c *ArrivalController) onGround(h GroundHandover) {
	c.objectID = h.ObjectID
	c.fleet.Acknowledge(c.reqBase+arrReqSpawn, h.ObjectID)
	pos := h.Pose.Position
	c.last.Position, c.last.Heading, c.last.OnGround = pos, h.Pose.Heading, true
	c.watchGround()
	m := arrivalMonitor{Latitude: pos.Lat, Longitude: pos.Lon, Heading: h.Pose.Heading, OnGround: 1}
	if err := c.takeover(m, pos, false); err != nil {
		c.fail(err)
		return
	}
	c.clearAt = c.now().Add(c.dwell())
	c.setState(ArrivalAwaitingTaxi, nil)
}
