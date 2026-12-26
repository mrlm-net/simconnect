package jetway

import (
	"fmt"
	"math"
	"slices"
	"sync"
	"time"
	"unsafe"

	"github.com/mrlm-net/simconnect/pkg/engine"
	"github.com/mrlm-net/simconnect/pkg/types"
)

// Own is the jetway backend that drives our own bridges (#572): one
// SimObject per gate (OwnOptions.Title), created at its rotunda as the
// airport is prepared, its parts posed every frame through simulation
// variables its model animates on (BridgeVars). No helpers, gate
// reservations or every-other-gate limit, and it holds its pose when the
// camera looks away (the simulator's own bridges do not, #1528). The
// scenery's own bridges are removed by a scenery package of the airport
// (an exclusion), not by this backend.
type Own struct {
	client OwnClient
	opts   OwnOptions

	mu      sync.Mutex
	gates   map[string]map[int]*ownGate // by ICAO, stand
	byReq   map[uint32]*ownGate
	nextReq uint32
	defined bool
	last    time.Time
}

// OwnClient is what Own needs of the simulator connection.
type OwnClient interface {
	AICreateSimulatedObject(title string, initPos types.SIMCONNECT_DATA_INITPOSITION, requestID uint32) error
	AIRemoveObject(objectID uint32, requestID uint32) error
	AddToDataDefinition(definitionID uint32, datumName string, unitsName string, datumType types.SIMCONNECT_DATATYPE, epsilon float32, datumID uint32) error
	SetDataOnSimObject(definitionID uint32, objectID uint32, flags types.SIMCONNECT_DATA_SET_FLAG, arrayCount uint32, cbUnitSize uint32, data unsafe.Pointer) error
}

// OwnGate is one bridge of an airport: the stand it serves, its rotunda
// (where its SimObject stands: latitude, longitude, degrees) and its rest
// pose's heading; Rig zero is DefaultRig.
type OwnGate struct {
	Stand     int     `json:"stand"`
	Label     string  `json:"label,omitempty"`
	Lat       float64 `json:"lat"`
	Lon       float64 `json:"lon"`
	ParkedYaw float64 `json:"parkedYaw"`
	Rig       Rig     `json:"rig,omitempty"`
}

// OwnDoor is where an aircraft's jetway door is: its sill (latitude,
// longitude, metres above the ground) and the aircraft's heading; Right
// for a door on its right side (the cab then faces the other way).
type OwnDoor struct {
	Lat, Lon, HeightM float64
	HeadingDeg        float64
	Right             bool
}

// BridgeVars are the simulation variables a bridge's model animates on,
// each 0 to 100 over its part's range (unit "number"): the tunnel's
// extension (0 retracted, 100 the rig's MaxExtendM), the cab's turn (0
// -CabYawMaxDeg, 50 straight, 100 +CabYawMaxDeg) and the floor (0
// FloorMinM, 100 FloorMaxM). The tunnel's heading is the object's own.
// Defaults (DefaultBridgeVars) are those the November 2026 test model
// animated on live: settable on our own SimObject, and held after a camera
// turn.
type BridgeVars struct {
	Extend, Cab, Floor string
}

// DefaultBridgeVars are the variables of our bridge model.
func DefaultBridgeVars() BridgeVars {
	return BridgeVars{Extend: "WAGON FRONT LINK ORIENTATION", Cab: "WAGON BACK LINK ORIENTATION", Floor: "PLANE TOUCHDOWN BANK DEGREES"}
}

// OwnOptions configure Own.
type OwnOptions struct {
	// Title is the bridge SimObject's container title.
	Title string
	// Gates are icao's bridges (nil, or none: the airport has none of ours).
	Gates func(icao string) []OwnGate
	// DoorAt is the jetway door of our aircraft parked on icao's stand,
	// false when not known.
	DoorAt func(icao string, stand int, model string) (OwnDoor, bool)
	// Vars: zero is DefaultBridgeVars.
	Vars BridgeVars
	// RequestBase is the first of the request IDs the backend uses (1000);
	// DefineID its data definition.
	RequestBase uint32
	DefineID    uint32
	// Log, when set, is told what the backend does.
	Log func(format string, args ...any)
}

// ownGate is one bridge and what it is doing.
type ownGate struct {
	icao   string
	g      OwnGate
	rig    Rig
	req    uint32
	object uint32
	pose   BridgePose
	home   BridgePose
	move   *BridgeMove
	door   Door
	status Status
	err    string
	// since: when status last changed.
	since time.Time
	// written: the pose last written to the object (nothing new: nothing
	// sent).
	written BridgePose
	sent    bool
}

