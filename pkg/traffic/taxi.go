package traffic

import (
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/convert"
	"github.com/mrlm-net/simconnect/pkg/engine"
	"github.com/mrlm-net/simconnect/pkg/types"
)

// Taxi controller errors.
var (
	ErrAlreadyStarted  = errors.New("traffic: taxi controller already started")
	ErrNotHoldingShort = errors.New("traffic: aircraft is not holding short")
	ErrTaxiStuck       = errors.New("traffic: aircraft has not moved")
	ErrBadTaxiRequest  = errors.New("traffic: invalid taxi request")
)

// TaxiState is the phase of a departure taxi.
type TaxiState uint8

const (
	TaxiIdle             TaxiState = iota // not started
	TaxiSpawning                          // waiting for the simulator to create the aircraft
	TaxiAwaitingPushback                  // injected: on the stand, waiting for ClearPushback
	TaxiPushback                          // being pushed back from the stand
	TaxiAwaitingTaxi                      // injected: pushed back, waiting for ClearToTaxi
	TaxiTaxiing                           // taxiing to the hold-short point
	TaxiHoldingShort                      // stopped at a hold-short point: of the departure runway (ClearToLineUp, ClearForTakeoff) or of a crossing (ClearToCross)
	TaxiLiningUp                          // entering the runway
	TaxiLinedUp                           // injected: lined up and waiting for ClearForTakeoff
	TaxiDeparting                         // take-off roll and initial climb
	TaxiComplete                          // airborne; the controller no longer tracks the aircraft
	TaxiCancelled                         // Cancel was called
	TaxiFailed                            // an error ended the taxi
	TaxiReleased                          // Release: handed on where it stands (back to a stand); the controller no longer moves it
)

var taxiStateNames = [...]string{"idle", "spawning", "awaiting pushback", "pushback", "awaiting taxi", "taxiing", "holding short", "lining up", "lined up", "departing", "complete", "cancelled", "failed", "released"}

func (s TaxiState) String() string {
	if int(s) < len(taxiStateNames) {
		return taxiStateNames[s]
	}
	return fmt.Sprintf("TaxiState(%d)", s)
}

// Terminal reports whether the state ends the controller.
func (s TaxiState) Terminal() bool { return s >= TaxiComplete }

// TaxiRequest describes a departure taxi.
type TaxiRequest struct {
	// Graph is the airport's taxi graph, e.g. from airport.Cache.Graph.
	Graph *airport.Graph `json:"-"`
	// Parking is the stand's parking index; see airport.Layout.ParkingIndex.
	Parking int
	// Runway is the runway end to depart from, e.g. "24".
	Runway string
	// Model is the aircraft container title, e.g. "FSLTL A320 Air France SL".
	Model string
	// Livery is the livery folder name; "" selects the default livery.
	Livery string
	// Tail is the tail number or call sign shown on the aircraft.
	Tail string
	// ObjectID adopts an aircraft already standing at Parking instead of
	// spawning one (#293), e.g. one an ArrivalController parked there for
	// a turnaround. The controller takes it over from where it stands;
	// Model is still needed for its profile.
	ObjectID uint32
	// Options control route selection.
	Options airport.RouteOptions
	// Entry is the runway entry taxiway assigned by ATC ("24 at B"); ""
	// departs from the full length (airport.Graph.RouteToRunwayEntry).
	Entry string
	// ISADeviationC is the temperature above ISA at the airport (from the
	// weather; 0 unknown): a warm day needs more runway (RequiredTakeoffRun).
	ISADeviationC float64

	// Injected departure (TaxiWithInjector): HoldForClearances stops at
	// every gate until its clearance — ClearPushback, ClearToTaxi,
	// ClearToCross, ClearToLineUp, ClearForTakeoff; without it each gate
	// clears itself after a short, varied wait. A clearance given before
	// its gate means no stop there.
	HoldForClearances bool
	// HoldForRunway (injected) stops at the gates onto a runway only —
	// line-up, take-off and runway crossings — until their clearance, for a
	// runway controller (#393); pushback and taxi go by themselves.
	HoldForRunway bool
	// Boarding (injected): held boarding on its stand from the start until
	// TaxiController.HoldBoarding(false), as HoldBoarding(true) would hold
	// it (VECTOR.PRO #117): the World's departures waiting for their IFR
	// clearance.
	Boarding bool
	// PushbackAt (injected, without HoldForClearances) keeps the aircraft
	// on its stand until then, e.g. its scheduled departure time; zero
	// pushes after the usual short wait.
	PushbackAt time.Time
	// Profile is the ground motion; zero means DefaultMotionProfile.
	Profile MotionProfile
	// RollingTakeoffChance is the chance, without HoldForClearances, that
	// line-up and take-off are cleared together and the aircraft rolls
	// straight into the take-off; 0 means DefaultRollingTakeoffChance,
	// negative never.
	RollingTakeoffChance float64
	// NoseOffset is the distance from the aircraft reference point to its nose,
	// placing it on the stand (StandPoint); 0 means DefaultNoseOffsetMeters.
	NoseOffset float64
	// StandSide moves the stand stop sideways, meters to the right of the
	// parking line (a gate whose simulator parking sits off it, so the
	// jetway meets the door); 0 on the line.
	StandSide float64
	// Takeoff is the take-off; zero means DefaultTakeoffProfile.
	Takeoff TakeoffProfile
	// Departure is flown by MSFS AI after the injected take-off hands over
	// at ClimbHandoverFt (or Airport.ClimbHandoverFt): the SID (e.g. airport.Procedures.ResolveSID) and
	// optionally the rest of the flight plan (#315). Empty climbs straight
	// ahead (TakeoffClimb).
	Departure []airport.NavPoint
	// VFR: Departure is a VFR departure (Circuit.Departure, #568): the
	// injected take-off hands over at VFRHandoverFt, and MSFS AI flies its
	// points at their altitude and speed (VFRDepartureWaypoints).
	VFR bool
	// Aircraft is the aircraft's profile (#324); nil resolves it from
	// Model (ProfileFor). It fills Profile, Takeoff and NoseOffset where
	// those are zero and sets the flaps and pushback speed.
	Aircraft *AircraftProfile
	// Airport is the airport's limits (#335), e.g. airport.LimitsFor; nil
	// uses the global defaults. Its ClimbHandoverFt replaces
	// ClimbHandoverFt, and TaxiMaxKts and ApronMaxKts cap the injected taxi
	// speed where the motion profile is faster.
	Airport *airport.Limits
	// Deice de-ices the aircraft before it departs (#323): on the stand
	// before the pushback, or at a pad on the way to the runway. Nil: no
	// de-icing.
	Deice *Deicing
	// Tug shows a pushback tug (injected departures with a pushback): e.g.
	// NewSimObjectTug with a GSX tug title, or a third-party integration.
	// Nil pushes back without one. The controller passes it its messages.
	Tug PushbackTug `json:"-"`
	// TugWait, when set and true, keeps the tug from setting off for the
	// aircraft: one that comes only once the jetway has gone home (some
	// tugs hook up during boarding, others after).
	TugWait func() bool `json:"-"`
	// PowerOut: a small aircraft leaves its stand under its own power, no
	// tug: forward, a loop round to the side and back past the stand onto
	// the taxilane (planPowerOut), where the loop stays on the pavement and
	// off any stand StandOccupied reports taken; else it is pushed as usual.
	// A light aircraft (AircraftProfile.Light) where the loop does not fit
	// turns round on its own stand on a tight rolling turn (lightTurn).
	PowerOut bool
	// Fuel refuels the aircraft on its stand before the tug comes (#582):
	// e.g. NewSimObjectFuelTruck. Nil: no refuelling shown. The controller
	// passes it its messages.
	Fuel FuelService `json:"-"`
	// Stairs stand at the front left door on a remote stand while it
	// waits (#831): e.g. NewSimObjectStairs. Nil: none.
	Stairs FuelService `json:"-"`
	// GPU powers it on a remote stand while it waits (#832): e.g. a
	// NewSimObjectFuelTruck with GPUSpot. Nil: none.
	GPU FuelService `json:"-"`
	// Buses bring the passengers to the stairs on a remote stand (#887):
	// e.g. NewSimObjectFuelTruck with BusSpot(n), BusesFor of them. They
	// come only with Stairs. Empty: none.
	Buses []FuelService `json:"-"`
	// Deboard are the buses taking the passengers off first, on a
	// turnaround (#887): as Buses, BusDeboardTime at the aircraft. Bus n
	// may share bus n's request ID: it boards once that one is home.
	Deboard []FuelService `json:"-"`
	// StandOccupied reports whether a stand is taken now (an aircraft on it
	// or a reservation, e.g. StandAllocator.Occupant). The push may swing
	// through an empty neighbouring stand (EHAM E3: back into the empty
	// slot beside, turning there), never through a taken one or the
	// terminal ahead of a gate. Nil treats every neighbouring stand as
	// taken. The push is planned at Start and planned again when it begins
	// if a neighbouring stand has been taken or freed since.
	StandOccupied func(stand int) bool `json:"-"`
}

