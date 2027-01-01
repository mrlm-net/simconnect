package traffic

import (
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"sync"
	"time"
	"unsafe"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/convert"
	"github.com/mrlm-net/simconnect/pkg/engine"
	"github.com/mrlm-net/simconnect/pkg/types"
)

// ErrNoTouchdown is reported when an arriving aircraft passes the runway end
// without touching down (for example with its gear up).
var ErrNoTouchdown = errors.New("traffic: aircraft did not touch down")

// ArrivalState is the phase of an arrival.
type ArrivalState uint8

const (
	ArrivalIdle         ArrivalState = iota // not started
	ArrivalSpawning                         // waiting for the simulator to create the aircraft
	ArrivalApproaching                      // on final
	ArrivalLanding                          // below LandingAGLFt, about to touch down
	ArrivalRollout                          // on the runway after touchdown
	ArrivalVacating                         // off the runway, rolling clear to the vacate stop
	ArrivalAwaitingTaxi                     // stopped clear of the runway: after-landing lights, waiting for taxi clearance
	ArrivalTaxiing                          // taxiing to the stand
	ArrivalHoldingShort                     // holding short of a runway crossing, waiting for ClearToCross
	ArrivalParking                          // on the stand's PARKING path
	ArrivalParked                           // stopped at the stand; the controller no longer moves it
	ArrivalCancelled                        // Cancel was called
	ArrivalFailed                           // an error ended the arrival
)

var arrivalStateNames = [...]string{"idle", "spawning", "approaching", "landing", "rollout", "vacating", "awaiting taxi", "taxiing", "holding short", "parking", "parked", "cancelled", "failed"}

func (s ArrivalState) String() string {
	if int(s) < len(arrivalStateNames) {
		return arrivalStateNames[s]
	}
	return fmt.Sprintf("ArrivalState(%d)", s)
}

// Terminal reports whether the state ends the controller.
func (s ArrivalState) Terminal() bool { return s >= ArrivalParked }

// LandingAGLFt is the height below which an approaching aircraft counts as
// landing.
const LandingAGLFt = 200.0

// ArrivalRequest describes an arrival.
type ArrivalRequest struct {
	Graph   *airport.Graph `json:"-"`
	Runway  string         // runway end to land on, e.g. "24"
	Parking int            // stand parking index; see airport.Layout.ParkingIndex
	Model   string         // aircraft container title
	Livery  string
	Tail    string
	// ObjectID adopts an aircraft already flying (an en route arrival at its
	// STAR entry, #643) instead of creating one: it flies the procedure from
	// where it is, no jump to the spawn point. Procedure flights only.
	ObjectID uint32
	// SpawnNm is how far out on final the aircraft appears; 0 means DefaultSpawnNm.
	SpawnNm float64
	// CrosswindKts is the crosswind on the runway, knots, positive from its
	// right: the injected final is flown crabbed into it
	// (ApproachMover.SetCrosswind).
	CrosswindKts float64
	// WindKts and GustKts (0: no gusts) are the wind at the airport: the
	// injected final balances in it, more in gusts and crosswind
	// (ApproachMover.SetBalance).
	WindKts, GustKts float64
	// Exit forces a runway exit; nil chooses one for the required rollout.
	Exit *airport.RunwayExit
	// GroundAGL sends ground waypoints at 0 ft above ground instead of the
	// airport elevation (experimental; for sloped runways and taxiways).
	GroundAGL bool
	Options   airport.RouteOptions
	// NoseOffset is the distance from the aircraft reference point to the
	// nose for stopping on the stand; 0 means DefaultNoseOffsetMeters.
	NoseOffset float64
	// StandSide moves the stand stop sideways, meters to the right of the
	// parking line (a gate whose simulator parking sits off it, so the
	// jetway meets the door); 0 on the line.
	StandSide float64
	// NoStopWaypoint disables the active stop at the stand (for comparison).
	NoStopWaypoint bool
	// HoldForClearance keeps the aircraft stopped clear of the runway until
	// ClearToTaxi is called; otherwise it continues after AfterLandingDwell.
	HoldForClearance bool
	// AfterLandingDwell is how long the aircraft stays stopped clear of the
	// runway before taxiing on; 0 means DefaultAfterLandingDwell.
	AfterLandingDwell time.Duration
	// Profile is the ground motion of the aircraft type when the ground
	// phase is injected (ArrivalWithInjector); zero means
	// DefaultMotionProfile.
	Profile MotionProfile
	// RollThroughChance is the chance that an injected arrival not holding
	// for clearance only slows to RollThroughKts at the vacate point and taxis
	// on (a rolling clearance); 0 means DefaultRollThroughChance, negative
	// never.
	RollThroughChance float64
	// HoldAtCrossings (injected arrivals) stops the aircraft short of every
	// runway it crosses on the way to the stand until ClearToCross; without
	// it crossings are cleared in advance.
	HoldAtCrossings bool
	// InjectApproach (with ArrivalWithInjector) flies the whole arrival by
	// injection: the final approach on a stable glide path with a flare
	// and a soft touchdown (see ApproachProfile), then the rollout, exit and
	// taxi-in. Without it MSFS AI flies until the rollout.
	InjectApproach bool
	// Rollout is the injected rollout and exit; zero means
	// DefaultRolloutProfile.
	Rollout RolloutProfile
	// Approach is the injected approach; zero means DefaultApproachProfile.
	Approach ApproachProfile
	// FollowMe leads the injected taxi-in to the stand (#890): e.g.
	// NewSimObjectFollowMe. Sent once the aircraft is down, from the fleet
	// (ArrivalWithServices); nil: none. The controller passes it its
	// messages.
	FollowMe FollowMeService `json:"-"`
	// Stairs and Deboard take the passengers off on a remote stand once it
	// has parked (#1771): the stairs at the door, then the buses
	// (BusAfterStairs, each next once the one before is at its spot), each
	// BusDeboardTime at the aircraft; the stairs leave once the buses have.
	// From the fleet; nil: none (an arrival a turnaround's departure takes
	// off, or on a gate).
	Stairs  FuelService   `json:"-"`
	Deboard []FuelService `json:"-"`
	// Procedure (with InjectApproach) is the STAR and approach to fly
	// before the final, e.g. from airport.Procedures.Arrival: the aircraft
	// appears at its first point, MSFS AI flies it to a join point on the
	// extended centreline (ProcedureJoinNm out), and the injected approach
	// takes over there (#315).
	Procedure []airport.NavPoint
	// Circuit (with InjectApproach, instead of Procedure) is a VFR arrival
	// through the circuit (#568): the aircraft appears at the 45° entry to
	// the downwind, MSFS AI flies the downwind and base, and the injected
	// approach takes over on the circuit's short final.
	Circuit *Circuit
	// TouchAndGos (with Circuit) is how many touch-and-goes it makes
	// before its full stop, flying the circuit again after each (#569).
	TouchAndGos int
	// StopAndGo makes each of them a stop-and-go: it brakes to a stop on
	// the runway, waits StopAndGoWait, and takes off from there (#567).
	StopAndGo bool
	// CircuitEntry (with Circuit) is the reporting point it enters over
	// (#566); nil: it appears at the 45° entry to the downwind.
	CircuitEntry *ReportingPoint
	// CircuitJoin (with CircuitEntry) is where the tower joins it
	// (CircuitJoinFor): LegFinal a straight-in approach, else the downwind.
	CircuitJoin CircuitLeg
	// MissedApproach (with InjectApproach) is the published missed approach
	// flown on a go-around (airport.Procedures.MissedApproach), then back
	// round to the final; without it the go-around flies a circuit (#394).
	MissedApproach []airport.NavPoint
	// Aircraft is the aircraft's profile (#324); nil resolves it from
	// Model (ProfileFor). It fills Profile, Approach, Rollout and
	// NoseOffset where those are zero and sets the flaps and lights.
	Aircraft *AircraftProfile
	// Airport is the airport's limits (#335), e.g. airport.LimitsFor; nil
	// uses the global defaults. Its TaxiMaxKts and ApronMaxKts cap the
	// injected taxi-in speed where the motion profile is faster.
	Airport *airport.Limits
	// Ground (with ArrivalWithInjector): an aircraft of ours standing on
	// the ground, handed on by its departure's controller
	// (TaxiController.Release), taxis to Parking from where it stands
	// (PlanReturn): no landing, nothing spawned, Runway only named; it
	// waits for ClearToTaxi (or its dwell) first. nil: an arrival.
	Ground *GroundHandover
}