// NewOwn makes the backend.
func NewOwn(client OwnClient, opts OwnOptions) *Own {
	if opts.Vars == (BridgeVars{}) {
		opts.Vars = DefaultBridgeVars()
	}
	if opts.Title == "" {
		opts.Title = "MyCrew Jetway"
	}
	return &Own{client: client, opts: opts, gates: map[string]map[int]*ownGate{}, byReq: map[uint32]*ownGate{}}
}

func (o *Own) logf(format string, args ...any) {
	if o.opts.Log != nil {
		o.opts.Log(format, args...)
	}
}

func (o *Own) req() uint32 {
	o.nextReq = (o.nextReq + 1) % 1000
	return o.opts.RequestBase + o.nextReq
}

// Available reports whether the backend has what it needs.
func (o *Own) Available() (bool, string) {
	if o.client == nil {
		return false, "no simulator connection"
	}
	if o.opts.Gates == nil || o.opts.DoorAt == nil {
		return false, "no bridge data or door positions"
	}
	return true, ""
}

// Prepare creates icao's bridges at rest.
func (o *Own) Prepare(icao string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.gates[icao] != nil {
		return nil
	}
	if o.opts.Gates == nil {
		return nil
	}
	m := map[int]*ownGate{}
	o.gates[icao] = m
	for _, g := range o.opts.Gates(icao) {
		rig := g.Rig.orDefault()
		home := BridgePose{Yaw: g.ParkedYaw, FloorM: rig.FloorRestM}
		gate := &ownGate{icao: icao, g: g, rig: rig, pose: home, home: home, status: StatusNone}
		gate.req = o.req()
		if err := o.client.AICreateSimulatedObject(o.opts.Title, types.SIMCONNECT_DATA_INITPOSITION{
			Latitude: g.Lat, Longitude: g.Lon, Heading: g.ParkedYaw, OnGround: 1,
		}, gate.req); err != nil {
			o.logf("jetway %s stand %d: bridge not created: %v", icao, g.Stand, err)
			continue
		}
		m[g.Stand] = gate
		o.byReq[gate.req] = gate
	}
	o.logf("jetway %s: %d bridges of our own", icao, len(m))
	return nil
}

// Release removes icao's bridges.
func (o *Own) Release(icao string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, g := range o.gates[icao] {
		delete(o.byReq, g.req)
		if g.object != 0 {
			o.client.AIRemoveObject(g.object, o.req())
		}
	}
	delete(o.gates, icao)
	return nil
}

// local is ll east and north of gate g's rotunda, metres.
func (g *ownGate) local(lat, lon float64) (e, n float64) {
	const r = 6371008.8
	n = (lat - g.g.Lat) * math.Pi / 180 * r
	e = (lon - g.g.Lon) * math.Pi / 180 * r * math.Cos(g.g.Lat*math.Pi/180)
	return e, n
}

// Dock brings stand's bridge to the door of the aircraft parked there.
func (o *Own) Dock(icao string, stand int, model string) error {
	o.mu.Lock()
	g := o.gates[icao][stand]
	o.mu.Unlock()
	if g == nil {
		return fmt.Errorf("jetway %s stand %d: no bridge of ours", icao, stand)
	}
	door, ok := o.opts.DoorAt(icao, stand, model)
	if !ok {
		return fmt.Errorf("jetway %s stand %d: %s's door not known", icao, stand, model)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	e, n := g.local(door.Lat, door.Lon)
	facing := door.HeadingDeg + 90
	if door.Right {
		facing = door.HeadingDeg - 90
	}
	d := Door{E: e, N: n, HeightM: door.HeightM, FacingDeg: math.Mod(facing+360, 360)}
	mv, err := g.rig.DockMove(g.pose, d)
	if err != nil {
		g.status, g.err, g.since = StatusFailed, err.Error(), o.last
		o.logf("jetway %s stand %d: %v", icao, stand, err)
		return err
	}
	g.move, g.door, g.status, g.err, g.since = mv, d, StatusDocking, "", o.last
	o.logf("jetway %s stand %d: docking to %s, %.0f s", icao, stand, model, mv.Duration())
	return nil
}

// Undock sends stand's bridge home.
func (o *Own) Undock(icao string, stand int) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	g := o.gates[icao][stand]
	if g == nil || g.status == StatusNone || g.status == StatusFailed {
		return nil
	}
	g.move, g.status, g.since = g.rig.HomeMove(g.pose, g.door, g.home), StatusUndocking, o.last
	o.logf("jetway %s stand %d: undocking, %.0f s", icao, stand, g.move.Duration())
	return nil
}

