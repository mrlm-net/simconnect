package traffic

import (
	"fmt"
	"math"
	"sync"
	"time"
	"unsafe"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/engine"
	"github.com/mrlm-net/simconnect/pkg/types"
)

// Lights is the exterior light state of an injected aircraft.
type Lights struct {
	Nav, Beacon, Strobe, Taxi, Landing, Logo, Wing bool
}

// Light states by phase, following common airline procedures.
var (
	LightsParked   = Lights{Nav: true, Logo: true}
	LightsPushback = Lights{Nav: true, Beacon: true, Logo: true}
	LightsTaxi     = Lights{Nav: true, Beacon: true, Taxi: true, Logo: true}
	LightsRunway   = Lights{Nav: true, Beacon: true, Strobe: true, Taxi: true, Landing: true, Logo: true}
)

// Injector drives aircraft by position injection (#309). While an aircraft
// is driven by MSFS AI, the AI overrides its lights within about a second;
// once it is taken over here, nothing does, so lights set with SetLights
// stay as set.
//
// Takeover releases AI control and freezes position, altitude and attitude,
// so the aircraft moves only when Place writes it (at InjectHz, from a
// GroundMover). The ground height under each aircraft is requested every
// sim frame; feed messages to Handle. Release unfreezes the aircraft.
//
// Like the other types in this package, Injector never reads the client's
// stream.
type Injector struct {
	now              func() time.Time // the wall clock (tests set it)
	client           engine.Client
	defBase, reqBase uint32
	evtBase          uint32
	registered       bool
	mu               sync.Mutex
	objects          map[uint32]*injected // by object ID
	byRequest        map[uint32]uint32    // ground request ID → object ID
	slots            [injectMaxAircraft]bool
	sent             map[uint32]string
	// simless: no simulator behind the client (SimlessAI, Vector): what is
	// written is the pose a host draws, not an instruction to MSFS.
	simless bool
	// rests: by aircraft title, how a model rests standing (CG height,
	// pitch) as last seen before we placed one: for one not seen standing
	// (an arrival, created in the air), so it is placed at its rest pitch
	// too, not on extended struts (MovingPitchDeg).
	rests map[string][2]float64
	// mains: by aircraft title, the CG height (feet) the simulator rests it
	// at on its main gear nose up, the turn on the gear taken off
	// (mainsCG).
	mains map[string]float64
	// struts: by model (strutsKey, its static CG height), how far (feet)
	// the simulator shows it above its static CG height on its extended
	// struts, on the ground at any pitch but its static one (struts.go).
	struts map[int]float64
	// reach: by model, how far above its static CG height its struts hold
	// it at its static pitch with the flag, learnt where it snapped back
	// beyond (struts.go).
	reach map[int]float64
	// strutsGen: counts what struts and reach learnt (StrutsLearnt).
	strutsGen uint64
	// gearStep: by aircraft title, how far down the writes HoldGearDown has
	// come for a model that refuses them.
	gearStep map[string]int
	// ground: the ground elevation seen under our aircraft, by position.
	ground groundMap
	// rateAt: the ground request rates last looked over; rateActiveAt: the
	// last injector call (ground_rate.go).
	rateAt, rateActiveAt time.Time
}

type injected struct {
	id             uint32 // its object ID
	slot           int
	groundFt, cgFt float64
	staticPitch    float64 // degrees, the simulator's convention
	haveGround     bool
	// restFt and restPitch: how the aircraft itself rested on its gear
	// before we placed it (CG above the ground, pitch), measured while
	// stopped. Its gear compresses under its weight: live, a Fenix A319
	// sat 1.1 ft below STATIC CG TO GROUND, so placed at the static
	// values the nose wheel floated as the tug connected (2026-10-03).
	restFt, restPitch float64
	haveRest          bool
	placed            bool // placed by us: the samples since are our own
	lights            Lights
	lightsSent        bool
	taken             bool // taken over (released and frozen), not just watched
	// title: the aircraft title (SetModel); onGroundRun: our placements on
	// the ground in a row.
	title       string
	placedAt    time.Time // when it was last placed on the ground (place)
	onGroundRun int
	// groundPrev: the last two ground samples (groundSeen of them), the
	// later one at groundPrevAt (groundSample).
	groundPrev [2]float64
	groundSeen int
	// groundOff: what the last cell read differed from the sample then
	// (groundOffFrom), at groundOffPos and groundOffAt (groundUnder).
	groundOff, groundOffFrom float64
	groundOffPos             airport.LatLon
	groundOffAt              time.Time
	groundPrevAt             airport.LatLon
	// cgShown: the height above the ground last sent (its rest or static
	// CG term), at cgShownAt: a new value blends in (smoothCG).
	cgShown   float64
	cgShownAt time.Time
	// sentGround: the on-ground flag last sent (-1 none yet). With the flag
	// set the simulator puts the wheels on the ground at its own height,
	// whatever we send: a change of the flag blends (smoothCG).
	sentGround int8
	// takeoffDown: with no simulator (Injector.simless), its last write was
	// a take-off with the main wheels on the runway (takeoffWheelsDown).
	takeoffDown bool
	// strutsUp: raised on its struts ahead of rotation (strutsAhead), the
	// only place their reach is learnt.
	strutsUp bool
	// strutsDown: let down from its struts after the nose came down on a
	// rollout, the other place their reach is learnt.
	strutsDown bool
	sent       lastSent // the last placement sent (traceJump)
	simStep    float64  // the simulator's step behind the coming placement, seconds (noteSimStep)
	// groundShownFt: the ground height it was last placed on, at
	// groundShownPos and groundShownAt (groundShown).
	groundShownFt  float64
	groundShownPos airport.LatLon
	groundShownAt  time.Time
	// gearSends: HoldGearDown writes tracked for an exception (the first
	// few after each change of gearStep); gearStep: as Injector.gearStep.
	gearSends int
	gearStep  int
	// touchdown: placed landing on its main gear, nose up, the on-ground
	// flag set (PlaceAir), the main gear mainArm meters behind its
	// reference point: what the simulator shows then is its mains height.
	touchdown bool
	mainArm   float64
	// touchPitch: the pitch it touched down at on its main gear (PlaceAir),
	// the nose coming down from it since; 0 when not derotating.
	touchPitch float64
	// nose: its nose wheel steering (steer.go).
	nose nosewheel
	// wheels: which way it travels, for the wheel spin (wheels.go).
	wheels wheelSpin
	// cellBias: how far its samples stood from the ground map's cells others
	// wrote (noteCellBias), measured at cellBiasPos at cellBiasAt.
	cellBias    float64
	cellBiasPos airport.LatLon
	cellBiasAt  time.Time
	// rate: its ground request's rate and its last placement
	// (ground_rate.go).
	rate groundRate
}

// mainsMinPitchDeg: nose up at least this much an aircraft on the ground
// rests on its main gear alone (Injector.mainsCG learnt from it).
const mainsMinPitchDeg = 2.0

// Injector definition, request and event offsets.
const (
	injDefPosition = iota
	injDefGround
	injDefGear
	injDefFlaps
	injDefSpoilers
	injDefEngine1 // GENERAL ENG COMBUSTION:1, one definition per engine up to injMaxEngines
)

// injMaxEngines is how many engines SetEngines reaches.
const injMaxEngines = 4

// injDefGearDown: the gear handle and the gear's positions, written
// together by HoldGearDown (after the engines' definitions).
const injDefGearDown = injDefEngine1 + injMaxEngines

// injDefThrottle1: GENERAL ENG THROTTLE LEVER POSITION:1, one definition
// per engine up to injMaxEngines (SetThrottle).
const injDefThrottle1 = injDefGearDown + 1

// injDefGearDownPartial: the gear handle and the nose gear's position, for
// a model that refuses the main gears' (HoldGearDown).
const injDefGearDownPartial = injDefThrottle1 + injMaxEngines