// TaxiEvent reports a state change or progress of a departure taxi.
type TaxiEvent struct {
	State    TaxiState
	ObjectID uint32
	Position airport.LatLon
	// Heading is degrees true; GroundSpeed in knots.
	Heading     float64
	GroundSpeed float64
	OnGround    bool
	// Remaining is the distance to the hold-short point along the route, in
	// meters, while taxiing.
	Remaining float64
	// Taxiway is the name of the taxiway the aircraft is on, "" if unnamed.
	Taxiway string
	// HoldingShortOf names the runway while holding short.
	HoldingShortOf string
	// LimitNode is the clearance limit of a progressive taxi (ClearUpTo), -1
	// for none; AtLimit is set while the aircraft holds there.
	LimitNode airport.NodeID
	AtLimit   bool
	// HoldAt is the runway holding point (graph node) the aircraft holds
	// at, or stops at next on its route, -1 none; ClearedPast are the
	// holding points ahead that its clearances take it past, each until it
	// has passed it (#1532): stop bars off.
	HoldAt      airport.NodeID
	ClearedPast []airport.NodeID
	// Deicing is set while the aircraft is being de-iced (#323).
	Deicing bool
	// PushbackHeld is set while the pushback waits, or stops, for traffic
	// behind the stand (#334).
	PushbackHeld bool
	// PushbackHeldBy is the object it holds for (0 none, or not known).
	PushbackHeldBy uint32
	// HeightFt is the height above the runway during the take-off.
	HeightFt float64
	// Steps is how many steps Sequence has; a new one is told at once.
	Steps int
	// Request is what the crew asks for while HoldForClearances holds the
	// aircraft and it is ready (its own wait is over): "pushback",
	// "start_up" (once the tug has gone), "taxi" (a light aircraft's first
	// call on a stand it taxis out of, AircraftProfile.Light); "" when it
	// asks for nothing (#462). A controller answers with the clearance
	// (ClearPushback, ClearStartUp, ClearToTaxi).
	Request string
	// Turnaround is where a departure on its stand is in the end of its
	// turnaround, before the push (#104 VECTOR.PRO): TurnaroundBoarding,
	// TurnaroundClosing (doors, bridge or stairs, ground equipment away:
	// DoorsCloseTime before the crew is ready), TurnaroundReady (the crew
	// calls "ready for push"); "" once the push is under way, or not a
	// departure on its stand. TurnaroundSince: when that began (zero for
	// boarding); ReadyAt: when the crew is (to be) ready, its own off-block.
	// A pushback given earlier starts the doors closing:
	// the beacon and the push come DoorsCloseTime after it at the soonest.
	Turnaround      string
	TurnaroundSince time.Time
	ReadyAt         time.Time
	// GivingWayTo is the aircraft (object ID) it stops to give way to where
	// their taxi routes cross or merge, 0 for none; a controller may say so
	// ("give way to the A320 passing left to right").
	GivingWayTo uint32
	// GiveWayHoldShort is the taxiway it stops short of to give way, where
	// it would turn onto or cross another one ("" none): a controller may
	// say "hold short of C" for it instead.
	GiveWayHoldShort string
	// StoppedBy is why it stands still while taxiing, short of its
	// holding point ("" moving): "traffic ahead #123", "giving way to #123",
	// "clearance limit", "hold short of runway 12 (crossing)", ... For the
	// log of a stuck aircraft.
	StoppedBy string
	// Lights is the light state the sim reports.
	Lights Lights
	// Takeoff is the take-off configuration chosen for the runway (flaps,
	// thrust, weight; #1566), once the taxi out starts; nil before.
	Takeoff *TakeoffConfig `json:",omitempty"`
	// Err is set for TaxiFailed and for non-fatal warnings such as ErrTaxiStuck.
	Err error
}