// Status is stand's bridge now: StatusNone at rest (or none).
func (o *Own) Status(icao string, stand int) Status {
	o.mu.Lock()
	defer o.mu.Unlock()
	if g := o.gates[icao][stand]; g != nil {
		return g.status
	}
	return StatusNone
}

// Pose is stand's bridge's pose now; false none.
func (o *Own) Pose(icao string, stand int) (BridgePose, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if g := o.gates[icao][stand]; g != nil {
		return g.pose, true
	}
	return BridgePose{}, false
}

// Handle takes the bridges' created objects.
func (o *Own) Handle(msg engine.Message) bool {
	if msg.SIMCONNECT_RECV == nil || types.SIMCONNECT_RECV_ID(msg.DwID) != types.SIMCONNECT_RECV_ID_ASSIGNED_OBJECT_ID {
		return false
	}
	m := msg.AsAssignedObjectID()
	o.mu.Lock()
	defer o.mu.Unlock()
	g, ok := o.byReq[uint32(m.DwRequestID)]
	if !ok {
		return false
	}
	delete(o.byReq, g.req)
	g.object, g.sent = uint32(m.DwObjectID), false
	return true
}

// ownPoseData is what is written to a bridge every change: its heading,
// then its three parts, 0 to 100.
type ownPoseData struct {
	Heading, Extend, Cab, Floor float64
}

// Update moves the bridges on and writes their poses.
func (o *Own) Update(now time.Time) {
	o.mu.Lock()
	defer o.mu.Unlock()
	dt := 0.0
	if !o.last.IsZero() {
		dt = math.Min(now.Sub(o.last).Seconds(), 0.5)
	}
	o.last = now
	if !o.defined {
		for _, v := range []struct{ name, unit string }{{"PLANE HEADING DEGREES TRUE", "degrees"}, {o.opts.Vars.Extend, "number"}, {o.opts.Vars.Cab, "number"}, {o.opts.Vars.Floor, "number"}} {
			o.client.AddToDataDefinition(o.opts.DefineID, v.name, v.unit, types.SIMCONNECT_DATATYPE_FLOAT64, 0, 0xFFFFFFFF)
		}
		o.defined = true
	}
	for _, m := range o.gates {
		for _, g := range m {
			if g.move != nil {
				p, done := g.move.Step(dt)
				g.pose = p
				if done {
					g.move = nil
					g.since = now
					if g.status == StatusDocking {
						g.status = StatusDocked
					} else if g.status == StatusUndocking {
						g.status = StatusNone
					}
				}
			}
			if g.object == 0 || g.sent && g.written == g.pose {
				continue
			}
			d := g.rig.data(g.pose)
			o.client.SetDataOnSimObject(o.opts.DefineID, g.object, 0, 0, uint32(unsafe.Sizeof(d)), unsafe.Pointer(&d))
			g.written, g.sent = g.pose, true
		}
	}
}

// data is pose p as its model's variables.
func (r Rig) data(p BridgePose) ownPoseData {
	clamp := func(x float64) float64 { return math.Max(0, math.Min(100, x)) }
	return ownPoseData{
		Heading: math.Mod(p.Yaw+360, 360),
		Extend:  clamp(p.Extend / r.MaxExtendM * 100),
		Cab:     clamp(50 + p.CabYaw/r.CabYawMaxDeg*50),
		Floor:   clamp((p.FloorM - r.FloorMinM) / (r.FloorMaxM - r.FloorMinM) * 100),
	}
}

var _ Service = (*Own)(nil)

// HasJetway reports whether icao's stand has a bridge of ours.
func (o *Own) HasJetway(icao string, stand int) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.gates[icao][stand] != nil
}

// Jetways are icao's stands with a bridge of ours, in order.
func (o *Own) Jetways(icao string) []int {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make([]int, 0, len(o.gates[icao]))
	for s := range o.gates[icao] {
		out = append(out, s)
	}
	slices.Sort(out)
	return out
}

// Since is when stand's bridge last changed status (zero: never).
func (o *Own) Since(icao string, stand int) time.Time {
	o.mu.Lock()
	defer o.mu.Unlock()
	if g := o.gates[icao][stand]; g != nil {
		return g.since
	}
	return time.Time{}
}