// injDefSteer: ROTATION VELOCITY BODY Y, the yaw rate the nose wheel's
// steering is animated from (steer.go).
const injDefSteer = injDefGearDownPartial + 1

// injDefGroundFast: the ground under a moving object only (GROUND ALTITUDE,
// PLANE LATITUDE, PLANE LONGITUDE: injectGroundFast), read on the frames
// injDefGround's other values are not used (ground_rate.go).
const injDefGroundFast = injDefSteer + 1

// injDefSignals: WAGON FRONT LINK ORIENTATION and WAGON BACK LINK
// ORIENTATION together, a GSX follow-me car's roof light and sign
// (SetFollowMeSignals, followme_signals.go).
const injDefSignals = injDefSteer + 2

// injDefTowbar: WAGON BACK LINK ORIENTATION, the angle of a GSX stick
// tug's towbar (SetTowbarAngle, tug_bar.go). Clear of injDefSteer + 2, the
// follow-me signals.
const injDefTowbar = injDefSteer + 3

// injDefWheels: VELOCITY BODY Z, the speed the models turn their wheels
// from, written backwards on a push (wheels.go).
const injDefWheels = injDefTowbar + 1

// gearTrackSends: the first HoldGearDown writes of an aircraft watched for
// an exception (it is written every frame on the take-off roll).
const gearTrackSends = 3

const (
	injEvtFreezeLatLon = iota
	injEvtFreezeAlt
	injEvtFreezeAtt
	injEvtNav
	injEvtBeacon
	injEvtStrobe
	injEvtTaxi
	injEvtLanding
	injEvtLogo
	injEvtWing
	injectEventCount
)

var injectEventNames = [injectEventCount]string{
	"FREEZE_LATITUDE_LONGITUDE_SET", "FREEZE_ALTITUDE_SET", "FREEZE_ATTITUDE_SET",
	"NAV_LIGHTS_SET", "BEACON_LIGHTS_SET", "STROBES_SET", "TAXI_LIGHTS_SET",
	"LANDING_LIGHTS_SET", "LOGO_LIGHTS_SET", "WING_LIGHTS_SET",
}

// injectGround is the ground under an aircraft and how it rests on its
// gear: CG height and STATIC PITCH, the attitude it sits at (the
// simulator's pitch convention, as PLANE PITCH DEGREES: an A320 rests at
// about +0.8°). Placed level, a model resting nose-up dug its nose wheel
// into the ground (live, 2026-10-02).
type injectGround struct {
	GroundFt, CGFt, StaticPitch       float64
	PlaneFt, PlanePitch, OnGround, GS float64
	Lat, Lon                          float64 // where the ground was sampled
}

// injectGroundFast is injDefGroundFast's answer: the ground alone.
type injectGroundFast struct {
	GroundFt, Lat, Lon float64
}

// Rest limits: a measured rest further than this from the static values is
// not trusted, and only an aircraft slower than restMaxKts is at rest
// (braking or turning, it pitches).
const (
	restMaxOffFt    = 3.0
	restMaxOffPitch = 3.0
	restMaxKts      = 1.0
)

// With its gear down the simulator draws an aircraft one of two ways: at
// exactly its rest pitch on compressed struts, at its rest height; at any
// other pitch, however little, on extended struts, a share higher and the
// nose up, never shown lower (measured live: a B738 at +0.05° 8.48 → 9.05
// ft, at +1° 9.75; an A320 12.25 → 12.85 with the gear held down and
// placed lower, 2026-10-14). The switch is in one frame: an aircraft
// popped up as the nose lifted at rotation and dropped as the nose wheel
// came down after landing (+0.5 to 0.65 ft, -0.5 to 0.8 ft), whatever
// height it was sent at.
//
// On extended struts, though, a frozen aircraft rests on its nose wheel
// alone, the main gear in the air (live 2026-10-20, GEAR IS ON GROUND:
// B738 at +1° 9.72 ft nose only; A320 at +0.05°, +0.1°, +0.2° and -0.1°
// 12.9 to 13.0 ft nose only; at the static pitch 12.25 ft on all three,
// whatever height was sent). So on the ground our aircraft are placed at
// exactly their static pitch, on compressed struts, never switching while
// they stand or taxi; the struts extend as the nose lifts at rotation and
// compress as it comes down after landing. MovingPitchDeg (once 1°, #676)
// is no longer added.
const MovingPitchDeg = 0.0

// movingPitch is the nose-down pitch (SimConnect: positive) an aircraft on
// the ground is given on top of its rest pitch: the same standing and
// moving, so it never switches struts.
func movingPitch(float64) float64 { return MovingPitchDeg }

// offRest keeps a pitch sent (SimConnect's convention) at least
// offRestDeg from the aircraft's rest pitches: at one it is drawn on
// compressed struts for that frame (a pitch passing through it in a
// rotation or a flare).
func offRest(pitch float64, rests ...float64) float64 {
	for _, r := range rests {
		if d := pitch - r; math.Abs(d) < offRestDeg {
			if d < 0 {
				return r - offRestDeg
			}
			return r + offRestDeg
		}
	}
	return pitch
}

// offRestDeg: a pitch this close to the rest pitch is moved off it (0.05°
// off was enough for the extended struts, live).
const offRestDeg = 0.05

// InjectorOption configures an Injector.
type InjectorOption func(*Injector)

// InjectorWithIDs sets the SimConnect ID bases: 20 definition IDs, 2 request
// IDs per aircraft (up to 96 aircraft and tugs) and 10 event IDs are used.
func InjectorWithIDs(definitionBase, requestBase, eventBase uint32) InjectorOption {
	return func(i *Injector) { i.defBase, i.reqBase, i.evtBase = definitionBase, requestBase, eventBase }
}

// NewInjector returns an Injector using client.
func NewInjector(client engine.Client, opts ...InjectorOption) *Injector {
	i := &Injector{
		client:    client,
		now:       Now,
		defBase:   DefaultInjectDefinitionBase,
		reqBase:   DefaultInjectRequestBase,
		evtBase:   DefaultInjectEventBase,
		objects:   map[uint32]*injected{},
		byRequest: map[uint32]uint32{},
		sent:      map[uint32]string{},
		rests:     map[string][2]float64{},
		mains:     map[string]float64{},
		struts:    map[int]float64{},
		reach:     map[int]float64{},
		gearStep:  map[string]int{},
	}
	_, i.simless = client.(*SimlessAI)
	for _, o := range opts {
		o(i)
	}
	return i
}

// track remembers which call a send ID belongs to, for exception reports.
func (i *Injector) track(call string, err error) error {
	if id, e := i.client.GetLastSentPacketID(); e == nil {
		noteSent(i.sent, id, call)
	}
	return err
}