// ArrivalEvent reports a state change or progress of an arrival.
type ArrivalEvent struct {
	State    ArrivalState
	ObjectID uint32
	// GivingWayTo is the aircraft (object ID) it stops to give way to while
	// taxiing in, 0 for none (TaxiEvent.GivingWayTo).
	GivingWayTo uint32
	// GiveWayHoldShort is the taxiway it stops short of to give way
	// (TaxiEvent.GiveWayHoldShort).
	GiveWayHoldShort string
	// StoppedBy is why it stands still while taxiing in (TaxiEvent.StoppedBy).
	StoppedBy string
	// MissedJoin: MSFS AI flew past the end of its procedure without
	// joining the final (where, how): it needs a direct to the final.
	MissedJoin string
	// Unstable: its approach not stable at the stabilised-approach gate
	// (StabilisedGateFt), the hand-over's height still fading there
	// (#1681); until it joins a final again. Its crew goes around unless
	// the flight is a player's (the world decides). CrewGoAround: its crew
	// went round already, the height left more than could fade before
	// touchdown (not with SetLandsUnstable). RunwayTaken: another aircraft
	// on its runway at its crew's last look before touchdown (#1680), its
	// crew round already (CrewGoAround; not with SetLandsOnOccupied); until
	// it joins a final again.
	Unstable, CrewGoAround, RunwayTaken bool
	Position                            airport.LatLon
	// Steps is how many steps Sequence has; a new one is told at once.
	Steps       int
	AGL         float64 // feet
	Heading     float64
	GroundSpeed float64 // knots
	OnGround    bool
	// Touchdown is the distance past the landing threshold where the aircraft
	// touched down, once it has.
	Touchdown float64
	// TouchdownFpm is the vertical speed just before touchdown (negative).
	TouchdownFpm float64
	// TouchAndGo is set while it is on the runway for a touch-and-go:
	// it takes off again, not vacating (#569).
	TouchAndGo bool
	// Remaining is the distance to the stand along the taxi-in route, in
	// meters, once on the ground.
	Remaining float64
	Taxiway   string
	// HoldingShortOf names the runway the aircraft holds short of, waiting
	// for ClearToCross.
	HoldingShortOf string
	// LimitNode is the clearance limit of a progressive taxi (ClearUpTo), -1
	// for none; AtLimit is set while the aircraft holds there.
	LimitNode airport.NodeID
	AtLimit   bool
	// HoldAt and ClearedPast: the runway holding points, as in TaxiEvent
	// (#1532); the exit's holding point is cleared past while vacating.
	HoldAt      airport.NodeID
	ClearedPast []airport.NodeID
	// Lights is the light state the sim reports.
	Lights Lights
	Err    error
}

// ArrivalOption configures an ArrivalController.
type ArrivalOption func(*ArrivalController)

// ArrivalWithSeed seeds the controller's random choices and timing spreads
// (#343), so a run can be repeated.
func ArrivalWithSeed(seed uint64) ArrivalOption {
	return func(c *ArrivalController) { c.rng = rand.New(rand.NewPCG(seed, 0x5eed)) }
}

// ArrivalWithServices takes the arrival's service vehicles (its follow-me
// car, #890) from f.
func ArrivalWithServices(f ServiceFleet) ArrivalOption {
	return func(c *ArrivalController) { c.services = f }
}

// ArrivalWithIDs sets the first data definition ID and request ID; an
// ArrivalController uses definition IDs defBase+0 to defBase+7 (4 and 5 not
// used) and request IDs reqBase+0 to reqBase+4 from them.
func ArrivalWithIDs(defBase, reqBase uint32) ArrivalOption {
	return func(c *ArrivalController) { c.defBase, c.reqBase = defBase, reqBase }
}

// ArrivalController lands one AI aircraft and taxis it to a stand: it spawns
// the aircraft on final, lowers its gear, and sends one waypoint chain from
// the approach through touchdown, rollout, runway exit and taxi-in to the
// stand (see PlanArrival).
//
// Like TaxiController it never reads the engine stream: pass every message to
// Handle and read progress from Events. A controller is single use.
type ArrivalController struct {
	// exitsFit: by exit, whether it fits and leads on to the stand
	// (ExitsAhead), as looked at for exitsFitKey.
	exitsFit    map[airport.NodeID]bool
	exitsFitKey exitsKey
	// services hands out the follow-me car (#890); fm is the car while it
	// is out, fmSent once it was sent for (or given up), fmStopped since
	// when the aircraft has stood held by it.
	services ServiceFleet
	fm       FollowMeService
	fmSent   bool
	// deboard: the stand services taking the passengers off once parked
	// (#1771, arrival_deboard.go).
	deboard   arrivalDeboard
	fmStopped time.Time
	// Level of detail (#370): how often the injected aircraft is driven.
	detail  *Detail
	detailS detailState
	// monitorStopped: the monitor's data request is stopped (stopMonitor).
	monitorStopped bool
	// mon: the monitor as asked for (monitor_tick.go); monLast its last
	// full answer.
	mon     monitorReq
	monLast arrivalMonitor
	// procSpeed is the speed assigned on the STAR by AbsorbDelay (#391).
	procSpeed float64
	// holding is the hold the arrival flies, nil when none (#392).
	holding *holdState
	mu      sync.Mutex
	fleet   *Fleet
	defBase uint32
	reqBase uint32
	events  chan ArrivalEvent
	now     func() time.Time

	req            ArrivalRequest
	plan           *ArrivalPlan
	state          ArrivalState
	objectID       uint32
	last           ArrivalEvent
	airborne       bool
	track          *routeTracker
	exitAlong      float64 // route distance of the exit node (off the runway)
	stillFrom      time.Time
	stopSent       bool
	anchor         airport.LatLon // last position that moved
	anchorAt       time.Time
	standHeading   float64
	sent           map[uint32]string // send ID → call, for attributing exceptions
	lastVS         float64           // vertical speed at the last airborne report
	warned         bool
	vacateAlong    float64 // route distance of the vacate stop
	exitNamed      bool    // the exit named (VacateAt): no turnoff at the end in its place (#1674)
	vacateStopSent bool
	clearAt        time.Time
	cleared        bool
	wantLights     [5]float64
	lightsAt       time.Time

	// Hybrid ground phase (ArrivalWithInjector): the shared injected ground
	// driving (mover, lights, crossings) and the arrival specifics.
	groundDrive
	inj           *Injector
	fast          bool // monitor every sim frame: throttle progress events
	touchdownAt   time.Time
	clearDist     float64 // injected path distance where the aircraft is clear of the runway
	exitFastTo    float64 // injected path distance the exit speed is kept to (its tail clear too)
	rollThrough   bool    // rolling clearance: slow at the vacate point, do not stop
	headOnAt      time.Time
	vacateDist    float64 // injected path distance of the vacate stop
	standJoin     float64 // the stand's lead-in junction, meters before the path's end
	rng           *rand.Rand
	timing        timing            // this aircraft's draw of the spreads (#343)
	lightsChanged bool              // the sim reported a light change since the last event
	approach      *ApproachMover    // injected approach until the rollout hand-over
	rush          bool              // expedite vacating (Expedite, #510)
	proc          *ArrivalProcedure // STAR and approach flown by MSFS AI (Procedure)
	flyingProc    bool
	goArounds     int // go-arounds flown (GoAround)
	// landsUnstable: lands from an approach not stable at the gate
	// (SetLandsUnstable); landsOccupied: lands with another aircraft on
	// its runway (SetLandsOnOccupied).
	landsUnstable, landsOccupied bool
	// wayOffSent: a way off the runway is in the ground picture
	// (reportWayOff); wayOffWay and wayOffIn are wayOffPlan's (exitWay).
	wayOffSent          bool
	wayOffPlan          *ArrivalPlan
	wayOffWay, wayOffIn []airport.LatLon
	// heightExtends:the ways out and back it was given at its join, too
	// high to make the gate (extendForHeight), since it last joined.
	heightExtends int
	// goAroundFt: the level a go-around climbs to (MSL), until reached: a
	// route re-planned on the way up keeps it (noClimb would hold it where
	// it is; live, TVS354 levelled at 1400 ft at LKPR). 0 once reached.
	goAroundFt float64
	// climbFt: the level a controller's climb clears it to (ClimbTo, MSL),
	// until reached: kept by a route re-planned on the way up, as
	// goAroundFt. 0 once reached.
	climbFt float64
	// gaStreams: the ways in of the others to its runway, for the side of
	// its go-around circuit (SetGoAroundStreams).
	gaStreams [][]airport.LatLon
	// gaOvershootFt: its next go-around climbs this much above its
	// level before coming back down to it (SetGoAroundOvershootFt).
	gaOvershootFt float64
	tngLeft       int           // touch-and-goes still to make (ArrivalRequest.TouchAndGos)
	tng           *TakeoffMover // a touch-and-go's take-off, while it flies it
	sng           *stopAndGo    // a stop-and-go's stop, before its take-off
	// corners: proc's points as planned, before its turns are rounded
	// (proc.Waypoints is the rounded chain flown), with their names ("" for
	// none) and the next one ahead (-1: the nearest). A delay absorbed
	// re-plans from them: from the rounded points, a downwind extended cut
	// into a turn's arc and left loops in the path.
	corners     []types.SIMCONNECT_DATA_WAYPOINT
	cornerNames []string
	cornerNext  int
	// reachFirst: the first corner, a point picked on the map (#443),
	// counts as passed only once reached (off the route, the geometric test
	// passed it at once: OKRVJ told to resume own navigation 0.5 s after
	// its heading).
	reachFirst bool
	// cornerFrom: where the corners were given from (a re-plan from where
	// the aircraft was): the first corner's turn is judged from there.
	cornerFrom airport.LatLon
	// procNext is the waypoint of proc flown to, tracked forward from a
	// known start: after a go-around (whose circuit loops back past the
	// final, where the nearest waypoint is the wrong one), a delay absorbed
	// or a hold left. -1: the nearest (a STAR does not loop).
	procNext int
	// joinMinM: -1 once off its route and reported as MissedJoin, 0
	// otherwise.
	joinMinM float64
	// lastRunwayM is its distance from the threshold at the frame before.
	lastRunwayM float64
	// circuit: flying a go-around's missed approach and circuit; the final
	// is joined again only from its last two points (align, join) — climbing
	// out along the centreline it would look established at once.
	circuit bool
	// gaGearUp: the gear is up after a go-around (raised GoAroundGearUpFt
	// above the runway; down again when the approach takes over).
	gaGearUp bool
	// tromboneNM: how far the downwind was extended on this approach
	// (AbsorbDelay).
	tromboneNM float64
	// circuitExtendNM: how far a circuit's downwind may be extended in all
	// (SetCircuitExtendMax); 0 CircuitMaxExtendNM.
	circuitExtendNM float64
	// baseCall: the downwind was extended with the base turn left to the
	// controller, said once the aircraft is there (BaseDue).
	baseCall bool
	// dogLeg: the dog-leg given on this approach (AbsorbDelay). More delay
	// moves its apex further out while it is still ahead, never a second
	// dog-leg (live, RYR1785: out, back out and round again).
	dogLeg *dogLegState
	// dogLegs: dog-legs given on this approach, for the sequence or for
	// spacing. One only: off and back once, then speed or the hold (live,
	// OKBZM heading 224, back on its STAR 12 s later, then heading 267).
	dogLegs int
	// vectors are the radar vectors still to say for a dog-leg or an
	// extended downwind, each at its corner; vectored: off the STAR on
	// vectors, cleared for the approach with the intercept heading (#661).
	vectors []Vector
	// spacingSaid: the heading of the last "fly heading, for spacing" said
	// (0: none), not said again for a re-plan that keeps it.
	spacingSaid       float64
	vectored          bool
	blend             joinBlend
	flapsPct          float64       // injected flap setting
	seq               sequence      // the landing's steps (Sequence)
	approachPhase     ApproachPhase // the approach's phase last frame
	landingFlaps      bool          // landing flaps noted (started, then set)
	landingFlapsSet   bool
	flapsUpFrom       time.Time // flaps retracting since
	approachLightsSet bool
	spoilers          surfaceRamp    // injected ground spoilers
	reversing         bool           // reverse thrust set (ReverseThrottlePct)
	pendingLimit      airport.NodeID // ClearUpTo before the taxi-in starts
	hasPendingLimit   bool
	takeoverTried     bool
	emittedAt         time.Time

	// backtracking, backFrom: it vacates by a backtrack, which begins at
	// backFrom along the injected path (round and heading back, #1640).
	backtracking bool
	backFrom     float64

	// attitude: as read last nearing the hand-over (arrival_attitude.go).
	attitude    arrivalAttitude
	hasAttitude bool
	// hadRoom: seen on its procedure with STAR to lose time on, before the
	// final part; roomless: it came onto it with none (CanLoseTime). Both
	// afresh with each new procedure.
	hadRoom, roomless bool
}