// TaxiOption configures a TaxiController.
type TaxiOption func(*TaxiController)

// TaxiWithPushInBackground plans the pushback on a goroutine of its own
// (0.1-0.8 s an aircraft), not in Start on the caller's: a host driving
// many aircraft on one goroutine does not stand them all still while a
// departure spawns. The push waits for its plan.
func TaxiWithPushInBackground() TaxiOption {
	return func(c *TaxiController) { c.pushInBackground = true }
}

// TaxiWithSeed seeds the controller's random choices and timing spreads
// (#343), so a run can be repeated.
func TaxiWithSeed(seed uint64) TaxiOption {
	return func(c *TaxiController) { c.rng = rand.New(rand.NewPCG(seed, 0xdea)) }
}

// TaxiWithIDs sets the first data definition ID and request ID. A controller
// uses 2 definition IDs and 4 request IDs from these bases.
func TaxiWithIDs(defBase, reqBase uint32) TaxiOption {
	return func(c *TaxiController) { c.defBase, c.reqBase = defBase, reqBase }
}

// TaxiController drives one AI aircraft from a stand to a runway: spawn,
// pushback, taxi to the hold-short point and, after ClearForTakeoff, line-up
// and take-off.
//
// Like Fleet and airport.Loader, it never reads the engine stream: the
// application passes every message to Handle. Progress and state changes are
// published on Events. A controller is single use.
//
//	ctl := traffic.NewTaxiController(fleet)
//	ctl.Start(traffic.TaxiRequest{Graph: g, Parking: 18, Runway: "24", Model: "..."})
//	for {
//	    select {
//	    case msg := <-stream: ctl.Handle(msg)
//	    case ev := <-ctl.Events(): // react; call ctl.ClearForTakeoff() when holding short
//	    }
//	}
type TaxiController struct {
	// fcKey and fcAtHold, fcRoll: LineUpAtHold and RollToEnd before the
	// roll, kept for the plan they were forecast on (its route, runway end
	// and line-up), not stepped again every tick for every departure (the
	// towers ask each tick; worldtest TestNightStops 40 s to 388 s).
	fcKey            forecastKey
	fcAtHold, fcRoll time.Duration
	fcHas            uint8 // fcHasAtHold, fcHasRoll
	// Level of detail (#370): how often the injected aircraft is driven.
	detail  *Detail
	detailS detailState
	// monitorStopped: the monitor's data request is stopped (stopMonitor).
	monitorStopped bool
	// mon: the monitor as asked for (monitor_tick.go); monLast its last
	// full answer.
	mon     monitorReq
	monLast taxiMonitor
	mu      sync.Mutex
	fleet   *Fleet
	// services: the airport's tugs and fuel trucks (#830), nil unlimited.
	services ServiceFleet
	defBase  uint32
	reqBase  uint32
	events   chan TaxiEvent
	now      func() time.Time

	req TaxiRequest
	// closeFrom: a pushback given before its doors would close, they close
	// from then (readyAt, #104 VECTOR.PRO); zero none.
	closeFrom time.Time
	// boarding: held boarding (HoldBoarding), its crew not ready whatever
	// its gate says; boardedAt: when that hold ended, the doors closing
	// from then (VECTOR.PRO #117).
	boarding  bool
	boardedAt time.Time
	route     *airport.Route
	state     TaxiState
	objectID  uint32
	last      TaxiEvent
	track     *routeTracker
	stillFrom time.Time
	warned    bool

	// Injected departure (TaxiWithInjector): the shared injected ground
	// driving and the departure specifics.
	groundDrive
	inj    *Injector
	rng    *rand.Rand
	timing timing // this aircraft's draw of the spreads (#343)
	// De-icing (#323): the pad's node, the end of the treatment, done.
	padNode      airport.NodeID
	deiceUntil   time.Time
	deiced       bool
	sent         map[uint32]string
	fast         bool // monitor every frame: throttle progress events
	emittedAt    time.Time
	runway       airport.Runway
	end          airport.RunwayEnd
	runwayLength float64
	lightsSet    bool
	// dark: parked long before its flight, its lights off until the crew
	// is on board (StandServiceLead before the push).
	dark bool
	// extended: placed on the stand once on its extended struts
	// (MovingPitchDeg) as it appears, not at the first push frame.
	extended                                                bool
	gateAt, pushAt, moveAt                                  time.Time
	pushCleared, taxiCleared, lineUpCleared, takeoffCleared bool
	// lineUpAt: when the line-up (or a take-off before it) was cleared,
	// the order two cleared at one runway go in (LineUpClearedAt).
	// lineUpHeld: who the crew, cleared, holds short for (HoldLineUp).
	lineUpAt   time.Time
	lineUpHeld string
	// crossFirst is the first crossing's holding point on route (firstCrossing).
	crossFirst struct {
		route *airport.Route
		at    airport.NodeID
	}
	// climb: the waypoints MSFS AI flies after the injected climb (the
	// SID), for ClimbRoute.
	climb           []types.SIMCONNECT_DATA_WAYPOINT
	pushStopped     bool // HoldPushback: stay on the stand
	takeoffHeld     bool // AbortTakeoff before the roll: wait for ClearForTakeoff, gates or not
	holdingCrossing bool
	alignDist       float64
	// crept: past its holding point without a clearance, stopped on the
	// line-up's path (Creep, an incursion); creepAlign that path's
	// alignment distance.
	crept      bool
	creepAlign float64
	entryBy    uint32 // holding short, the one in its way on (entryTraffic)
	takeoff    *TakeoffMover
	// toConfig is the take-off configuration chosen for the runway
	// (chooseTakeoff, #1566), toProfile the take-off flown in it; nil, zero
	// before.
	toConfig        *TakeoffConfig
	toProfile       TakeoffProfile
	gearUp          bool
	gearUpAt        float64         // this crew's gear-up height above the runway (ft), drawn at the first airborne frame
	gearDownSent    time.Time       // last "gear down" re-sent after lift-off (GearHoldEvery)
	pendingLimit    airport.NodeID  // ClearUpTo before the taxi starts
	climbToFt       float64         // ClimbTo before the hand-over: the climb waypoints no lower
	climbCapFt      float64         // LimitClimb: the climb waypoints no higher (after departure climb to)
	vectorTo        *airport.LatLon // the end of a heading it is flying (FlyHeading)
	turnAfter       *DepartureTurn  // TurnAfterDeparture: the climb turned at the hand-over
	plannedKts      []RoutePoint    // its climb before a speed was assigned (AssignSpeed)
	hasPendingLimit bool
	flaps           surfaceRamp
	frameAt         time.Time
	tugAttached     bool
	tugAttachedAt   time.Time // when the tug was sent for
	fuelAttached    bool
	fuelWaitFrom    time.Time     // first frame waiting on the stand
	fuelDriveIn     time.Duration // the fuel vehicle's way in (DriveIn), from that frame
	fuelUntil       time.Time     // refuelling done (set once at the wing)
	fuelClearFrom   time.Time     // the push first waited for it to leave
	// stairsSvc, gpuSvc, busSvc, deboardSvc: the stand services (#831,
	// #832, #887).
	stairsSvc, gpuSvc  standService
	busSvc, deboardSvc []standService
	pushBranch         airport.NodeID // taxiway the tail is pushed onto (planPushback)
	havePushBranch     bool
	pushJunction       int              // route index of the junction the tail swings at (planPushback; 1: the first)
	pushPts            []airport.LatLon // the push up an alley (planPushback), nil for the fitted push
	pushTurn           bool             // push and turn on the apron (only taxiway at the junction is the way out)
	pushPlanned        *GroundPath      // the push path, planned before it starts (pushPath)
	pushTurnDir        float64          // the way out from the junction
	pushPose           *pushPose        // where the push ends (planPushPose), nil for the older plans
	faceOut            bool             // a self-manoeuvring stand (standFacesOut, at the start)
	powerOut           []airport.LatLon // the loop out of the stand under its own power (PowerOut)
	taxiThrough        bool             // left straight ahead off a taxi-through stand (planTaxiThrough)
	// powerOutArc: powerOut is a light aircraft's tight turn on its stand
	// (lightTurnArc), already smooth: kept as it is in the taxi path.
	powerOutArc bool
	// pushFacing: the heading a push ends facing, asked for with the
	// pushback (ClearPushbackFacing).
	pushFacing     float64
	havePushFacing bool
	// pushPending: the push still being planned (planPushbackLater), the
	// plan to take its pushGen; pushInBackground: Start plans it so.
	pushPending      bool
	pushGen          int
	pushInBackground bool
	// eventsClosed: events closed at the end; nothing is sent after.
	eventsClosed bool
	// noStandard: planning a stand's standard push itself (standardPush).
	noStandard bool
	// rush: expedited (Expedite, #510).
	rush           bool
	emptyNear      []int            // the neighbouring stands empty when the push was planned (StandOccupied)
	origRoute      *airport.Route   // the route planned from the stand, before the push re-planned it
	seq            sequence         // the take-off's steps (Sequence)
	startUpCleared bool             // ClearStartUp: the engines may start
	enginesOn      bool             // started (combustion on)
	enginesReadyAt time.Time        // started up, ready to taxi
	reroute        bool             // ChangeRunway: plan the taxi-out from where it stands when it starts
	fromHere       bool             // the route starts on the edge under the nose (routeFromHere)
	hereVia        []airport.NodeID // TaxiVia: the via points a route from here passes (#443)
	takeoffPhase   TakeoffPhase     // the take-off's phase last frame
	flapsUpNoted   bool
	towPts         []airport.LatLon // the nose gear towed forward after the push (planPushPose), nil for none
	towing         bool             // the tow after the push is under way
}