func (i *Injector) register() error {
	if i.registered {
		return nil
	}
	c := i.client
	if err := i.track("define Initial Position", c.AddToDataDefinition(i.defBase+injDefPosition, "Initial Position", "", types.SIMCONNECT_DATATYPE_INITPOSITION, 0, 0)); err != nil {
		return err
	}
	for k, v := range []struct{ name, unit string }{{"GROUND ALTITUDE", "feet"}, {"STATIC CG TO GROUND", "feet"}, {"STATIC PITCH", "degrees"},
		{"PLANE ALTITUDE", "feet"}, {"PLANE PITCH DEGREES", "degrees"}, {"SIM ON GROUND", "bool"}, {"GROUND VELOCITY", "knots"},
		{"PLANE LATITUDE", "degrees"}, {"PLANE LONGITUDE", "degrees"}} {
		if err := i.track("define "+v.name, c.AddToDataDefinition(i.defBase+injDefGround, v.name, v.unit, types.SIMCONNECT_DATATYPE_FLOAT64, 0, uint32(k))); err != nil {
			return err
		}
	}
	if err := i.track("define GEAR HANDLE POSITION", c.AddToDataDefinition(i.defBase+injDefGear, "GEAR HANDLE POSITION", "bool", types.SIMCONNECT_DATATYPE_FLOAT64, 0, 0)); err != nil {
		return err
	}
	if err := i.track("define ROTATION VELOCITY BODY Y", c.AddToDataDefinition(i.defBase+injDefSteer, "ROTATION VELOCITY BODY Y", "radians per second", types.SIMCONNECT_DATATYPE_FLOAT64, 0, 0)); err != nil {
		return err
	}
	if err := i.track("define VELOCITY BODY Z", c.AddToDataDefinition(i.defBase+injDefWheels, "VELOCITY BODY Z", "meters per second", types.SIMCONNECT_DATATYPE_FLOAT64, 0, 0)); err != nil {
		return err
	}
	if err := i.track("define WAGON BACK LINK ORIENTATION", c.AddToDataDefinition(i.defBase+injDefTowbar, "WAGON BACK LINK ORIENTATION", "number", types.SIMCONNECT_DATATYPE_FLOAT64, 0, 0)); err != nil {
		return err
	}
	for k, name := range []string{"WAGON FRONT LINK ORIENTATION", "WAGON BACK LINK ORIENTATION"} {
		if err := i.track("define signals "+name, c.AddToDataDefinition(i.defBase+injDefSignals, name, "number", types.SIMCONNECT_DATATYPE_FLOAT64, 0, uint32(k))); err != nil {
			return err
		}
	}
	for k, v := range []struct{ name, unit string }{{"GROUND ALTITUDE", "feet"}, {"PLANE LATITUDE", "degrees"}, {"PLANE LONGITUDE", "degrees"}} {
		if err := i.track("define fast "+v.name, c.AddToDataDefinition(i.defBase+injDefGroundFast, v.name, v.unit, types.SIMCONNECT_DATATYPE_FLOAT64, 0, uint32(k))); err != nil {
			return err
		}
	}
	// Flap surfaces directly: MSFS AI objects ignore the flaps handle and
	// FLAPS_* events (#318).
	for k, v := range []string{"TRAILING EDGE FLAPS LEFT PERCENT", "TRAILING EDGE FLAPS RIGHT PERCENT", "LEADING EDGE FLAPS LEFT PERCENT", "LEADING EDGE FLAPS RIGHT PERCENT"} {
		if err := i.track("define "+v, c.AddToDataDefinition(i.defBase+injDefFlaps, v, "percent", types.SIMCONNECT_DATATYPE_FLOAT64, 0, uint32(k))); err != nil {
			return err
		}
	}
	for k, v := range []string{"SPOILERS HANDLE POSITION", "SPOILERS LEFT POSITION", "SPOILERS RIGHT POSITION"} {
		if err := i.track("define "+v, c.AddToDataDefinition(i.defBase+injDefSpoilers, v, "percent", types.SIMCONNECT_DATATYPE_FLOAT64, 0, uint32(k))); err != nil {
			return err
		}
	}
	// Engines one by one: an index the aircraft does not have is never set.
	for k := 1; k <= injMaxEngines; k++ {
		v := fmt.Sprintf("GENERAL ENG COMBUSTION:%d", k)
		if err := i.track("define "+v, c.AddToDataDefinition(i.defBase+injDefEngine1+uint32(k-1), v, "bool", types.SIMCONNECT_DATATYPE_FLOAT64, 0, 0)); err != nil {
			return err
		}
	}
	for k := 1; k <= injMaxEngines; k++ {
		v := fmt.Sprintf("GENERAL ENG THROTTLE LEVER POSITION:%d", k)
		if err := i.track("define "+v, c.AddToDataDefinition(i.defBase+injDefThrottle1+uint32(k-1), v, "percent", types.SIMCONNECT_DATATYPE_FLOAT64, 0, 0)); err != nil {
			return err
		}
	}
	for k, v := range []string{"GEAR HANDLE POSITION", "GEAR CENTER POSITION", "GEAR LEFT POSITION", "GEAR RIGHT POSITION"} {
		unit := "percent over 100"
		if k == 0 {
			unit = "bool"
		}
		if err := i.track("define "+v, c.AddToDataDefinition(i.defBase+injDefGearDown, v, unit, types.SIMCONNECT_DATATYPE_FLOAT64, 0, uint32(k))); err != nil {
			return err
		}
		if k <= 1 { // the handle and the nose gear
			if err := i.track("define "+v, c.AddToDataDefinition(i.defBase+injDefGearDownPartial, v, unit, types.SIMCONNECT_DATATYPE_FLOAT64, 0, uint32(k))); err != nil {
				return err
			}
		}
	}
	for k, name := range injectEventNames {
		if err := i.track("map "+name, c.MapClientEventToSimEvent(i.evtBase+uint32(k), name)); err != nil {
			return err
		}
	}
	i.registered = true
	return nil
}

func (i *Injector) event(obj uint32, evt int, on bool) error {
	data := uint32(0)
	if on {
		data = 1
	}
	return i.track(fmt.Sprintf("%s %d on object %d", injectEventNames[evt], data, obj),
		i.client.TransmitClientEvent(obj, i.evtBase+uint32(evt), data, types.SIMCONNECT_GROUP_PRIORITY_HIGHEST, types.SIMCONNECT_EVENT_FLAG_GROUPID_IS_PRIORITY))
}

// Takeover takes objectID away from MSFS AI: AI control is released (any
// waypoints stop), the aircraft is frozen where it is, and the ground height
// under it is requested every sim frame. Taking over a driven aircraft again
// does nothing.
func (i *Injector) Takeover(objectID uint32) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	o, err := i.watch(objectID)
	if err != nil || o.taken {
		return err
	}
	req := i.reqBase + 2*uint32(o.slot)
	if err := i.track(fmt.Sprintf("AIReleaseControl object %d", objectID), i.client.AIReleaseControl(objectID, req)); err != nil {
		return err
	}
	for _, e := range []int{injEvtFreezeLatLon, injEvtFreezeAlt, injEvtFreezeAtt} {
		if err := i.event(objectID, e, true); err != nil {
			return err
		}
	}
	o.taken = true
	return nil
}

// Watch starts requesting the ground height under objectID without taking
// it over, so a later Takeover can place the aircraft on its first frame
// (a moving aircraft taken over before the ground height arrives would stand
// still for a frame or two). Takeover watches by itself.
func (i *Injector) Watch(objectID uint32) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	_, err := i.watch(objectID)
	return err
}

func (i *Injector) watch(objectID uint32) (*injected, error) {
	if o, ok := i.objects[objectID]; ok {
		return o, nil
	}
	if err := i.register(); err != nil {
		return nil, err
	}
	slot := -1
	for k, used := range i.slots {
		if !used {
			slot = k
			break
		}
	}
	if slot < 0 {
		return nil, ErrInjectorFull
	}
	req := i.reqBase + 2*uint32(slot)
	if err := i.track(fmt.Sprintf("request ground height object %d", objectID),
		i.client.RequestDataOnSimObject(req+1, i.defBase+injDefGround, objectID, types.SIMCONNECT_PERIOD_SIM_FRAME, types.SIMCONNECT_DATA_REQUEST_FLAG_CHANGED, 0, 0, 0)); err != nil {
		return nil, err
	}
	o := &injected{id: objectID, slot: slot, sentGround: -1}
	i.slots[slot] = true
	i.objects[objectID] = o
	i.byRequest[req+1] = objectID
	return o, nil
}

// Driven reports whether objectID has been taken over and is driven by the
// injector.
func (i *Injector) Driven(objectID uint32) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	o, ok := i.objects[objectID]
	return ok && o.taken
}

// Place puts objectID at pose, on the ground. Call it at InjectHz. It
// returns ErrGroundUnknown until the first ground height has arrived.
func (i *Injector) Place(objectID uint32, pose GroundPose) error {
	return i.place(objectID, pose, false)
}