const (
	arrDefWaypoints = iota
	arrDefMonitor
	arrDefGear
	arrDefLights
)

const (
	arrReqSpawn = iota
	arrReqRelease
	arrReqMonitor
	arrReqRemove
)

type arrivalMonitor struct {
	Latitude  float64
	Longitude float64
	AGL       float64
	Heading   float64
	GroundKts float64
	OnGround  float64
	VS        float64
	Lights    [5]float64 // LIGHT LANDING, TAXI, STROBE, BEACON, NAV
	Logo      float64
	Wing      float64
	AltFt     float64 // MSL: the height to join the final from (0: unknown)
	SimTime   float64 // SIMULATION TIME, seconds
}

// NewArrivalController creates a controller that spawns its aircraft through
// fleet.
func NewArrivalController(fleet *Fleet, opts ...ArrivalOption) *ArrivalController {
	c := &ArrivalController{
		fleet: fleet, defBase: DefaultArrivalDefinitionBase, reqBase: DefaultArrivalRequestBase,
		events: make(chan ArrivalEvent, 256), now: Now,
		rng: NewRandom(0x5eed),
	}
	c.groundDrive = groundDrive{inbound: true, ignoreRunway: -1, limitNode: -1, clock: func() time.Time { return c.now() }, record: c.note}
	c.last.LimitNode, c.last.HoldAt = -1, -1
	for _, o := range opts {
		o(c)
	}
	return c
}

// Events returns state changes and progress; closed at a terminal state.
func (c *ArrivalController) Events() <-chan ArrivalEvent { return c.events }

// State returns the current state.
func (c *ArrivalController) State() ArrivalState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

// Plan returns the arrival plan (runway, exit, taxi-in route, waypoints),
// nil before Start.
func (c *ArrivalController) Plan() *ArrivalPlan {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.plan
}

// Sequence is the injected landing step by step, from the takeover on
// final: gear, flaps, lights, flare, touchdown, spoilers, rollout, vacating.
func (c *ArrivalController) Sequence() []SequenceStep {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.seq.list()
}

// ObjectID returns the aircraft's SimConnect object ID, 0 before it exists.
func (c *ArrivalController) ObjectID() uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.objectID
}

// Start plans the arrival and spawns the aircraft on final.
func (c *ArrivalController) Start(req ArrivalRequest) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state != ArrivalIdle {
		return ErrAlreadyStarted
	}
	c.timing = drawTiming(c.rng)
	c.tngLeft = req.TouchAndGos
	if req.Graph == nil || req.Model == "" || req.Parking < 0 || req.Parking >= len(req.Graph.Layout.Parking) {
		return fmt.Errorf("%w: Graph, Model and a valid Parking are required", ErrBadTaxiRequest)
	}
	req.resolveAircraft()
	req.Options = withSpan(req.Options, req.Profile)
	if req.Ground != nil {
		return c.startGround(req) // back to a stand from where it stands (arrival_ground.go)
	}
	if _, end, ok := req.Graph.Layout.RunwayEnd(req.Runway); ok && !end.ForLanding() {
		return fmt.Errorf("%w: no landings on runway %s (%s)", airport.ErrRunwayEndUse, end.Name, end.Use)
	}
	if err := landingFits(req); err != nil {
		return err
	}
	plan, err := PlanArrival(req.Graph, req.Runway, req.Parking, ArrivalOptions{
		SpawnNm: req.SpawnNm, Exit: req.Exit, Route: req.Options, GroundAGL: req.GroundAGL, NoseOffset: req.NoseOffset, StandSide: req.StandSide,
		TouchdownKts: approachProfileOf(req).TouchdownKts, BrakeDecel: req.Rollout.BrakeDecel, shortRun: shortFieldRun(req), Model: req.Model,
	})
	if err != nil {
		return err
	}
	if !plan.End.ForTakeoff() {
		c.tngLeft = 0 // touch-and-goes need a take-off off it: a full stop (#1661)
	}
	if req.InjectApproach {
		if c.inj == nil {
			return fmt.Errorf("%w: InjectApproach needs ArrivalWithInjector", ErrBadTaxiRequest)
		}
		// Appear exactly where the injected approach starts.
		ap := NewApproachMover(plan.End.LandingThreshold(), plan.End.Heading, plan.SpawnNm*1852, approachProfileOf(req)).Pose()
		plan.Spawn.Latitude, plan.Spawn.Longitude = ap.Position.Lat, ap.Position.Lon
		plan.Spawn.Altitude = convert.MetersToFeet(req.Graph.Layout.Altitude) + ap.HeightFt + convert.MetersToFeet(req.Aircraft.CGHeightM)
		plan.Spawn.Airspeed = types.SIMCONNECT_DATA_INITPOSITION_AIRSPEED(ap.GroundSpeedKts)
		if req.Circuit != nil {
			proc := PlanCircuitArrivalVia(*req.Circuit, req.CircuitEntry, req.CircuitJoin)
			plan.Spawn = proc.Spawn
			c.setCorners(proc.Waypoints, nil)
			proc.Waypoints = roundedChain(airport.LatLon{Lat: proc.Spawn.Latitude, Lon: proc.Spawn.Longitude}, proc.Waypoints, MaxBankDeg(*req.Aircraft))
			// Tracked from its first point: a join from beyond the base turn
			// passes near it on the way in (live, OKKKQ from N63 taken for
			// on base, the nearest point).
			c.proc, c.procNext = proc, 0
		} else if len(req.Procedure) > 0 {
			join := math.Max(plan.SpawnNm, ProcedureJoinNm) * 1852
			jp := NewApproachMover(plan.End.LandingThreshold(), plan.End.Heading, join, approachProfileOf(req)).Pose()
			joinFt := convert.MetersToFeet(req.Graph.Layout.Altitude) + jp.HeightFt
			req.Procedure = soundArcRoute(req.Procedure, plan.End, join, joinFt)
			proc, err := PlanArrivalProcedure(req.Procedure, plan.End, join, joinFt)
			if err != nil {
				return err
			}
			plan.Spawn = proc.Spawn
			// Its corners are the aircraft's turns (roundCorners), named.
			c.setCorners(proc.Waypoints, proc.Names)
			proc.Waypoints = roundedChain(airport.LatLon{Lat: proc.Spawn.Latitude, Lon: proc.Spawn.Longitude}, proc.Waypoints, MaxBankDeg(*req.Aircraft))
			c.proc, c.procNext = proc, -1
		}
	} else if len(req.Procedure) > 0 || req.Circuit != nil {
		return fmt.Errorf("%w: Procedure and Circuit need InjectApproach", ErrBadTaxiRequest)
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
	adopt := req.ObjectID != 0 && c.proc != nil
	if req.ObjectID != 0 && c.proc == nil {
		return fmt.Errorf("%w: ObjectID adopts a procedure flight only", ErrBadTaxiRequest)
	}
	if !adopt {
		if err := c.fleet.RequestNonATC(NonATCOpts{Model: req.Model, Livery: req.Livery, Tail: req.Tail, Position: plan.Spawn}, c.reqBase+arrReqSpawn); err != nil {
			return fmt.Errorf("%w: %v", ErrCreationFailed, err)
		}
	}
	c.req, c.plan = req, plan
	if adopt {
		// Flying already: on with the procedure from where it is.
		defer func() {
			if c.state == ArrivalSpawning {
				c.onSpawned(req.ObjectID)
			}
		}()
	}
	if chance := req.RollThroughChance; c.inj != nil && !req.HoldForClearance && chance >= 0 {
		if chance == 0 {
			chance = DefaultRollThroughChance
		}
		c.rollThrough = c.rng.Float64() < chance
	}
	c.track = newRouteTracker(plan.Route)
	c.exitAlong = c.track.cum[len(plan.Exit.Path)-1]
	c.vacateAlong = c.track.cum[plan.VacateIndex] - plan.VacateBackMeters
	c.setState(ArrivalSpawning, nil)
	return nil
}