// SimConnect IDs relative to the bases.
const (
	defOffWaypoints = iota
	defOffMonitor
)

const (
	reqOffSpawn = iota
	reqOffRelease
	reqOffMonitor
	reqOffRemove
)

// taxiMonitor matches the monitor data definition.
type taxiMonitor struct {
	Latitude  float64
	Longitude float64
	Heading   float64
	GroundKts float64
	OnGround  float64
	// LIGHT LANDING, TAXI, STROBE, BEACON, NAV, LOGO, WING
	Lights  [7]float64
	SimTime float64 // SIMULATION TIME, seconds
}

// currentLights is the light state the sim reports.
func (m taxiMonitor) currentLights() Lights {
	on := func(i int) bool { return m.Lights[i] != 0 }
	return Lights{Landing: on(0), Taxi: on(1), Strobe: on(2), Beacon: on(3), Nav: on(4), Logo: on(5), Wing: on(6)}
}

// NewTaxiController creates a controller that spawns and moves its aircraft
// through fleet.
func NewTaxiController(fleet *Fleet, opts ...TaxiOption) *TaxiController {
	c := &TaxiController{
		fleet:   fleet,
		defBase: DefaultTaxiDefinitionBase,
		reqBase: DefaultTaxiRequestBase,
		events:  make(chan TaxiEvent, 256),
		now:     Now,
		rng:     NewRandom(0xdea),
	}
	c.groundDrive = groundDrive{ignoreRunway: -1, limitNode: -1, clock: func() time.Time { return c.now() }, record: c.note}
	c.last.LimitNode, c.last.HoldAt = -1, -1
	for _, o := range opts {
		o(c)
	}
	return c
}