// PlaceMoving is Place with the ground speed passed on as the object's
// speed (whole knots), so vehicles animate their wheels while placed.
func (i *Injector) PlaceMoving(objectID uint32, pose GroundPose) error {
	return i.place(objectID, pose, true)
}

// PlaceRest puts objectID at pose standing on its gear for good (an
// arrival parked on its stand, not moved again): its static pitch and CG
// height, where the simulator settles it on all its wheels. Left on
// extended struts (Place, a degree off its rest pitch) the main gear hung
// in the air (live, B738s at 9.72 ft on the nose wheel alone; at the
// static pitch 8.40 ft on all three, whatever height was sent).
func (i *Injector) PlaceRest(objectID uint32, pose GroundPose) error {
	i.mu.Lock()
	o, ok := i.objects[objectID]
	if !ok || !o.taken {
		i.mu.Unlock()
		return ErrNotInjected
	}
	if !o.haveGround {
		i.mu.Unlock()
		return ErrGroundUnknown
	}
	// Not learnt as its kind's rest (settled): taken there, a pitch off
	// MovingPitchDeg would be recorded for the next of its kind.
	o.placed, o.placedAt = true, time.Time{}
	o.cgShown, o.cgShownAt, o.sentGround = o.cgFt, i.now(), 1
	p := types.SIMCONNECT_DATA_INITPOSITION{
		Latitude:  pose.Position.Lat,
		Longitude: pose.Position.Lon,
		Altitude:  i.groundShown(o, pose) + o.cgFt,
		Pitch:     o.staticPitch,
		Heading:   pose.Heading,
		OnGround:  1,
	}
	i.notePlaced(o, p, true)
	i.mu.Unlock()
	return i.client.SetDataOnSimObject(i.defBase+injDefPosition, objectID, types.SIMCONNECT_DATA_SET_FLAG_DEFAULT, 0, uint32(unsafe.Sizeof(p)), unsafe.Pointer(&p))
}

func (i *Injector) place(objectID uint32, pose GroundPose, moving bool) error {
	i.mu.Lock()
	o, ok := i.objects[objectID]
	if !ok || !o.taken {
		i.mu.Unlock()
		return ErrNotInjected
	}
	if !o.haveGround {
		i.mu.Unlock()
		return ErrGroundUnknown
	}
	cg, pitch := o.cgFt, o.staticPitch                // resting on its gear, not level
	if r, ok := i.rests[o.title]; ok && !o.haveRest { // not seen standing: as its kind rests
		cg, pitch = r[0], r[1]
	}
	if o.haveRest {
		cg, pitch = o.restFt, o.restPitch
	}
	if !moving { // an aircraft (vehicles are placed moving): exactly its static pitch, on all its wheels
		// Not tilted by the ground under its gear either: at any other
		// pitch or bank the simulator holds it on its extended struts, struts
		// above its static height, and drops it back in a frame wherever
		// the tilt comes out at none (live LKPR, B738 9.00 → 8.48 ft, A20N
		// 13.13 → 12.00 taxiing).
		pitch = o.staticPitch
		o.placedAt = i.now()
	}
	o.placed = true
	o.onGroundRun++
	// Rolling: the static CG height, the height the simulator itself puts a
	// moving aircraft with the on-ground flag at. Whether it holds the wheels
	// there or takes ours, the same height: nothing to pop (live, sent its
	// rest it switched between the two, ±0.3 to 0.6 ft). Standing: its rest
	// (the struts settled), blended in.
	if pose.GroundSpeedKts > restMaxKts {
		cg = o.cgFt
	}
	// Just off the air (a landing handed to the ground), the flag held off
	// until the wheels are blended down: set at once, the simulator snapped
	// them there (live, BAW1454 -0.8 ft in a frame).
	flag := types.DWORD(1)
	if o.sentGround == 0 && math.Abs(o.cgShown-cg) > groundFlagWithinFt {
		flag = 0
	}
	cg = i.smoothCG(o, cg, flag, pose.GroundSpeedKts <= restMaxKts)
	p := types.SIMCONNECT_DATA_INITPOSITION{
		Latitude:  pose.Position.Lat,
		Longitude: pose.Position.Lon,
		Altitude:  i.groundShown(o, pose) + cg,
		Pitch:     pitch,
		Heading:   pose.Heading,
		OnGround:  flag,
	}
	// The speed passed on, so the wheels turn (vehicles and aircraft alike);
	// 0 pushed back, or they spin forward (wheels.go).
	var vz float64
	var spinBack bool
	p.Airspeed, vz, spinBack = o.wheels.spin(pose.Position, pose.Heading, pose.GroundSpeedKts)
	// An aircraft's nose wheel steers into its turn (steer.go): from how it
	// moved.
	yaw, steer := 0.0, false
	if !moving {
		yaw, steer = o.nose.update(pose.Position, pose.Heading, pose.GroundSpeedKts, i.now())
	}
	i.traceJump(objectID, o, "ground", pose.Position, pose.Heading, pose.GroundSpeedKts)
	same := i.notePlaced(o, p, pose.GroundSpeedKts <= restMaxKts)
	i.mu.Unlock()
	// A vehicle stopped (frozen since Takeover): the same placement again
	// changes nothing, not sent; aircraft keep theirs (their standing
	// rate holds them at their rest).
	if moving && same && !steer && !spinBack {
		return nil
	}
	if steer {
		i.client.SetDataOnSimObject(i.defBase+injDefSteer, objectID, types.SIMCONNECT_DATA_SET_FLAG_DEFAULT, 0, 8, unsafe.Pointer(&yaw))
	}
	// Not tracked: at 60 Hz the send-ID map would grow without bound.
	err := i.client.SetDataOnSimObject(i.defBase+injDefPosition, objectID, types.SIMCONNECT_DATA_SET_FLAG_DEFAULT, 0, uint32(unsafe.Sizeof(p)), unsafe.Pointer(&p))
	if spinBack { // after the placement, which sets the speed from Airspeed
		i.client.SetDataOnSimObject(i.defBase+injDefWheels, objectID, types.SIMCONNECT_DATA_SET_FLAG_DEFAULT, 0, 8, unsafe.Pointer(&vz))
	}
	return err
}

// SetLights switches the lights of objectID to l, sending only the lights
// that change (all of them the first time).
func (i *Injector) SetLights(objectID uint32, l Lights) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	o, ok := i.objects[objectID]
	if !ok || !o.taken {
		return ErrNotInjected
	}
	cur, first := o.lights, !o.lightsSent
	for _, x := range []struct {
		evt       int
		want, has bool
	}{
		{injEvtNav, l.Nav, cur.Nav}, {injEvtBeacon, l.Beacon, cur.Beacon}, {injEvtStrobe, l.Strobe, cur.Strobe},
		{injEvtTaxi, l.Taxi, cur.Taxi}, {injEvtLanding, l.Landing, cur.Landing}, {injEvtLogo, l.Logo, cur.Logo},
		{injEvtWing, l.Wing, cur.Wing},
	} {
		if first || x.want != x.has {
			if err := i.event(objectID, x.evt, x.want); err != nil {
				return err
			}
		}
	}
	o.lights, o.lightsSent = l, true
	return nil
}

// Release unfreezes objectID and stops driving (or watching) it. The aircraft stays where
// it is; give it waypoints to hand it back to MSFS AI.
func (i *Injector) Release(objectID uint32) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	o, ok := i.objects[objectID]
	if !ok {
		return ErrNotInjected
	}
	req := i.reqBase + 2*uint32(o.slot)
	delete(i.objects, objectID)
	delete(i.byRequest, req+1)
	i.slots[o.slot] = false
	var first error
	keep := func(err error) {
		if first == nil {
			first = err
		}
	}
	keep(i.track(fmt.Sprintf("stop ground height object %d", objectID),
		i.client.RequestDataOnSimObject(req+1, i.groundDef(o), objectID, types.SIMCONNECT_PERIOD_NEVER, types.SIMCONNECT_DATA_REQUEST_FLAG_DEFAULT, 0, 0, 0)))
	for _, e := range []int{injEvtFreezeLatLon, injEvtFreezeAlt, injEvtFreezeAtt} {
		if !o.taken {
			break // only watched: nothing to unfreeze
		}
		keep(i.event(objectID, e, false))
	}
	return first
}