// defineData sets up the arrival's data definitions.
func (c *ArrivalController) defineData(client engine.Client) error {
	c.fleet.redefine(client, c.defBase+arrDefWaypoints, c.defBase+arrDefMonitor, c.defBase+arrDefGear, c.defBase+arrDefLights, c.defBase+arrDefTick, c.defBase+arrDefAttitude)
	if err := client.AddToDataDefinition(c.defBase+arrDefWaypoints, "AI Waypoint List", "number", types.SIMCONNECT_DATATYPE_WAYPOINT, 0, 0); err != nil {
		return err
	}
	if err := client.AddToDataDefinition(c.defBase+arrDefTick, "SIMULATION TIME", "seconds", types.SIMCONNECT_DATATYPE_FLOAT64, 0, 0); err != nil {
		return err
	}
	for i, v := range []struct{ name, unit string }{
		{"PLANE LATITUDE", "degrees"}, {"PLANE LONGITUDE", "degrees"}, {"PLANE ALT ABOVE GROUND", "feet"},
		{"PLANE HEADING DEGREES TRUE", "degrees"}, {"GROUND VELOCITY", "knots"}, {"SIM ON GROUND", "bool"},
		{"VERTICAL SPEED", "feet per minute"},
		{"LIGHT LANDING", "bool"}, {"LIGHT TAXI", "bool"}, {"LIGHT STROBE", "bool"}, {"LIGHT BEACON", "bool"}, {"LIGHT NAV", "bool"},
		{"LIGHT LOGO", "bool"}, {"LIGHT WING", "bool"}, {"PLANE ALTITUDE", "feet"}, {"SIMULATION TIME", "seconds"},
	} {
		if err := client.AddToDataDefinition(c.defBase+arrDefMonitor, v.name, v.unit, types.SIMCONNECT_DATATYPE_FLOAT64, 0, uint32(i)); err != nil {
			return err
		}
	}
	if err := defineAttitude(client, c.defBase+arrDefAttitude); err != nil {
		return err
	}
	if err := client.AddToDataDefinition(c.defBase+arrDefGear, "GEAR HANDLE POSITION", "bool", types.SIMCONNECT_DATATYPE_FLOAT64, 0, 0); err != nil {
		return err
	}
	for i, l := range []string{"LIGHT LANDING", "LIGHT TAXI", "LIGHT STROBE", "LIGHT BEACON", "LIGHT NAV"} {
		if err := client.AddToDataDefinition(c.defBase+arrDefLights, l, "bool", types.SIMCONNECT_DATATYPE_FLOAT64, 0, uint32(i)); err != nil {
			return err
		}
	}
	return nil
}

// Handle processes one message and reports whether it belonged to this
// controller.
func (c *ArrivalController) Handle(msg engine.Message) bool {
	if msg.SIMCONNECT_RECV == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// Cancelled while the simulator was still creating it: the aircraft it
	// gets after all is removed at once (#89: it was left in the sim).
	if c.state == ArrivalCancelled && c.objectID == 0 && types.SIMCONNECT_RECV_ID(msg.DwID) == types.SIMCONNECT_RECV_ID_ASSIGNED_OBJECT_ID {
		if m := msg.AsAssignedObjectID(); uint32(m.DwRequestID) == c.reqBase+arrReqSpawn {
			c.note("removed: created after the cancel", c.fleet.Remove(uint32(m.DwObjectID), c.reqBase+arrReqRemove))
			return true
		}
	}
	if c.state == ArrivalParked && (c.fm != nil || c.deboarding()) {
		return c.handleParked(msg) // the follow-me car on its way home (#890), the deboarding (#1771)
	}
	if c.state == ArrivalIdle || c.state.Terminal() {
		return false
	}
	if c.fm != nil && c.fm.Handle(msg) {
		return true
	}
	switch types.SIMCONNECT_RECV_ID(msg.DwID) {
	case types.SIMCONNECT_RECV_ID_ASSIGNED_OBJECT_ID:
		m := msg.AsAssignedObjectID()
		if uint32(m.DwRequestID) != c.reqBase+arrReqSpawn || c.state != ArrivalSpawning {
			return false
		}
		c.onSpawned(uint32(m.DwObjectID))
		return true
	case types.SIMCONNECT_RECV_ID_EXCEPTION:
		e := msg.AsException()
		call, ok := c.sent[uint32(e.DwSendID)]
		if !ok {
			return false
		}
		c.emit(fmt.Errorf("traffic: SimConnect exception %d on %s (parameter %d)", e.DwException, call, e.DwIndex), true)
		return true
	case types.SIMCONNECT_RECV_ID_SIMOBJECT_DATA:
		m := msg.AsSimObjectData()
		if uint32(m.DwRequestID) == c.reqBase+arrReqAttitude && uint32(m.DwObjectID) == c.objectID {
			c.handleAttitude(m)
			return true
		}
		if uint32(m.DwRequestID) != c.reqBase+arrReqMonitor || uint32(m.DwObjectID) != c.objectID {
			return false
		}
		if uint32(m.DwDefineID) == c.defBase+arrDefTick {
			c.onPosition(c.tickMonitor(tickTime(m)))
		} else {
			c.monLast, c.mon.haveFull = *engine.CastDataAs[arrivalMonitor](&m.DwData), true
			c.onPosition(c.monLast)
		}
		c.syncMonitor()
		return true
	}
	return false
}

// onSpawned releases the aircraft to our control, lowers its gear and sends
// the full waypoint chain.
func (c *ArrivalController) onSpawned(objectID uint32) {
	c.objectID = objectID
	c.fleet.Acknowledge(c.reqBase+arrReqSpawn, objectID)
	client := c.fleet.clientOrNil()
	if client == nil {
		c.fail(ErrNotConnected)
		return
	}
	if c.proc != nil {
		if err := c.startProcedure(); err != nil {
			c.fail(err)
		}
		return
	}
	if c.req.InjectApproach {
		if err := c.startInjectedApproach(c.plan.SpawnNm * 1852); err != nil {
			c.fail(err)
		}
		return
	}
	if err := c.fleet.ReleaseControl(objectID, c.reqBase+arrReqRelease); err != nil {
		c.fail(err)
		return
	}
	// Without the gear handle down MSFS AI never touches down (#301).
	gear := [1]float64{1}
	err := client.SetDataOnSimObject(c.defBase+arrDefGear, objectID, types.SIMCONNECT_DATA_SET_FLAG_DEFAULT, 0, uint32(unsafe.Sizeof(gear)), unsafe.Pointer(&gear))
	c.note("gear handle down", err)
	if err != nil {
		c.fail(err)
		return
	}
	c.setLights(true, false, true, true, true, "lights approach")
	if err := c.fleet.SetWaypoints(objectID, c.defBase+arrDefWaypoints, c.plan.Waypoints); err != nil {
		c.fail(err)
		return
	}
	c.monitorStopped = false
	if err := c.requestMonitor(client, types.SIMCONNECT_PERIOD_SECOND, 0); err != nil {
		c.fail(err)
		return
	}
	c.stillFrom = c.now()
	c.setState(ArrivalApproaching, nil)
}