// Events returns the channel of state changes and progress updates. It is
// closed when the controller reaches a terminal state. Progress updates are
// dropped when the channel is full; state changes use the buffer headroom.
func (c *TaxiController) Events() <-chan TaxiEvent { return c.events }

// State returns the current state.
func (c *TaxiController) State() TaxiState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

// DepartureRoute is the departure's SID as it will fly it (nil none): for
// a take-off judged against the traffic on its way in.
func (c *TaxiController) DepartureRoute() []airport.NavPoint {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]airport.NavPoint(nil), c.req.Departure...)
}

// Route returns the planned route, nil before Start.
func (c *TaxiController) Route() *airport.Route {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.route
}

// Sequence is the injected take-off step by step, from the start of the
// roll: rotation, lift-off, gear, flaps, lights, hand-over to MSFS AI.
func (c *TaxiController) Sequence() []SequenceStep {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.seq.list()
}

// ObjectID returns the aircraft's SimConnect object ID, 0 before it exists.
func (c *TaxiController) ObjectID() uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.objectID
}

// Start plans the route and spawns the aircraft at the stand, facing the
// stand's heading. The taxi proceeds as the application passes messages to
// Handle.
func (c *TaxiController) Start(req TaxiRequest) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state != TaxiIdle {
		return ErrAlreadyStarted
	}
	c.timing = drawTiming(c.rng)
	if req.Graph == nil || req.Model == "" {
		return fmt.Errorf("%w: Graph and Model are required", ErrBadTaxiRequest)
	}
	if req.Parking < 0 || req.Parking >= len(req.Graph.Layout.Parking) {
		return fmt.Errorf("%w: parking index %d", ErrBadTaxiRequest, req.Parking)
	}
	req.resolveAircraft()
	fitTug(req.Tug, req.Model) // on the model's real nose gear (refahead.go)
	req.Options = withSpan(req.Options, req.Profile)
	c.padNode = -1
	if d := req.Deice; d != nil && d.Pad != nil {
		// The route passes the pad; the aircraft stops there.
		node, ok := req.Graph.NearestNode(d.Pad.Position, DeicingPadReachMeters)
		if !ok {
			return fmt.Errorf("%w: de-icing pad %q is not on a taxiway", ErrBadTaxiRequest, d.Pad.Name)
		}
		// The pad alone is the engine's stop, not a custom route: a tight way
		// there is taken as any departure's is (airport.RouteOptions.EngineVia).
		req.Options.EngineVia = len(req.Options.Via) == 0 && len(req.Options.Taxiways) == 0
		req.Options.Via = append([]airport.NodeID{node}, req.Options.Via...)
		c.padNode = node
	}
	req.Options.OwnStands = append(slices.Clone(req.Options.OwnStands), req.Parking) // not an obstacle to itself
	if _, end, ok := req.Graph.Layout.RunwayEnd(req.Runway); ok && !end.ForTakeoff() {
		return fmt.Errorf("%w: no take-offs from runway %s (%s)", airport.ErrRunwayEndUse, end.Name, end.Use)
	}
	route, err := departureRoute(req)
	if err != nil {
		return err
	}
	if err := entryLongEnough(req, route); err != nil {
		return err
	}
	rwy, end, _ := req.Graph.Layout.RunwayEnd(req.Runway)
	c.runway, c.end, c.runwayLength = rwy, end, rwy.Length
	c.sent = map[uint32]string{}
	if _, err := TaxiWaypoints(req.Graph, route); err != nil {
		return err
	}
	client := c.fleet.clientOrNil()
	if client == nil {
		return ErrNotConnected
	}

	// Waypoint list and position monitor definitions (cleared first when
	// the ID block is reused).
	c.fleet.redefine(client, c.defBase+defOffWaypoints, c.defBase+defOffMonitor, c.defBase+defOffTick)
	if err := client.AddToDataDefinition(c.defBase+defOffWaypoints, "AI Waypoint List", "number", types.SIMCONNECT_DATATYPE_WAYPOINT, 0, 0); err != nil {
		return err
	}
	if err := client.AddToDataDefinition(c.defBase+defOffTick, "SIMULATION TIME", "seconds", types.SIMCONNECT_DATATYPE_FLOAT64, 0, 0); err != nil {
		return err
	}
	for i, v := range []struct{ name, unit string }{
		{"PLANE LATITUDE", "degrees"},
		{"PLANE LONGITUDE", "degrees"},
		{"PLANE HEADING DEGREES TRUE", "degrees"},
		{"GROUND VELOCITY", "knots"},
		{"SIM ON GROUND", "bool"},
		{"LIGHT LANDING", "bool"}, {"LIGHT TAXI", "bool"}, {"LIGHT STROBE", "bool"}, {"LIGHT BEACON", "bool"},
		{"LIGHT NAV", "bool"}, {"LIGHT LOGO", "bool"}, {"LIGHT WING", "bool"}, {"SIMULATION TIME", "seconds"},
	} {
		if err := client.AddToDataDefinition(c.defBase+defOffMonitor, v.name, v.unit, types.SIMCONNECT_DATATYPE_FLOAT64, 0, uint32(i)); err != nil {
			return err
		}
	}

	if req.ObjectID != 0 {
		// Adopted: no spawn; the aircraft is already on the stand.
		c.req, c.route, c.boarding = req, route, req.Boarding
		c.pushJunction = 1
		c.faceOut = c.faceOutOrThrough()
		if c.req.PowerOut && !c.faceOut {
			if loop, ok := c.planPowerOut(); ok {
				c.powerOut, c.faceOut = loop, true
			}
		}
		if c.inj != nil {
			c.planPushbackLater()
		}
		c.track = newRouteTracker(c.route)
		c.setState(TaxiSpawning, nil)
		c.onSpawned(req.ObjectID)
		return nil
	}
	stand := req.Graph.Layout.Parking[req.Parking]
	standAt := StandPointSide(stand, req.NoseOffset, req.StandSide) // at the stop mark, as arrivals park
	err = c.fleet.RequestNonATC(NonATCOpts{
		Model:  req.Model,
		Livery: req.Livery,
		Tail:   req.Tail,
		Position: types.SIMCONNECT_DATA_INITPOSITION{
			Latitude:  standAt.Lat,
			Longitude: standAt.Lon,
			Altitude:  convert.MetersToFeet(req.Graph.Layout.Altitude),
			Heading:   stand.Heading,
			OnGround:  1,
		},
	}, c.reqBase+reqOffSpawn)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrCreationFailed, err)
	}

	c.req, c.route, c.boarding = req, route, req.Boarding
	c.pushJunction = 1
	c.faceOut = c.faceOutOrThrough()
	if c.req.PowerOut && !c.faceOut {
		if loop, ok := c.planPowerOut(); ok {
			c.powerOut, c.faceOut = loop, true // no tug, no push: out under its own power
		}
	}
	if c.inj != nil {
		c.planPushbackLater() // may re-plan the route from the push; off the connection's goroutine
	}
	c.track = newRouteTracker(c.route)
	c.setState(TaxiSpawning, nil)
	return nil
}