// Forget drops objectID without sending anything, for an aircraft that was
// removed from the sim.
func (i *Injector) Forget(objectID uint32) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if o, ok := i.objects[objectID]; ok {
		delete(i.byRequest, i.reqBase+2*uint32(o.slot)+1)
		i.slots[o.slot] = false
		delete(i.objects, objectID)
	}
}

// Handle consumes the injector's ground height data and reports exceptions
// caused by its calls as errors. It returns whether msg was the injector's.
func (i *Injector) Handle(msg engine.Message) (bool, error) {
	if msg.SIMCONNECT_RECV == nil {
		return false, nil
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	switch types.SIMCONNECT_RECV_ID(msg.DwID) {
	case types.SIMCONNECT_RECV_ID_SIMOBJECT_DATA:
		d := msg.AsSimObjectData()
		obj, ok := i.byRequest[uint32(d.DwRequestID)]
		if !ok {
			return false, nil
		}
		if uint32(d.DwObjectID) != obj {
			return true, nil // the slot's former aircraft, still answering (#91)
		}
		i.groundRates(i.now())
		if o := i.objects[obj]; o != nil && uint32(d.DwDefineID) == i.defBase+injDefGroundFast {
			// Moving: the ground alone; its static CG height and pitch kept
			// from the last full answer, nothing learnt (ground_rate.go).
			g := engine.CastDataAs[injectGroundFast](&d.DwData)
			at := airport.LatLon{Lat: g.Lat, Lon: g.Lon}
			ground := o.groundSample(at, g.GroundFt)
			o.groundFt = ground
			if math.Abs(g.GroundFt-ground) < groundSpikeFt {
				i.noteCellBias(o, at, g.GroundFt)
				i.ground.putBy(at, g.GroundFt, obj, i.now())
			}
			return true, nil
		}
		if o := i.objects[obj]; o != nil {
			g := engine.CastDataAs[injectGround](&d.DwData)
			at := airport.LatLon{Lat: g.Lat, Lon: g.Lon}
			ground := o.groundSample(at, g.GroundFt)
			o.groundFt, o.cgFt, o.staticPitch, o.haveGround = ground, g.CGFt, g.StaticPitch, true
			if math.Abs(g.GroundFt-ground) < groundSpikeFt {
				i.noteCellBias(o, at, g.GroundFt)
				i.ground.putBy(at, g.GroundFt, obj, i.now())
			}
			rest := g.PlaneFt - ground
			// Placed and left alone a while (standing, placed at the standing
			// rate): where the simulator settled it is its rest, not where it
			// was first seen (frozen at its static height as created); placed
			// there, it no longer sinks 0.3 ft as it stops nor rises as it
			// starts (live, RYR852 8.48 → 8.13 ft).
			// Only on the ground it was placed on: a new ground under it is the
			// scenery swapping detail, the aircraft where we put it; taken as
			// its rest, its height swapped between that and the static one
			// with each swap, and once in a frame (live, LOT1111 holding short:
			// 13.30 → 12.84 ft, the ground 1159.89 ↔ 1160.35).
			// Nor while ours still blends to its rest: what it shows then is
			// ours on its way, and taken as its rest it stopped there, the
			// simulator settling it at its own every few seconds (offline, a
			// B738 resting at 8.13 held at 8.41; live RYR314 at 8.06 against
			// 8.48, the simulator showing 8.48 for a frame every 5.6 s).
			settled := o.placed && !o.placedAt.IsZero() && i.now().Sub(o.placedAt) >= restSettleAfter &&
				!o.groundShownAt.IsZero() && math.Abs(ground-o.groundShownFt) <= restGroundAgreeFt &&
				(!o.haveRest || math.Abs(o.cgShown-o.restFt) <= groundFlagWithinFt)
			if (!o.placed || settled) && g.OnGround != 0 && g.GS < restMaxKts &&
				math.Abs(rest-g.CGFt) <= restMaxOffFt && math.Abs(g.PlanePitch-g.StaticPitch) <= restMaxOffPitch {
				// Placed by us on extended struts (MovingPitchDeg): its height, and
				// the pitch it rested at before.
				// Not seen standing before (an arrival): our offset taken off
				// (live, BAW1837 holding short 1.80° → 2.80°).
				pitch := g.PlanePitch
				switch {
				case o.placed && o.haveRest:
					pitch = o.restPitch
				case o.placed:
					pitch -= MovingPitchDeg
				}
				o.restFt, o.restPitch, o.haveRest = rest, pitch, true
				if o.title != "" {
					i.rests[o.title] = [2]float64{rest, pitch}
				}
			}
			// Touched down on its main gear, nose up, with our flag: the
			// simulator's own height there, the turn on the gear taken off,
			// for the next landing of its kind (mainsCG).
			if o.touchdown && o.title != "" && g.OnGround != 0 && -g.PlanePitch >= mainsMinPitchDeg {
				i.mains[o.title] = rest - o.mainArm*math.Sin(-g.PlanePitch*math.Pi/180)/0.3048
			}
			i.noteStruts(o, g, rest)
		}
		return true, nil
	case types.SIMCONNECT_RECV_ID_EXCEPTION:
		e := msg.AsException()
		call, ok := i.sent[uint32(e.DwSendID)]
		if !ok {
			return false, nil
		}
		var id uint32
		var step int
		if n, _ := fmt.Sscanf(call, holdGearCall+"%d step %d", &id, &step); n == 2 {
			o := i.objects[id]
			if o == nil || step != o.gearStep {
				return true, nil // said once: the frames sent before the first answer
			}
			o.gearStep, o.gearSends = step+1, 0
			if o.title != "" {
				i.gearStep[o.title] = step + 1
			}
			return true, fmt.Errorf("traffic: SimConnect exception %d on %s (parameter %d): its gear held down by %s", e.DwException, call, e.DwIndex, gearStepNames[step+1])
		}
		return true, fmt.Errorf("traffic: SimConnect exception %d on %s (parameter %d)", e.DwException, call, e.DwIndex)
	}
	return false, nil
}

// String shows the lights as NBSTLOW, a dot for each light that is off:
// nav, beacon, strobe, taxi, landing, logo, wing.
func (l Lights) String() string {
	b := []byte(".......")
	for i, on := range []bool{l.Nav, l.Beacon, l.Strobe, l.Taxi, l.Landing, l.Logo, l.Wing} {
		if on {
			b[i] = "NBSTLOW"[i]
		}
	}
	return string(b)
}

// PlaceAir puts objectID at an approach pose: in the air with the main
// wheels pose.HeightFt above the runway (pose.RunwayFt; unknown, above the
// ground under it), pitched nose up pose.PitchDeg, or on the ground from
// touchdown. Below AirBlendFt the height eases onto the ground under the
// aircraft, so the wheels meet the surface there. Call it at InjectHz.
func (i *Injector) PlaceAir(objectID uint32, pose ApproachPose) error {
	i.mu.Lock()
	o, ok := i.objects[objectID]
	if !ok || !o.taken {
		i.mu.Unlock()
		return ErrNotInjected
	}
	if !o.haveGround {
		i.mu.Unlock()
		return ErrGroundUnknown
	}
	onGround := types.DWORD(0)
	if pose.OnGround {
		onGround = 1
	}
	// A model that lands flat (strutsFlatFt) has its nose down with its
	// mains: nose up on the runway the simulator shows it on its extended
	// struts and drops it from them at its static pitch, whatever is sent.
	// The nose is let down over the last flatNoseFt of the flare, so it
	// meets the runway level; set down at touchdown instead, the pitch
	// snapped from the flare attitude in one write and the height stepped
	// with the turn on the main gear (#1606, TNCM 10, KLM685 B744: 5° and
	// 0.4 ft in a frame, still airborne).
	// With no simulator (simless) nothing shows it on its struts: every
	// model touches down on its main gear at the flare attitude and
	// derotates, whatever its struts as learnt (#1609, Vector, KLM685 B744
	// level at touchdown).
	if pose.Landing && !i.simless && i.landsFlat(o) {
		if pose.OnGround {
			pose.PitchDeg = 0
		} else if pose.PitchDeg > 0 {
			pose.PitchDeg *= math.Max(0, math.Min(1, pose.HeightFt/flatNoseFt))
		}
	}
	// On the runway the aircraft rests on its gear as Place puts it (its
	// rest height and pitch), the take-off or landing pitch on top; the
	// base fades out over the first restFadeFt in the air. Placed level
	// with the static height instead, the nose came up as the take-off
	// roll began (live, UAE375's B77W looked to pop a wheelie).
	// Never on the ground under us (an arrival): its rest on extended gear
	// is above the static CG height (#854, live B738: 9.54 against 8.48 ft;
	// placed at the static height the wheels sank a foot into the runway in
	// the last half-second, and the simulator popped it up at touchdown).
	cg, base := o.cgFt*(1+RestAboveStaticShare), o.staticPitch
	if r, ok := i.rests[o.title]; ok && !o.haveRest { // not seen standing: as its kind rests
		cg, base = r[0], r[1]
	}
	if o.haveRest {
		cg, base = o.restFt, o.restPitch
	}
	// On the runway (a take-off roll, a rollout): the static CG height, as
	// the simulator itself shows a rolling aircraft with the on-ground flag
	// (live, 7.00 against 7.05, 12.06 against 12.07). It holds the wheels
	// there until the nose lifts and then takes ours: the same height,
	// nothing to pop at rotation (sent the rest it popped 0.35 to 0.68 ft).
	// In the air the height blends up from it (smoothCG).
	// Landing: never below its height on its main gear, nose up (mainsCG),
	// not its rest standing on compressed struts.
	if pose.Landing {
		cg = math.Max(cg, i.mainsCG(o))
	}
	o.touchdown = false
	if !pose.OnGround || !pose.Landing || pose.PitchDeg <= 0 {
		o.touchPitch = 0
	}
	switch {
	case pose.OnGround && pose.Landing && pose.PitchDeg > 0:
		// Touched down, the nose still up: on its main gear at the height it
		// came down at, the flag at once; the simulator rests it there too.
		o.touchdown, o.mainArm = true, pose.MainGearBehindM
		// Never below its extended struts: with the flag, off its static
		// pitch, the simulator shows it there whatever is sent, and takes
		// ours the frame the nose is down. Sent its height on the main gear
		// as learnt below them, it dropped there (live LKPR 24 2026-11-09,
		// CSA1383 A320 12.87 → 12.44 ft, THY948 A321 at 135 kt).
		if s := i.strutsOf(o); s > 0 {
			cg = math.Max(cg, o.cgFt+s)
		}
		// The nose coming down: the height eased with it to where it is
		// placed the frame the nose is down (below: its static height, its
		// struts held up to their reach with the flag), so nothing steps
		// there (#1606: 0.5 ft for an A320, 0.9 for a B744 in one write).
		// The simulator shows it on its extended struts whatever is sent
		// until then, and takes ours that frame: the same height as before.
		if o.touchPitch <= 0 {
			o.touchPitch = pose.PitchDeg
		}
		if end := o.cgFt + i.strutsHeld(o); end < cg {
			cg = end + (cg-end)*math.Min(1, pose.PitchDeg/o.touchPitch)
		}
	case pose.OnGround:
		cg = o.cgFt
		// Landed, the nose wheel coming down with the flag set: at its static
		// pitch the simulator shows it at its own static height on compressed
		// struts at once, then took ours again while ours still blended down
		// from its height on the main gear (live LKPR 24 rollouts: QTR337
		// B789 16.85 → 17.64 ft at 142 kt, AFR473 12.25 → 12.85): ours is
		// its static height from that frame.
		// Its struts as the simulator showed them a frame ago, let down from
		// there (struts.go), when known.
		// Their reach learnt here too (snapped back to its static height
		// above it: live THY1627 A321, LOT452 E195).
		o.strutsDown = false
		if pose.Landing && o.sentGround == 1 && pose.PitchDeg <= 0 {
			o.cgShown = math.Min(o.cgShown, cg+i.strutsHeld(o))
			o.strutsDown = o.cgShown > cg+strutsSnappedFt
		}
		// Touching down, the flag not set yet: held off until the wheels are
		// blended down to it; set at once, the simulator snapped them there
		// (live, 9.00 → 8.48 ft in a frame).
		if o.sentGround == 0 && math.Abs(o.cgShown-cg) > groundFlagWithinFt {
			onGround = 0
		}
		if pose.Unpinned {
			onGround = 0 // a take-off roll: the height ours alone
			// Nearing rotation: its struts let out with the flag (struts.go).
			if r := i.strutsAhead(o, pose); r > 0 {
				onGround, cg = 1, cg+r
			}
		}
	}
	if pose.OnGround {
		o.onGroundRun++
	} else {
		o.onGroundRun = 0
	}
	w := 1.0
	if !pose.OnGround {
		w = math.Max(0, 1-math.Max(0, pose.HeightFt)/restFadeFt)
	}
	// On extended struts (MovingPitchDeg), faded with height like the rest
	// pitch (#854: on at the wheels and off the frame after, the nose jumped
	// about a degree at lift-off and touchdown), and with the nose up: gone
	// once pitched rollingFadeDeg up, so the flare keeps its full attitude
	// and the rotation lifts the nose from it smoothly. Never its rest pitch
	// on the way (offRest).
	rolling := w * movingPitch(pose.GroundSpeedKts) * math.Max(0, 1-math.Max(0, pose.PitchDeg)/rollingFadeDeg)
	above := i.smoothCG(o, o.cgFt+w*(cg-o.cgFt), onGround, false) + mainGearLift(pose)
	if i.liftsOff(o, pose, onGround, above) {
		onGround, o.sentGround = 0, 0
	}
	p := types.SIMCONNECT_DATA_INITPOSITION{
		Latitude:  pose.Position.Lat,
		Longitude: pose.Position.Lon,
		Altitude:  airAltitude(pose, i.groundUnder(o, pose.Position)) + above,
		Pitch:     offRest(w*base+rolling-pose.PitchDeg, base, o.staticPitch), // SimConnect: negative is nose up
		Bank:      -pose.BankDeg,                                              // assumed like the pitch (negative right wing down); check live
		Heading:   pose.Heading,
		OnGround:  onGround,
		Airspeed:  types.SIMCONNECT_DATA_INITPOSITION_AIRSPEED(pose.GroundSpeedKts),
	}
	if pose.OnGround && pose.PitchDeg <= 0 { // wheels down, nose down: on all its wheels (MovingPitchDeg)
		p.Pitch = o.staticPitch
	}
	// With no simulator the flag written is the one a host draws (#1605):
	// on the runway through the whole take-off roll and rotation, off from
	// the first write with the main wheels above it. MSFS gets the roll
	// without it (Unpinned, liftsOff) and keeps that: only the flag here
	// differs, the height and pitch are the same.
	if i.simless && takeoffWheelsDown(o, pose) {
		p.OnGround = 1
	}
	o.placed = true
	// Placed: no rest learnt from the samples of a roll (live, TVS495 on its
	// take-off roll learnt its own placements, 8.48 → 8.08 → 9.00 ft).
	o.placedAt = i.now()
	// Handed over from the ground placements (a take-off roll begun in the
	// line-up turn) with the nose wheel still steering: straight at once,
	// never left steering on the roll or in the air (steer.go).
	straighten := o.nose.handOff()
	o.wheels.end()
	i.traceJump(objectID, o, "air", pose.Position, pose.Heading, pose.GroundSpeedKts)
	i.notePlaced(o, p, pose.GroundSpeedKts <= restMaxKts || i.strutsWanted(o, pose) || pose.Landing && (pose.OnGround && pose.PitchDeg > 0 || !pose.OnGround && pose.HeightFt < AirBlendFt))
	i.mu.Unlock()
	if straighten {
		var zero float64
		i.client.SetDataOnSimObject(i.defBase+injDefSteer, objectID, types.SIMCONNECT_DATA_SET_FLAG_DEFAULT, 0, 8, unsafe.Pointer(&zero))
	}
	return i.client.SetDataOnSimObject(i.defBase+injDefPosition, objectID, types.SIMCONNECT_DATA_SET_FLAG_DEFAULT, 0, uint32(unsafe.Sizeof(p)), unsafe.Pointer(&p))
}

// FlownPose is an aircraft as it was flown (a recorded flight's sample,
// another sim's aircraft): where its reference point was and its attitude,
// for PlaceFlown.
type FlownPose struct {
	Position airport.LatLon
	// AltFt is the reference point's altitude (PLANE ALTITUDE, feet MSL);
	// CGFt the flown aircraft's static CG height above the ground (0
	// unknown): the placed aircraft keeps its own wheels on the ground.
	AltFt, CGFt float64
	// PitchDeg nose up and BankDeg right wing down positive; Heading true.
	PitchDeg, BankDeg, Heading float64
	OnGround                   bool
	GroundSpeedKts             float64
}

// PlaceFlown places objectID as an aircraft was flown (#963): its altitude
// moved by the difference of the two aircraft's static CG heights, so a
// ghost of another model rolls on its own wheels, its attitude as flown.
// No ground height is needed.
func (i *Injector) PlaceFlown(objectID uint32, pose FlownPose) error {
	i.mu.Lock()
	o, ok := i.objects[objectID]
	if !ok || !o.taken {
		i.mu.Unlock()
		return ErrNotInjected
	}
	alt := pose.AltFt
	if pose.CGFt > 0 && o.cgFt > 0 {
		alt += o.cgFt - pose.CGFt
	}
	onGround := types.DWORD(0)
	if pose.OnGround {
		onGround = 1
		o.onGroundRun++
	} else {
		o.onGroundRun = 0
	}
	p := types.SIMCONNECT_DATA_INITPOSITION{
		Latitude:  pose.Position.Lat,
		Longitude: pose.Position.Lon,
		Altitude:  alt,
		Pitch:     -pose.PitchDeg, // SimConnect: negative is nose up
		Bank:      -pose.BankDeg,  // as PlaceAir takes it
		Heading:   pose.Heading,
		OnGround:  onGround,
		Airspeed:  types.SIMCONNECT_DATA_INITPOSITION_AIRSPEED(math.Round(math.Max(0, pose.GroundSpeedKts))),
	}
	o.placed = true
	o.placedAt = i.now()
	i.traceJump(objectID, o, "flown", pose.Position, pose.Heading, pose.GroundSpeedKts)
	i.notePlaced(o, p, pose.GroundSpeedKts <= restMaxKts)
	i.mu.Unlock()
	return i.client.SetDataOnSimObject(i.defBase+injDefPosition, objectID, types.SIMCONNECT_DATA_SET_FLAG_DEFAULT, 0, uint32(unsafe.Sizeof(p)), unsafe.Pointer(&p))
}

// AirBlendFt: below this height an injected aircraft in the air eases from
// the runway's elevation onto the ground under it.
const AirBlendFt = 100.0

// restFadeFt: in the air the rest height and pitch of the ground fade out
// over this height (PlaceAir), so lift-off and touchdown do not jump.
const restFadeFt = 50.0

// CGBlendFtPerSecond: a change of the height an aircraft rests at (its
// rest learnt as it settled, the static CG height on the runway against
// its rest on the apron) blends in at most this fast, rather than in one
// frame (live, LKPR: 0.4 to 0.5 ft pops holding short, at lift-off and
// as a landing rolled out).
const CGBlendFtPerSecond = 1.0

// mainGearLift is how far (feet) the reference point rises as pose's nose
// comes up turning on the main gear (ApproachPose.MainGearBehindM).
func mainGearLift(pose ApproachPose) float64 {
	if pose.MainGearBehindM <= 0 || pose.PitchDeg <= 0 {
		return 0
	}
	return pose.MainGearBehindM * math.Sin(pose.PitchDeg*math.Pi/180) / 0.3048
}

// mainsCG is the CG height (feet) the simulator rests o at on its main gear,
// nose up, the turn on the gear taken off: as last seen for its kind
// (Handle), else RestAboveStaticShare above its static CG height. i.mu
// held.
func (i *Injector) mainsCG(o *injected) float64 {
	if m, ok := i.mains[o.title]; ok && o.title != "" {
		return m
	}
	return o.cgFt * (1 + RestAboveStaticShare)
}

// groundFlagWithinFt: at touchdown the on-ground flag is set once the
// wheels are this close to where the simulator puts them.
const groundFlagWithinFt = 0.03

// smoothCG is target as sent now, with the on-ground flag onGround:
// blended from the last value sent (within a second) at
// CGBlendFtPerSecond. It never takes the height the simulator showed:
// following that, ours and its switched back and forth (live, ±0.6 ft).
// i.mu held.
func (i *Injector) smoothCG(o *injected, target float64, onGround types.DWORD, standing bool) float64 {
	now := i.now()
	o.sentGround = 0
	if onGround != 0 {
		o.sentGround = 1
	}
	dt := now.Sub(o.cgShownAt).Seconds()
	if standing && !o.cgShownAt.IsZero() {
		// Standing, placed every few frames or after a pause: a blend step
		// of one frame's time each placement, never a snap (live, LOT1111
		// holding short: 13.30 → 12.84 ft in one).
		dt = math.Min(math.Max(0, dt), standStepMaxSec)
	}
	if o.cgShownAt.IsZero() || dt > time.Second.Seconds() {
		o.cgShown = target
	} else {
		step := CGBlendFtPerSecond * dt
		o.cgShown += math.Max(-step, math.Min(step, target-o.cgShown))
	}
	o.cgShownAt = now
	return o.cgShown
}

// RestAboveStaticShare: a model not seen resting yet (rests: an arrival
// of a kind no departure stood as) is placed this share of its static CG
// height above it near the ground (PlaceAir), at its static pitch
// (the sim shows it a little above: A320 0.60 over 12.25 ft, B738 1.06
// over 8.48, measured with the moving pitch of #676).
const RestAboveStaticShare = 0.085

// SetModel tells the injector the title of objectID (after Takeover), so
// how the model rests (rests) serves the next of its kind.
func (i *Injector) SetModel(objectID uint32, title string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if o, ok := i.objects[objectID]; ok {
		o.title = title
		if o.haveRest && title != "" { // seen standing before its title came
			i.rests[title] = [2]float64{o.restFt, o.restPitch}
		}
	}
}

// rollingFadeDeg: the rolling pitch (movingPitch) fades out as the nose
// comes up to this pitch, at rotation and in the flare.
const rollingFadeDeg = 3.0

// flatNoseFt: a model that lands flat has its nose let down from the flare
// attitude over the last this many feet above the runway (PlaceAir): about
// 2.5–3°/s at the flare's sink rate there (300–350 fpm), level at touchdown.
const flatNoseFt = 10.0

// airAltitude is the main wheels' altitude MSL for a pose over ground at
// groundFt: the runway's elevation plus the height (a steady glide path,
// whatever the terrain below), easing onto the ground below AirBlendFt.
func airAltitude(pose ApproachPose, groundFt float64) float64 {
	h := math.Max(pose.HeightFt, 0)
	if pose.RunwayFt == 0 || pose.OnGround {
		return groundFt + h
	}
	w := math.Min(1, h/AirBlendFt)
	return w*(pose.RunwayFt+h) + (1-w)*(groundFt+h)
}

// AirLiftFt is how far above a pose's wheel height (HeightFt) PlaceAir
// puts objectID's reference point in the air: its static CG height, plus
// the main gear's lift nose up (mainGearLift). False until its ground
// answer gave the CG height (PlaceAir writes nothing before). What a
// reported altitude (the reference point's) is above the wheels (#1682).
func (i *Injector) AirLiftFt(objectID uint32, pose ApproachPose) (float64, bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	o, ok := i.objects[objectID]
	if !ok || !o.haveGround {
		return 0, false
	}
	return o.cgFt + mainGearLift(pose), true
}

// GroundFt is the ground elevation under an injected object (feet MSL).
func (i *Injector) GroundFt(objectID uint32) (float64, bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if o, ok := i.objects[objectID]; ok && o.haveGround {
		return o.groundFt, true
	}
	return 0, false
}

// HoldGearDown puts objectID's gear down at once: the handle and the gear
// itself, no extension to watch. Placed in the air the first time, the
// simulator snaps the gear up; with the handle alone it then extends
// again over 4 s (live, KLM1700 at lift-off, 2026-10-03).
func (i *Injector) HoldGearDown(objectID uint32) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	o, ok := i.objects[objectID]
	if !ok || !o.taken {
		return ErrNotInjected
	}
	// A model refusing the main gears' positions (live, the FSLTL Phenom:
	// an exception every frame of the take-off roll) gets the handle and the
	// nose gear only; refusing those too (live, the passive Phenom: 1,850
	// exceptions in 31 s), the handle; refusing that, nothing.
	o.gearStep = max(o.gearStep, i.gearStep[o.title])
	g := [4]float64{1, 1, 1, 1}
	var def, size uint32
	switch o.gearStep {
	case 0:
		def, size = i.defBase+injDefGearDown, uint32(unsafe.Sizeof(g))
	case 1:
		def, size = i.defBase+injDefGearDownPartial, uint32(unsafe.Sizeof([2]float64{}))
	case 2:
		def, size = i.defBase+injDefGear, uint32(unsafe.Sizeof([1]float64{}))
	default:
		return nil
	}
	err := i.client.SetDataOnSimObject(def, objectID, types.SIMCONNECT_DATA_SET_FLAG_DEFAULT, 0, size, unsafe.Pointer(&g))
	if o.gearSends < gearTrackSends {
		o.gearSends++
		err = i.track(fmt.Sprintf("%s%d step %d", holdGearCall, objectID, o.gearStep), err)
	}
	return err
}