func (c *ArrivalController) onPosition(m arrivalMonitor) {
	c.simNow = m.SimTime
	// A go-around's level reached: re-plans cap it where it is again (not
	// at the level later, from below, climbing it back up).
	if c.goAroundFt > 0 && m.AGL > 0 && m.AGL+convert.MetersToFeet(c.req.Graph.Layout.Altitude) >= c.goAroundFt-goAroundLevelMarginFt {
		c.goAroundFt = 0
	}
	if c.climbFt > 0 && m.AGL > 0 && m.AGL+convert.MetersToFeet(c.req.Graph.Layout.Altitude) >= c.climbFt-goAroundLevelMarginFt {
		c.climbFt = 0
	}
	if m.AGL < 15 { // on the ground: in the ground picture (#334)
		pos, hdg := airport.LatLon{Lat: m.Latitude, Lon: m.Longitude}, m.Heading
		if c.mover != nil && c.state >= ArrivalVacating { // injected: where it is placed
			p := c.mover.Pose()
			pos, hdg = p.Position, p.Heading
		}
		c.reportGround(c.objectID, pos, hdg, c.now())
	}
	c.reportWayOff(airport.LatLon{Lat: m.Latitude, Lon: m.Longitude})
	if l := m.currentLights(); l != c.last.Lights {
		c.last.Lights, c.lightsChanged = l, true // reported even between throttled events
	}
	if c.flyingProc {
		c.onProcedureFrame(m)
		return
	}
	if c.tng != nil || c.sng != nil {
		c.onTouchAndGoFrame()
		return
	}
	if c.approach != nil {
		c.onApproachFrame(m)
		return
	}
	if c.mover != nil {
		c.onInjectedFrame()
		return
	}
	pos := airport.LatLon{Lat: m.Latitude, Lon: m.Longitude}
	c.last.Position, c.last.AGL, c.last.Heading, c.last.GroundSpeed, c.last.OnGround = pos, m.AGL, m.Heading, m.GroundKts, m.OnGround != 0
	t := c.plan.End.Threshold
	past := calc.AlongTrackMeters(t.Lat, t.Lon, c.plan.Runway.Center.Lat, c.plan.Runway.Center.Lon, m.Latitude, m.Longitude)

	if m.OnGround == 0 {
		c.lastVS = m.VS
		c.airborne = true
	}
	// Stopped means not moving: MSFS AI keeps reporting its last commanded
	// ground speed after it stops.
	if c.anchorAt.IsZero() || calc.HaversineMeters(c.anchor.Lat, c.anchor.Lon, pos.Lat, pos.Lon) > StationaryMeters {
		c.anchor, c.anchorAt = pos, c.now()
		c.stillFrom, c.warned = c.now(), false
	}
	stationary := c.now().Sub(c.anchorAt) >= StationarySeconds*time.Second
	off := math.Abs(calc.CrossTrackMeters(c.plan.Runway.Primary.Threshold.Lat, c.plan.Runway.Primary.Threshold.Lon,
		c.plan.Runway.Secondary.Threshold.Lat, c.plan.Runway.Secondary.Threshold.Lon, m.Latitude, m.Longitude))
	// MSFS AI runs its own light logic: our light writes are applied, then
	// overridden. Re-asserting them made the lights flicker (#295), so they
	// are only set at phase changes; see the light events spike.
	if c.state >= ArrivalVacating {
		seg, along := c.track.advance(pos)
		c.last.Remaining = math.Max(0, c.track.total()-along)
		c.last.Taxiway = c.track.taxiwayAt(seg)
	}

	switch c.state {
	case ArrivalApproaching:
		if m.AGL < LandingAGLFt {
			c.setState(ArrivalLanding, nil)
			return
		}
	case ArrivalLanding:
		switch {
		case m.OnGround != 0 && c.airborne:
			c.last.Touchdown, c.last.TouchdownFpm = past-c.plan.End.DisplacedM, c.lastVS
			c.touchdownAt = c.now()
			// MSFS AI switches its lights at its own state changes, touchdown
			// among them: set the landing lights again once it has.
			c.setLights(true, false, true, true, true, "lights rollout")
			c.watchGround()
			c.setState(ArrivalRollout, nil)
			return
		case past > c.plan.Runway.Length+300:
			c.fail(ErrNoTouchdown)
			return
		}
	case ArrivalRollout:
		// Hybrid: take over on the runway once the aircraft has settled and
		// slowed, well before the exit, and drive the rest of the rollout,
		// the exit and the ground phase with the lights kept as they should be.
		if c.inj != nil && !c.takeoverTried && m.OnGround != 0 && m.GroundKts <= TakeoverKts &&
			c.now().Sub(c.touchdownAt) >= TakeoverAfterTouchdown &&
			past+c.profile().WheelbaseMeters < c.plan.Exit.Along-TakeoverBeforeExitMeters {
			c.takeoverTried = true
			if err := c.takeover(m, pos, true); err == nil {
				return
			} else {
				c.emit(err, true) // carry on with MSFS AI
			}
		}
		// Vacating once off the runway surface, near or past the planned exit.
		if off > c.plan.Runway.Width/2+RunwayClearMeters && c.vacatedBy(past, pos) {
			c.track.pos = c.exitAlong
			if c.inj != nil {
				if err := c.takeover(m, pos, false); err == nil {
					c.setState(ArrivalVacating, nil)
					return
				} else {
					// Carry on with MSFS AI rather than fail the arrival.
					c.mover = nil
					c.emit(err, true)
				}
			}
			c.setLights(true, false, true, true, true, "lights vacating")
			c.setState(ArrivalVacating, nil)
			return
		}
	case ArrivalVacating:
		// Stopped clear of the runway: after-landing lights, then wait.
		// Near the vacate stop: stop there actively, as at the stand, so the
		// AI does not creep on towards its last waypoint.
		if !c.vacateStopSent && c.track.pos >= c.vacateAlong-StandStopMeters {
			c.vacateStopSent = true
			c.stopHere(m, "SetWaypoints vacate stop")
		}
		if stationary && c.track.pos >= c.vacateAlong-VacateArriveMeters {
			c.setLights(false, true, false, true, true, "lights taxi")
			c.clearAt = c.now().Add(c.dwell())
			c.setState(ArrivalAwaitingTaxi, nil)
			return
		}
	case ArrivalAwaitingTaxi:
		if c.cleared || (!c.req.HoldForClearance && !c.now().Before(c.clearAt)) {
			c.startTaxi()
			return
		}
	case ArrivalTaxiing:
		if c.last.Remaining <= c.track.lastSegment()+5 {
			c.setState(ArrivalParking, nil)
			return
		}
	case ArrivalParking:
		stop := c.plan.Stop
		d := calc.HaversineMeters(stop.Lat, stop.Lon, m.Latitude, m.Longitude)
		// Past the mark: the position lies ahead of the stop point along the
		// stand heading.
		brg := calc.BearingDegrees(stop.Lat, stop.Lon, m.Latitude, m.Longitude)
		passed := d > 0.5 && math.Cos((brg-c.standHeading)*math.Pi/180) > 0
		// Stop on the mark: replace the chain with a single waypoint where
		// the aircraft is, so it does not roll on towards the overshoot point.
		if !c.stopSent && !c.req.NoStopWaypoint && (d <= StandStopMeters || passed) {
			c.stopSent = true
			c.stopHere(m, "SetWaypoints stand stop")
		}
		if stationary && (d <= ParkedMeters || c.now().Sub(c.stillFrom) > 10*time.Second) {
			c.setLights(false, false, false, true, true, "lights parked")
			c.stopMonitor()
			if d > ParkedMeters {
				c.last.Err = fmt.Errorf("traffic: stopped %.0f m from the stand", d)
			}
			c.setState(ArrivalParked, c.last.Err)
			return
		}
	}
	if (c.state == ArrivalRollout || c.state == ArrivalVacating || c.state >= ArrivalTaxiing) && !c.warned && c.now().Sub(c.stillFrom) > StuckTimeout {
		c.warned = true
		c.emit(ErrTaxiStuck, true)
		return
	}
	c.emit(nil, false)
}

// Cancel removes the aircraft if it still exists, also once it is parked,
// and ends the controller if it is still running.
func (c *ArrivalController) Cancel() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.objectID == 0 {
		c.fleet.Abandon(c.reqBase + arrReqSpawn)
	}
	if c.picture != nil {
		c.picture.Forget(c.objectID)
	}
	var err error
	c.dropFollowMe()
	c.dropDeboard()
	if c.objectID != 0 {
		c.stopMonitor()
		c.detail.forget(c.objectID)
		err = c.fleet.Remove(c.objectID, c.reqBase+arrReqRemove)
		if c.inj != nil {
			c.inj.Forget(c.objectID)
		}
		c.objectID = 0
	}
	if !c.state.Terminal() {
		c.setState(ArrivalCancelled, nil)
	}
	return err
}