// Handle processes one message and reports whether it belonged to this
// controller.
func (c *TaxiController) Handle(msg engine.Message) bool {
	if msg.SIMCONNECT_RECV == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// Cancelled while the simulator was still creating it: removed when it
	// comes after all (#89).
	if c.state == TaxiCancelled && c.objectID == 0 && types.SIMCONNECT_RECV_ID(msg.DwID) == types.SIMCONNECT_RECV_ID_ASSIGNED_OBJECT_ID {
		if m := msg.AsAssignedObjectID(); uint32(m.DwRequestID) == c.reqBase+reqOffSpawn {
			c.note("removed: created after the cancel", c.fleet.Remove(uint32(m.DwObjectID), c.reqBase+reqOffRemove))
			return true
		}
	}
	if c.state == TaxiIdle || c.state.Terminal() {
		return false
	}
	if c.req.Tug != nil && c.req.Tug.Handle(msg) {
		return true
	}
	if c.req.Stairs != nil && c.req.Stairs.Handle(msg) {
		return true
	}
	if c.req.GPU != nil && c.req.GPU.Handle(msg) {
		return true
	}
	for _, b := range append(c.req.Deboard[:len(c.req.Deboard):len(c.req.Deboard)], c.req.Buses...) {
		if b != nil && b.Handle(msg) {
			return true
		}
	}
	if c.req.Fuel != nil && c.req.Fuel.Handle(msg) {
		return true
	}
	switch types.SIMCONNECT_RECV_ID(msg.DwID) {
	case types.SIMCONNECT_RECV_ID_ASSIGNED_OBJECT_ID:
		m := msg.AsAssignedObjectID()
		if uint32(m.DwRequestID) != c.reqBase+reqOffSpawn || c.state != TaxiSpawning {
			return false
		}
		c.onSpawned(uint32(m.DwObjectID))
		return true
	case types.SIMCONNECT_RECV_ID_SIMOBJECT_DATA:
		m := msg.AsSimObjectData()
		if uint32(m.DwRequestID) != c.reqBase+reqOffMonitor || uint32(m.DwObjectID) != c.objectID {
			return false
		}
		if uint32(m.DwDefineID) == c.defBase+defOffTick {
			c.onPosition(c.tickMonitor(tickTime(m)))
		} else {
			c.monLast, c.mon.haveFull = *engine.CastDataAs[taxiMonitor](&m.DwData), true
			c.onPosition(c.monLast)
		}
		c.syncMonitor()
		return true
	}
	return false
}