// holdGearCall names a tracked HoldGearDown write, the object ID and its
// step after it.
const holdGearCall = "hold gear down "

// gearStepNames: what holds the gear down at each step of HoldGearDown.
var gearStepNames = [...]string{"the handle and all its gear", "the handle and nose gear only", "the handle only", "nothing"}

// SetGear moves the gear handle of objectID; the sim animates the gear
// (about 4 s on an A320) even while the aircraft is frozen.
func (i *Injector) SetGear(objectID uint32, down bool) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if o, ok := i.objects[objectID]; !ok || !o.taken {
		return ErrNotInjected
	}
	g := [1]float64{0}
	if down {
		g[0] = 1
	}
	return i.track(fmt.Sprintf("gear handle object %d", objectID),
		i.client.SetDataOnSimObject(i.defBase+injDefGear, objectID, types.SIMCONNECT_DATA_SET_FLAG_DEFAULT, 0, uint32(unsafe.Sizeof(g)), unsafe.Pointer(&g)))
}

// SetEngines starts or stops engines 1 to n of objectID (at most
// injMaxEngines): combustion on or off (GENERAL ENG COMBUSTION, settable;
// off also sets the RPM to 0).
func (i *Injector) SetEngines(objectID uint32, n int, on bool) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if o, ok := i.objects[objectID]; !ok || !o.taken {
		return ErrNotInjected
	}
	v := [1]float64{0}
	if on {
		v[0] = 1
	}
	for k := 0; k < min(n, injMaxEngines); k++ {
		if err := i.track(fmt.Sprintf("engine %d object %d", k+1, objectID),
			i.client.SetDataOnSimObject(i.defBase+injDefEngine1+uint32(k), objectID, types.SIMCONNECT_DATA_SET_FLAG_DEFAULT, 0, uint32(unsafe.Sizeof(v)), unsafe.Pointer(&v))); err != nil {
			return err
		}
	}
	return nil
}