func (c *ArrivalController) stopMonitor() {
	if client := c.fleet.clientOrNil(); client != nil && c.objectID != 0 && !c.monitorStopped {
		c.monitorStopped = true // stopped twice, the simulator refuses the second (exception 3)
		client.RequestDataOnSimObject(c.reqBase+arrReqMonitor, c.mon.def(c.defBase+arrDefMonitor, c.defBase+arrDefTick), c.objectID,
			types.SIMCONNECT_PERIOD_NEVER, types.SIMCONNECT_DATA_REQUEST_FLAG_DEFAULT, 0, 0, 0)
	}
}

func (c *ArrivalController) fail(err error) {
	c.dropFollowMe()
	c.dropDeboard()
	c.stopMonitor()
	c.setState(ArrivalFailed, err)
}

func (c *ArrivalController) setState(s ArrivalState, err error) {
	c.state = s
	c.emit(err, true)
	if s.Terminal() {
		c.detail.forget(c.objectID)
		close(c.events)
	}
}

func (c *ArrivalController) emit(err error, important bool) {
	if !important && err == nil && !c.lightsChanged && c.fast && len(c.seq.steps) == c.last.Steps && c.now().Sub(c.emittedAt) < time.Second {
		return // progress at most once a second while reading every frame
	}
	c.emittedAt, c.lightsChanged = c.now(), false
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

// Route tracking window: a position is matched only to route segments
// between trackBehind meters behind and trackAhead meters ahead of the
// progress so far, so a route that doubles back or crosses a runway the
// aircraft is still on cannot make progress jump.
const (
	trackBehind = 30.0
	trackAhead  = 250.0
)

// setLights sets the aircraft's lights by phase: MSFS AI runs its own light
// logic, which switched landing lights and strobes off before the aircraft
// had left the runway and never used taxi lights (#295).
func (c *ArrivalController) setLights(landing, taxi, strobe, beacon, nav bool, desc string) {
	b := func(v bool) float64 {
		if v {
			return 1
		}
		return 0
	}
	c.wantLights = [5]float64{b(landing), b(taxi), b(strobe), b(beacon), b(nav)}
	c.writeLights(desc)
}

func (c *ArrivalController) writeLights(desc string) {
	client := c.fleet.clientOrNil()
	if client == nil || c.objectID == 0 {
		return
	}
	l := c.wantLights
	c.lightsAt = c.now()
	c.note(desc, client.SetDataOnSimObject(c.defBase+arrDefLights, c.objectID, types.SIMCONNECT_DATA_SET_FLAG_DEFAULT, 0, uint32(unsafe.Sizeof(l)), unsafe.Pointer(&l)))
}

// stopHere replaces the waypoint chain with a single waypoint at the
// aircraft's position, which stops it where it is.
func (c *ArrivalController) stopHere(m arrivalMonitor, desc string) {
	wp := []types.SIMCONNECT_DATA_WAYPOINT{groundAlt{agl: true}.waypoint(m.Latitude, m.Longitude, 0)}
	err := c.fleet.SetWaypoints(c.objectID, c.defBase+arrDefWaypoints, wp)
	c.note(desc, err)
	if err != nil {
		c.emit(err, true)
	}
}

// Expedite has the crew vacate the runway faster (#510): RushExitKts
// more at the exit, for a rollout planned from now on.
func (c *ArrivalController) Expedite(on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rush = on
}

// SetHoldForClearance changes ArrivalRequest.HoldForClearance under way:
// off, an arrival waiting clear of the runway taxis in by itself once its
// wait (the dwell from stopping) is over, as one started without it; on,
// it waits for ClearToTaxi. A gated arrival handed back to automatic
// control (an unstaffed ground) is otherwise never cleared to taxi in
// (VECTOR.PRO #109).
//
// On, an arrival given a rolling clearance (RollThroughChance) that has not
// rolled through yet stops at its vacate stop after all: ground holds it
// short there (VECTOR.PRO #151: XDEC, held at its exit for a departure, it
// rolled on into the departure's way out, nose to nose).
func (c *ArrivalController) SetHoldForClearance(hold bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.req.HoldForClearance = hold
	if !hold || !c.rollThrough || c.state > ArrivalVacating {
		return
	}
	c.rollThrough = false
	if c.mover != nil && c.vacateDist > 0 {
		pose := c.mover.Pose()
		v := pose.GroundSpeedKts * ktsToMS
		decel := c.moverProfile().Decel
		stop := c.vacateDist
		if decel > 0 {
			stop = math.Max(stop, pose.Distance+v*v/(2*decel)+2)
		}
		c.mover.SlowAt(0, 0)
		c.mover.HoldAt(stop)
	}
}

// ClearToTaxi clears an aircraft waiting clear of the runway to taxi to its
// stand. Before that it takes effect as soon as the aircraft has stopped.
func (c *ArrivalController) ClearToTaxi() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cleared, c.hasPendingLimit = true, false
	if c.state == ArrivalTaxiing || c.state == ArrivalHoldingShort {
		c.clearLimit() // no limit any more
	}
	if c.state == ArrivalAwaitingTaxi {
		c.startTaxi()
	}
}

// startTaxi sends the taxi-in chain from the vacate stop to the stand.
func (c *ArrivalController) startTaxi() {
	if c.mover != nil {
		if !c.lights.Taxi && !c.rollThrough {
			c.setInjectedLights(LightsTaxi, "lights taxi") // never taxi without it
		}
		c.mover.ClearHold()
		c.holdNextCrossing()
		if c.hasPendingLimit {
			c.hasPendingLimit = false
			if err := c.applyPendingLimit(c.pendingLimit); err != nil {
				c.note("clearance limit", err)
				c.emit(err, true) // #337: the caller learns the limit was not applied
			}
		}
		c.stillFrom, c.warned = c.now(), false
		c.setState(ArrivalTaxiing, nil)
		return
	}
	err := c.fleet.SetWaypoints(c.objectID, c.defBase+arrDefWaypoints, c.plan.TaxiWaypoints)
	c.note("SetWaypoints taxi-in", err)
	if err != nil {
		c.fail(err)
		return
	}
	c.stillFrom, c.warned = c.now(), false
	c.setState(ArrivalTaxiing, nil)
}

// note records the send ID of the request just made, so a later
// SimConnect exception can name it.
func (c *ArrivalController) note(desc string, err error) {
	client := c.fleet.clientOrNil()
	if client == nil || c.sent == nil {
		return
	}
	if id, idErr := client.GetLastSentPacketID(); idErr == nil {
		noteSent(c.sent, id, desc)
	}
	_ = err
}

// routeTracker projects positions onto a route polyline with monotonic
// progress.
type routeTracker struct {
	route *airport.Route
	cum   []float64 // cumulative distance at each route point
	pos   float64   // progress so far, meters along the route
}

// advance matches p to the route within the tracking window and returns the
// segment and the (never decreasing) progress along the route.
func (t *routeTracker) advance(p airport.LatLon) (seg int, along float64) {
	pts := t.route.Points
	best := math.Inf(1)
	seg, along = -1, t.pos
	for i := 1; i < len(pts); i++ {
		if t.cum[i] < t.pos-trackBehind || t.cum[i-1] > t.pos+trackAhead {
			continue
		}
		ax, az := meters(p, pts[i-1])
		bx, bz := meters(p, pts[i])
		dx, dz := bx-ax, bz-az
		l2 := dx*dx + dz*dz
		f := 0.0
		if l2 > 0 {
			f = math.Max(0, math.Min(1, -(ax*dx+az*dz)/l2))
		}
		cx, cz := ax+dx*f, az+dz*f
		if d := cx*cx + cz*cz; d < best {
			best, seg, along = d, i-1, t.cum[i-1]+f*(t.cum[i]-t.cum[i-1])
		}
	}
	if seg < 0 {
		seg = t.segmentAt(t.pos)
	}
	if along > t.pos {
		t.pos = along
	}
	return seg, t.pos
}

// segmentAt returns the segment containing route distance d.
func (t *routeTracker) segmentAt(d float64) int {
	for i := 1; i < len(t.cum); i++ {
		if t.cum[i] >= d {
			return i - 1
		}
	}
	return len(t.cum) - 2
}

func newRouteTracker(r *airport.Route) *routeTracker {
	t := &routeTracker{route: r, cum: make([]float64, len(r.Points))}
	for i := 1; i < len(r.Points); i++ {
		a, b := r.Points[i-1], r.Points[i]
		t.cum[i] = t.cum[i-1] + calc.HaversineMeters(a.Lat, a.Lon, b.Lat, b.Lon)
	}
	return t
}

func (t *routeTracker) total() float64 { return t.cum[len(t.cum)-1] }