// onSpawned hands the new aircraft its waypoints and starts monitoring it.
func (c *TaxiController) onSpawned(objectID uint32) {
	c.objectID = objectID
	c.fleet.Acknowledge(c.reqBase+reqOffSpawn, objectID) // no-op for an adopted aircraft
	if c.inj != nil {
		if err := c.startInjectedDeparture(); err != nil {
			c.fail(err)
		}
		return
	}
	wps, _ := TaxiWaypoints(c.req.Graph, c.route) // validated in Start
	if err := c.fleet.ReleaseControl(objectID, c.reqBase+reqOffRelease); err != nil {
		c.fail(err)
		return
	}
	if err := c.fleet.SetWaypoints(objectID, c.defBase+defOffWaypoints, wps); err != nil {
		c.fail(err)
		return
	}
	client := c.fleet.clientOrNil()
	if client == nil {
		c.fail(ErrNotConnected)
		return
	}
	c.monitorStopped = false
	if err := c.requestMonitor(client, types.SIMCONNECT_PERIOD_SECOND, 0); err != nil {
		c.fail(err)
		return
	}
	c.stillFrom = c.now()
	c.setState(TaxiPushback, nil)
}

// onPosition advances the state machine from a position report.
func (c *TaxiController) onPosition(m taxiMonitor) {
	c.simNow = m.SimTime
	if c.inj != nil {
		c.onDepartureFrame(m)
		return
	}
	pos := airport.LatLon{Lat: m.Latitude, Lon: m.Longitude}
	c.last.Position, c.last.Heading, c.last.GroundSpeed, c.last.OnGround = pos, m.Heading, m.GroundKts, m.OnGround != 0
	seg, along := c.track.advance(pos)
	c.last.Remaining = math.Max(0, c.track.total()-along)
	c.last.Taxiway = c.track.taxiwayAt(seg)

	if m.GroundKts >= StoppedKts {
		c.stillFrom, c.warned = c.now(), false
	}
	switch c.state {
	case TaxiPushback:
		// Pushback ends once the aircraft moves forward past the junction.
		if seg >= 1 && along > c.track.cum[1] && m.GroundKts >= StoppedKts {
			c.setState(TaxiTaxiing, nil)
			return
		}
	case TaxiTaxiing:
		if c.last.Remaining <= HoldShortArrivalMeters && m.GroundKts < StoppedKts {
			c.setState(TaxiHoldingShort, nil)
			return
		}
	case TaxiLiningUp:
		if m.GroundKts > 30 {
			c.setState(TaxiDeparting, nil)
			return
		}
	case TaxiDeparting:
		if m.OnGround == 0 {
			c.stopMonitor()
			c.setState(TaxiComplete, nil)
			return
		}
	}
	if (c.state == TaxiPushback || c.state == TaxiTaxiing) && !c.warned && c.now().Sub(c.stillFrom) > StuckTimeout {
		c.warned = true
		c.emit(ErrTaxiStuck, true)
		return
	}
	c.emit(nil, false)
}

// ClearForTakeoff sends a holding-short aircraft onto the runway and into the
// take-off climb.
func (c *TaxiController) ClearForTakeoff() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.inj != nil {
		// Injected: takes effect at the runway hold-short, during the line-up
		// (a rolling take-off) or lined up; given earlier it waits.
		c.takeoffCleared, c.takeoffHeld = true, false
		if c.lineUpAt.IsZero() {
			c.lineUpAt = c.now()
		}
		return nil
	}
	if c.state != TaxiHoldingShort {
		return ErrNotHoldingShort
	}
	wps, err := LineUpWaypoints(c.req.Graph, c.route)
	if err != nil {
		return err
	}
	if err := c.fleet.SetWaypoints(c.objectID, c.defBase+defOffWaypoints, wps); err != nil {
		return err
	}
	c.setState(TaxiLiningUp, nil)
	return nil
}

// Cancel removes the aircraft from the simulation if it still exists, also
// after the departure completed (handed to MSFS AI), and ends the controller
// if it is still running. It is safe to call at any time.
func (c *TaxiController) Cancel() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.objectID == 0 {
		c.fleet.Abandon(c.reqBase + reqOffSpawn)
	}
	c.removeTug()
	if c.picture != nil {
		c.picture.Forget(c.objectID)
	}
	var err error
	if c.objectID != 0 {
		c.stopMonitor()
		c.detail.forget(c.objectID)
		err = c.fleet.Remove(c.objectID, c.reqBase+reqOffRemove)
		if c.inj != nil {
			c.inj.Forget(c.objectID)
		}
		c.objectID = 0
	}
	if !c.state.Terminal() {
		c.setState(TaxiCancelled, nil)
	}
	return err
}

func (c *TaxiController) stopMonitor() {
	if client := c.fleet.clientOrNil(); client != nil && c.objectID != 0 && !c.monitorStopped {
		c.monitorStopped = true // stopped twice, the simulator refuses the second (exception 3)
		client.RequestDataOnSimObject(c.reqBase+reqOffMonitor, c.mon.def(c.defBase+defOffMonitor, c.defBase+defOffTick), c.objectID,
			types.SIMCONNECT_PERIOD_NEVER, types.SIMCONNECT_DATA_REQUEST_FLAG_DEFAULT, 0, 0, 0)
	}
}

func (c *TaxiController) fail(err error) {
	c.stopMonitor()
	c.removeTug()
	c.setState(TaxiFailed, err)
}

// removeTug takes the pushback tug away (cancel, failure), and the fuel
// truck.
func (c *TaxiController) removeTug() {
	if c.req.Tug != nil {
		c.note("tug", c.req.Tug.Remove())
	}
	c.give(VehicleTug)
	c.removeFuel()
	c.removeStairs()
}

// setState records a state change and publishes it.
func (c *TaxiController) setState(s TaxiState, err error) {
	c.state = s
	c.emit(err, true)
	if s.Terminal() {
		c.give(VehicleTug) // whatever it still holds goes back (#830)
		c.give(VehicleFuel)
		c.give(VehicleStairs)
		c.give(VehicleGPU)
		c.giveBuses()
		c.detail.forget(c.objectID)
		if !c.eventsClosed {
			c.eventsClosed = true
			close(c.events)
		}
	}
}