// SetThrottle sets the throttle of engines 1 to n of objectID (at most
// injMaxEngines) to percent: an injected aircraft's engines follow it
// (live, a B738 from N1 30 to 78 % in 12 s at 90 %), heard as they spool;
// left alone they idle, a take-off at idle sound.
func (i *Injector) SetThrottle(objectID uint32, n int, percent float64) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if o, ok := i.objects[objectID]; !ok || !o.taken {
		return ErrNotInjected
	}
	v := [1]float64{percent}
	for k := 0; k < min(n, injMaxEngines); k++ {
		if err := i.track(fmt.Sprintf("throttle %d object %d", k+1, objectID),
			i.client.SetDataOnSimObject(i.defBase+injDefThrottle1+uint32(k), objectID, types.SIMCONNECT_DATA_SET_FLAG_DEFAULT, 0, uint32(unsafe.Sizeof(v)), unsafe.Pointer(&v))); err != nil {
			return err
		}
	}
	return nil
}

// SetFlaps sets the flap surfaces of objectID to percent (0 up, 100 full);
// the surfaces move at once, so ramp percent over time for a visible
// extension or retraction.
func (i *Injector) SetFlaps(objectID uint32, percent float64) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if o, ok := i.objects[objectID]; !ok || !o.taken {
		return ErrNotInjected
	}
	s := [4]float64{percent, percent, percent, percent}
	// Not tracked: callers ramp it every frame.
	return i.client.SetDataOnSimObject(i.defBase+injDefFlaps, objectID, types.SIMCONNECT_DATA_SET_FLAG_DEFAULT, 0, uint32(unsafe.Sizeof(s)), unsafe.Pointer(&s))
}

// SetSpoilers sets the spoiler handle and surfaces of objectID to percent
// (100 ground spoilers fully out); ramp it for a visible movement.
func (i *Injector) SetSpoilers(objectID uint32, percent float64) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if o, ok := i.objects[objectID]; !ok || !o.taken {
		return ErrNotInjected
	}
	s := [3]float64{percent, percent, percent}
	return i.client.SetDataOnSimObject(i.defBase+injDefSpoilers, objectID, types.SIMCONNECT_DATA_SET_FLAG_DEFAULT, 0, uint32(unsafe.Sizeof(s)), unsafe.Pointer(&s))
}

// Throttle of an injected aircraft by phase (SetThrottle): take-off
// thrust on the roll until MSFS AI flies it, approach power on the final,
// idle from the flare.
const (
	TakeoffThrottlePct  = 90.0
	ApproachThrottlePct = 45.0
)

// restSettleAfter: an aircraft on the ground not placed for this long (its
// standing rate) has been settled by the simulator: its rest is learnt
// again from what it shows.
const restSettleAfter = 250 * time.Millisecond

// restGroundAgreeFt: a rest is learnt only while the ground sampled under
// the aircraft is within this of the ground it was placed on (groundShown).
const restGroundAgreeFt = 0.02