// lastSegment is the length of the route's final segment (the PARKING path).
func (t *routeTracker) lastSegment() float64 {
	n := len(t.cum)
	return t.cum[n-1] - t.cum[n-2]
}

// taxiwayAt returns the name of segment seg or the nearest named one before it.
func (t *routeTracker) taxiwayAt(seg int) string {
	for i := min(seg, len(t.route.Edges)-1); i >= 0; i-- {
		if n := t.route.Edges[i].Name; n != "" {
			return n
		}
	}
	return ""
}

// ErrStandFixed is returned by ChangeStand once the aircraft has landed:
// its taxi-in is under way.
var ErrStandFixed = errors.New("traffic: the arrival has landed; its stand is fixed")

// ChangeStand sends the arrival to another stand (parking index), until it
// touches down: the landing and exit stay, the taxi-in is planned from the
// exit to the new stand. For a stand taken meanwhile by other traffic
// (#479: an arrival's stand is reserved when it spawns, 20–40 minutes
// before it lands).
func (c *ArrivalController) ChangeStand(parking int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.plan == nil || c.state > ArrivalLanding {
		return ErrStandFixed
	}
	g := c.req.Graph
	if parking < 0 || parking >= len(g.Layout.Parking) {
		return fmt.Errorf("%w: index %d", airport.ErrUnknownParking, parking)
	}
	// The whole ground part planned again, as Start plans it, with the same
	// exit: the route, the vacate stop, the taxi-in waypoints and the stop
	// on the stand (#87: only the route was replaced; it taxied the new
	// route and parked on the old stop). Planned to the end and back
	// (#1631), still so (#1658: it braked for the exit it can't make).
	exit := c.plan.Exit
	req := c.req
	plan, err := PlanArrival(g, req.Runway, parking, ArrivalOptions{
		SpawnNm: c.plan.SpawnNm, Exit: &exit, Route: req.Options, GroundAGL: req.GroundAGL, NoseOffset: req.NoseOffset, StandSide: req.StandSide,
		TouchdownKts: approachProfileOf(req).TouchdownKts, BrakeDecel: req.Rollout.BrakeDecel, shortRun: shortFieldRun(req),
		endTurn: c.plan.EndTurn, Model: req.Model,
	})
	if err != nil {
		return err
	}
	plan.Spawn = c.plan.Spawn
	// MSFS AI landing it (not injected, its procedure flown): the landing
	// chain to the new vacate stop.
	if !req.InjectApproach && !c.flyingProc && c.objectID != 0 && c.state >= ArrivalApproaching {
		if err := c.fleet.SetWaypoints(c.objectID, c.defBase+arrDefWaypoints, plan.Waypoints); err != nil {
			return err
		}
	}
	c.req.Parking = parking
	c.plan = plan
	c.standHeading = g.Layout.Parking[parking].Heading
	c.track = newRouteTracker(plan.Route)
	c.exitAlong = c.track.cum[len(plan.Exit.Path)-1]
	c.vacateAlong = c.track.cum[plan.VacateIndex] - plan.VacateBackMeters
	return nil
}

// ErrExitFixed is returned by VacateAt once the aircraft is off the runway:
// it has left by the exit it was given.
var ErrExitFixed = errors.New("traffic: the arrival is off the runway; its exit is fixed")

// ErrExitTooTight is returned by VacateAt for an exit the aircraft cannot
// vacate by at any speed: its wings do not fit, or the turn is too sharp
// (airport.Graph.ExitTight), or no way on from it fits.
var ErrExitTooTight = errors.New("traffic: too tight to vacate")

// ErrExitTooClose is returned by VacateAt for an exit the aircraft cannot
// slow down for, after its touchdown or from where it is on the roll, or has
// passed; bestExit passes such an exit too.
var ErrExitTooClose = errors.New("traffic: the arrival cannot make that exit")

// VacateAt sends the arrival off the runway at x — the controller naming the
// exit instead of taking the one the engine chose for the rollout ("vacate
// left at A4"; Doc 4444 12.3.4.20).
//
// THE SAME RE-PLAN AS ChangeStand, from the other end: that one keeps the exit
// and changes the stand, this keeps the stand and changes the exit. The whole
// ground part is planned again rather than the route alone — the vacate stop,
// the taxi-in waypoints and the stop on the stand all hang off the exit, and
// replacing only the route is #87, where the aeroplane taxied the new way and
// parked on the old spot.
//
// ON THE ROLL too, where a tower says it most (#1330): the rollout is a braking
// profile to the exit's distance and turn-off speed, so the deceleration is
// planned again from where the aircraft is, as at the take-over. Refused when
// it cannot make that exit at its speed under firm braking, or has passed it;
// off the runway, ErrExitFixed.
func (c *ArrivalController) VacateAt(x airport.RunwayExit) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.vacateAt(x)
}

// ExitsAhead are the exits off the landing runway, in order along it,
// that VacateAt would take now: ahead of the aircraft and in reach at its
// speed (on its approach, of the touchdown), fitting it, with a way on to
// its stand; the exit planned among them. Nil once it is off the runway or
// has no plan. A tower offers "vacate" only with one ahead, and names the
// sides it may say (VECTOR.PRO #111: offered on LOWI 26 and TNCM 10 with
// none on either side, refused when given).
func (c *ArrivalController) ExitsAhead() []airport.RunwayExit {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.plan == nil || c.state > ArrivalRollout {
		return nil
	}
	g, req := c.req.Graph, c.req
	exits, err := g.RunwayExits(c.plan.End.Name)
	if err != nil {
		return nil
	}
	rolling := c.state == ArrivalRollout
	reach := exitReach{approachProfileOf(req).TouchdownKts, req.Rollout.BrakeDecel, shortFieldRun(req)}
	opts := req.Options
	if half := c.profile().SpanMeters / 2; half > opts.HalfSpan {
		opts.HalfSpan = half
	}
	// Whether an exit fits and leads on to the stand does not change while
	// the stand and the planned exit stay: route searches, looked at once
	// (asked at every event, they took a third of a busy World's time).
	key := exitsKey{parking: req.Parking, planned: c.plan.Exit.Node}
	if c.exitsFit == nil || c.exitsFitKey != key {
		c.exitsFit, c.exitsFitKey = map[airport.NodeID]bool{}, key
	}
	fits := func(x airport.RunwayExit) bool {
		ok, seen := c.exitsFit[x.Node]
		if !seen {
			ok = c.exitTight(x) == ""
			if ok {
				_, err := g.RouteFromRunway(x, req.Parking, opts)
				ok = err == nil
			}
			c.exitsFit[x.Node] = ok
		}
		return ok
	}
	var out []airport.RunwayExit
	for i, x := range exits {
		if x.Node == c.plan.Exit.Node && (rolling || c.plan.EndTurn) {
			if !rolling || c.plan.EndTurn || c.canMakeExit(x) == nil {
				out = append(out, x) // its plan: taken as it is
			}
			continue
		}
		if rolling {
			if c.canMakeExit(x) != nil {
				continue
			}
		} else if landingAlong(g, c.plan.End.Name, x) < reach.rollout(ExitSpeed(x)) && i != len(exits)-1 {
			continue
		}
		if !fits(x) {
			continue
		}
		out = append(out, x)
	}
	return out
}

// exitsKey: what ExitsAhead's per-exit look (exitsFit) was taken for.
type exitsKey struct {
	parking int
	planned airport.NodeID
}

// vacateAt is VacateAt with c.mu held.
func (c *ArrivalController) vacateAt(x airport.RunwayExit) error {
	if c.plan == nil || c.state > ArrivalRollout {
		return ErrExitFixed
	}
	g := c.req.Graph
	req := c.req
	rolling := c.state == ArrivalRollout
	// Named the exit it is planned back to from the end: that plan (#1658).
	if (rolling || c.plan.EndTurn) && c.plan.Exit.Node == x.Node {
		return nil
	}
	if why := c.exitTight(x); why != "" {
		return fmt.Errorf("%w: %s: %s", ErrExitTooTight, x.Taxiway, why)
	}
	if rolling {
		if err := c.canMakeExit(x); err != nil {
			return err
		}
	} else {
		reach := exitReach{approachProfileOf(req).TouchdownKts, req.Rollout.BrakeDecel, shortFieldRun(req)}
		exits, err := g.RunwayExits(c.plan.End.Name)
		if err != nil {
			return err
		}
		if landingAlong(g, c.plan.End.Name, x) < reach.rollout(ExitSpeed(x)) && len(exits) > 0 && x.Node != exits[len(exits)-1].Node {
			return fmt.Errorf("%w: %s", ErrExitTooClose, x.Taxiway)
		}
	}
	// Another one it doesn't make before the end: to the end and back to it
	// (#1658). On the roll canMakeExit has found it made.
	endTurn := !rolling && (c.plan.EndTurn || c.plan.EndTurnoff) &&
		!exitReach{approachProfileOf(req).TouchdownKts, req.Rollout.BrakeDecel, shortFieldRun(req)}.makes(g, c.plan.End.Name, x)
	if err := c.planExit(x, true, endTurn); err != nil {
		return err
	}
	c.exitNamed = true
	if rolling && c.mover != nil {
		pose := c.mover.Pose()
		return c.takeover(arrivalMonitor{Latitude: pose.Position.Lat, Longitude: pose.Position.Lon, Heading: pose.Heading, GroundKts: pose.GroundSpeedKts}, pose.Position, true)
	}
	return nil
}