// emit publishes the current state. Progress updates (important=false) are
// dropped when the channel is full so Handle never blocks the message loop.
func (c *TaxiController) emit(err error, important bool) {
	if c.eventsClosed {
		return // done: a background push plan coming in after the end (it panicked)
	}
	if !important && err == nil && c.fast && len(c.seq.steps) == c.last.Steps && c.now().Sub(c.emittedAt) < time.Second {
		return // progress at most once a second while reading every frame
	}
	c.emittedAt = c.now()
	c.last.Steps = len(c.seq.steps)
	ev := c.last
	ev.State, ev.ObjectID, ev.Err = c.state, c.objectID, err
	if important || len(c.events) < cap(c.events)-16 {
		select {
		case c.events <- ev:
		default:
		}
	}
}

// meters returns q's offset east and north of origin in meters.
func meters(origin, q airport.LatLon) (x, z float64) {
	const r = 6371008.8
	x = (q.Lon - origin.Lon) * math.Pi / 180 * r * math.Cos(origin.Lat*math.Pi/180)
	z = (q.Lat - origin.Lat) * math.Pi / 180 * r
	return x, z
}

// takeoffRun is the runway the aircraft needs to take off
// (RequiredTakeoffRun) at the airport's elevation and req's temperature.
func (req TaxiRequest) takeoffRun() float64 {
	p := req.Takeoff
	if p == (TakeoffProfile{}) {
		p = DefaultTakeoffProfile()
	}
	return RequiredTakeoffRun(p, TakeoffConditions{ElevationFt: convert.MetersToFeet(req.Graph.Layout.Altitude), ISADeviationC: req.ISADeviationC})
}

// entryLongEnough refuses an intersection departure (TaxiRequest.Entry)
// whose runway ahead of the entry is shorter than the aircraft needs:
// RequiredTakeoffRun at the airport's elevation and temperature. A
// full-length departure (Entry "") is not refused: departureRoute sends
// it to the full-length entry when its holding point is too far in
// (#1571), and where that is the most there is, its take-off
// configuration is the crew's (#1566).
func entryLongEnough(req TaxiRequest, route *airport.Route) error {
	if req.Entry == "" || len(route.Nodes) == 0 {
		return nil
	}
	if left, _, ok := runwayAhead(req, route.Nodes[len(route.Nodes)-1]); ok {
		if need := req.takeoffRun(); left < need {
			return fmt.Errorf("%w: runway %s at %s leaves %.0f m, the aircraft needs %.0f m", ErrEntryTooShort, req.Runway, req.Entry, left, need)
		}
	}
	return nil
}

// runShort: route joins req's runway more than FullLengthMeters in from
// the threshold, with less runway left ahead than the aircraft needs.
func runShort(req TaxiRequest, route *airport.Route) bool {
	if route == nil || len(route.Nodes) == 0 {
		return false
	}
	left, from, ok := runwayAhead(req, route.Nodes[len(route.Nodes)-1])
	return ok && from > airport.FullLengthMeters && left < req.takeoffRun()
}

// runwayAhead is the runway left ahead (m) of a departure holding at node
// last for req's runway end, and how far in from the threshold it joins:
// its entry's, else the holding point's own place along the runway; false
// when last is not one of that runway's holding points or entries.
func runwayAhead(req TaxiRequest, last airport.NodeID) (left, from float64, ok bool) {
	if entries, err := req.Graph.RunwayEntries(req.Runway); err == nil {
		for _, e := range entries {
			if e.HeldAt(last) || e.Node == last {
				return e.Remaining, e.FromThreshold, true
			}
		}
	}
	rwy, end, okEnd := req.Graph.Layout.RunwayEnd(req.Runway)
	if last < 0 || int(last) >= len(req.Graph.Nodes) || !okEnd {
		return 0, 0, false
	}
	h := req.Graph.Nodes[last].HoldShort
	if h == nil || h.Runway != rwy.Index {
		return 0, 0, false
	}
	from = h.FromPrimary
	if end.Name == rwy.Secondary.Name {
		from = rwy.Length - h.FromPrimary
	}
	return end.TakeoffRunAhead(from, rwy.Length), from, true
}

// departureRoute is req's route from its stand to its runway
// (RouteToRunwayEntry). A full-length departure (Entry "") routed to a
// holding point that leaves it too little runway goes to the end's
// full-length entry instead, when there is one (#1571: TNCM 10, an A350
// sent to B, 280 m in, past A at the threshold).
func departureRoute(req TaxiRequest) (*airport.Route, error) {
	route, err := req.Graph.RouteToRunwayEntry(req.Parking, req.Runway, req.Entry, req.Options)
	if err != nil || req.Entry != "" || !runShort(req, route) {
		return route, err
	}
	entries, eerr := req.Graph.RunwayEntries(req.Runway)
	if eerr != nil || len(entries) == 0 || entries[0].Taxiway == "" || !req.Graph.ThresholdEntry(req.Runway) {
		return route, nil
	}
	full, ferr := req.Graph.RouteToRunwayEntry(req.Parking, req.Runway, entries[0].Taxiway, req.Options)
	if ferr != nil || len(full.Nodes) == 0 {
		return route, nil
	}
	had, _, _ := runwayAhead(req, route.Nodes[len(route.Nodes)-1])
	if left, _, ok := runwayAhead(req, full.Nodes[len(full.Nodes)-1]); !ok || left <= had {
		return route, nil
	}
	// Still a full-length departure, not one at that entry.
	full.Entry = ""
	return full, nil
}