// exitTight is why x does not fit the aircraft (airport.Graph.ExitTight, or
// no way on from it fits), "" when it does. c.mu held.
//
// The way on is the exit's fault only when the planned exit has one that
// fits: a stand reached tight from every exit (a narrow apron) is tight
// whichever exit is named, so it refuses none of them.
func (c *ArrivalController) exitTight(x airport.RunwayExit) string {
	return c.exitTightTurning(x, airport.MaxExitAngle+airport.ExitAngleTolerance)
}

// exitTightTurning is exitTight with x bending back up to maxTurn degrees
// (airport.Graph.ExitTightTurning): a turnoff at the far end, taken at taxi
// speed (#1674). c.mu held.
func (c *ArrivalController) exitTightTurning(x airport.RunwayExit, maxTurn float64) string {
	g, req := c.req.Graph, c.req
	opts := req.Options
	if half := c.profile().SpanMeters / 2; half > opts.HalfSpan {
		opts.HalfSpan = half
	}
	why := g.ExitTightTurning(x, c.plan.End.Heading, maxTurn, opts)
	if why == "" && x.Node != c.plan.Exit.Node {
		if r, err := g.RouteFromRunway(x, req.Parking, opts); err == nil && r.Tight {
			if cur, err := g.RouteFromRunway(c.plan.Exit, req.Parking, opts); err != nil || !cur.Tight {
				why = "no way on from it fits"
			}
		}
	}
	return why
}

// planExit plans the arrival again with exit x, from the landing on: the
// route, the vacate stop and the taxi-in; ai: MSFS AI landing it is given
// the new landing chain too. c.mu held.
func (c *ArrivalController) planExit(x airport.RunwayExit, ai, endTurn bool) error {
	req := c.req
	plan, err := PlanArrival(req.Graph, req.Runway, req.Parking, ArrivalOptions{
		SpawnNm: c.plan.SpawnNm, Exit: &x, Route: req.Options, GroundAGL: req.GroundAGL, NoseOffset: req.NoseOffset, StandSide: req.StandSide,
		TouchdownKts: approachProfileOf(req).TouchdownKts, BrakeDecel: req.Rollout.BrakeDecel, shortRun: shortFieldRun(req),
		endTurn: endTurn, Model: req.Model,
	})
	if err != nil {
		return err
	}
	plan.Spawn = c.plan.Spawn
	// MSFS AI landing it (not injected, its procedure flown): the landing
	// chain to the new vacate stop, as ChangeStand re-points it.
	if ai && !req.InjectApproach && !c.flyingProc && c.objectID != 0 && c.state >= ArrivalApproaching {
		if err := c.fleet.SetWaypoints(c.objectID, c.defBase+arrDefWaypoints, plan.Waypoints); err != nil {
			return err
		}
	}
	c.plan = plan
	c.track = newRouteTracker(plan.Route)
	c.exitAlong = c.track.cum[len(plan.Exit.Path)-1]
	c.vacateAlong = c.track.cum[plan.VacateIndex] - plan.VacateBackMeters
	return nil
}

// exitTurnReach is how fast (m/s) an aircraft whose nose gear is at nose
// may be to leave by the planned exit (#1586): braking at the rollout's
// BrakeDecel it slows to the exit speed by the exit and, through the exit's
// turn, to the turn speed its radius allows at ExitLateralAccel (v²/r,
// about 0.11 g) and the turn-rate cap, as the injected rollout is flown.
func (c *ArrivalController) exitTurnReach(nose airport.LatLon) float64 {
	ro := c.rolloutProfile()
	route := c.plan.Route.Points
	upto := min(c.plan.ClearAt()+2, len(route)-1)
	pts := append([]airport.LatLon{nose}, route[:upto+1]...)
	prof := c.profile()
	prof.CruiseKts = 400
	path, err := newGroundPath(pts, prof, firmZone{meters: math.Inf(1), decel: ro.BrakeDecel, lateral: ro.ExitLateralAccel})
	if err != nil {
		return 0
	}
	exitKts := ro.ExitKts
	if c.plan.Exit.HighSpeed {
		exitKts = ro.HighSpeedExitKts
	}
	if c.plan.EndTurnoff {
		// A turnoff leading back at the far end: at taxi speed (#1674).
		exitKts = math.Min(exitKts, ExitSpeed(c.plan.Exit))
	}
	path.limitTurnOff(c.plan.End.Heading, 0, path.Length(), ro.ExitKts)
	// The exit speed by the exit, braking at BrakeDecel to it from here
	// (#1671). Worked out here, not put on the path: a cap on a range of no
	// length held no point of it and capped nothing. Not from
	// rolloutExitLeadM before it, where the rollout plans it: one a little
	// over its plan there brakes on to the exit and still makes it (LKPR 30,
	// a P28A at 53 kt 155 m short of R).
	ve := exitKts * ktsToMS
	return math.Min(path.limitAt(0), math.Sqrt(ve*ve+2*ro.BrakeDecel*localDist(nose, route[0])))
}

// exitInReach (#1586): taken over on the runway, the aircraft must slow to
// its exit's turn speed before it turns off (exitTurnReach). When it is too
// fast for the planned exit it rolls on to the first later one it can make
// that fits and reaches its stand, the last such at worst; never turning
// off at roll-out speed. c.mu held.
func (c *ArrivalController) exitInReach(kts float64, nose airport.LatLon) {
	if c.plan.Backtrack || c.req.Graph == nil {
		return
	}
	v := kts * ktsToMS
	if c.exitTurnReach(nose) >= v {
		return
	}
	exits, err := c.req.Graph.RunwayExits(c.plan.End.Name)
	if err != nil {
		return
	}
	was := c.plan.Exit
	for _, x := range exits {
		if x.Along <= c.plan.Exit.Along || c.exitTight(x) != "" {
			continue
		}
		if c.planExit(x, false, false) != nil {
			continue
		}
		if c.exitTurnReach(nose) >= v {
			break
		}
	}
	if c.plan.Exit.Node != was.Node {
		c.seq.add(c.now(), "too fast for "+was.Taxiway+": rolling on to "+c.plan.Exit.Taxiway, 0, kts)
	}
}

// canMakeExit reports whether the aircraft on the roll can leave by x: ahead
// of its nose, and slowing to the turn-off speed by rolloutExitLeadM before it
// under firm braking. c.mu held.
func (c *ArrivalController) canMakeExit(x airport.RunwayExit) error {
	var pos airport.LatLon
	var hdg, kts float64
	switch {
	case c.mover != nil:
		p := c.mover.Pose()
		pos, hdg, kts = p.Position, p.Heading, p.GroundSpeedKts
	case c.approach != nil:
		p := c.approach.Pose()
		pos, hdg, kts = p.Position, p.Heading, p.GroundSpeedKts
	default:
		pos, hdg, kts = c.last.Position, c.last.Heading, c.last.GroundSpeed
	}
	end := c.plan.End
	along := alongHeading(end.Threshold, end.Heading, NoseGear(pos, hdg, c.profile()))
	// Round at the end already, what lies further along is behind it (#1658).
	if c.plan.EndTurn && math.Abs(headingDiff(hdg, end.Heading)) > 90 {
		return fmt.Errorf("%w: turned round, past %s", ErrExitTooClose, x.Taxiway)
	}
	if x.Along <= along {
		return fmt.Errorf("%w: past %s", ErrExitTooClose, x.Taxiway)
	}
	v, vx := kts*ktsToMS, ExitSpeed(x)*ktsToMS
	if need := (v*v-vx*vx)/(2*c.rolloutProfile().BrakeDecel) + rolloutExitLeadM; x.Along-along < need {
		return fmt.Errorf("%w: too fast for %s, %.0f kt with %.0f m to it", ErrExitTooClose, x.Taxiway, kts, x.Along-along)
	}
	return nil
}

// vacatedBy: off the runway surface at pos (past meters from the landing
// threshold), the aircraft has vacated where its plan leaves the runway:
// near or past the planned exit, or after a backtrack (#1563) at the way
// off it, not the turning bay it turned round on.
func (c *ArrivalController) vacatedBy(past float64, pos airport.LatLon) bool {
	if !c.plan.Backtrack {
		return past > c.plan.Exit.Along-100
	}
	at := c.plan.ClearAt()
	if c.plan.Route == nil || at >= len(c.plan.Route.Points) {
		return past > c.plan.Exit.Along-100
	}
	return localDist(pos, c.plan.Route.Points[at]) < backtrackOffMeters
}

// backtrackOffMeters: within this of the way off the runway after a
// backtrack, an aircraft off the runway surface has vacated.
const backtrackOffMeters = 80.0
