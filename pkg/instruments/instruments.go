//go:build windows
// +build windows

// Package instruments is a live feed of the user aircraft's instruments
// for custom cockpit panels: attitude, altimetry, nav and autopilot, and
// engine gauges, in four groups at their own rates. Each group is one data
// definition and one request, shared by every subscriber and asked for
// only while it has one. A pkg/systems profile can replace a field's
// SimVar, mark it absent, or add a model's own values.
package instruments

import (
	"bytes"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"unsafe"

	"github.com/mrlm-net/simconnect/pkg/engine"
	"github.com/mrlm-net/simconnect/pkg/systems"
	"github.com/mrlm-net/simconnect/pkg/types"
)

// Client is what a Feed needs of a connection.
type Client interface {
	AddToDataDefinition(definitionID uint32, datumName string, unitsName string, datumType types.SIMCONNECT_DATATYPE, epsilon float32, datumID uint32) error
	ClearDataDefinition(definitionID uint32) error
	RequestDataOnSimObject(requestID uint32, definitionID uint32, objectID uint32, period types.SIMCONNECT_PERIOD, flags types.SIMCONNECT_DATA_REQUEST_FLAG, origin uint32, interval uint32, limit uint32) error
}

// Group is a set of instrument groups (Subscribe), or one (Frame.Group).
type Group uint8

const (
	Attitude  Group = 1 << iota // attitude, heading, airspeed, VSI, turn coordinator
	Altimetry                   // altimeter, true airspeed, ground speed, outside air, wind
	Nav                         // autopilot selections and modes, NAV 1, GPS, COM 1, transponder
	Engine                      // engine gauges, fuel, suction, electrics, warnings

	AllGroups = Attitude | Altimetry | Nav | Engine
)

const groupCount = 4

var groupNames = [groupCount]string{"attitude", "altimetry", "nav", "engine"}

func (g Group) String() string {
	var names []string
	for i := range groupCount {
		if g&(1<<i) != 0 {
			names = append(names, groupNames[i])
		}
	}
	return strings.Join(names, "|")
}

// DefaultBase is the first data definition and request ID a Feed takes:
// a definition and a request per group (IDs of each kind).
const DefaultBase uint32 = 0x8000

// IDs is how many definition and request IDs a Feed takes from its base.
const IDs = groupCount

// Rates are how often each group is sent, in sim frames: a frame every
// this many (0: the default). SimConnect counts frames, not time; at 60
// fps the defaults are Attitude 2 (30 Hz, interval 1), Altimetry 4 (15 Hz,
// interval 3), Nav 10 (6 Hz, interval 9), Engine 20 (3 Hz, interval 19).
type Rates struct {
	Attitude, Altimetry, Nav, Engine uint32
}

// Options set up a Feed; the zero value is the defaults.
type Options struct {
	// Base is the first definition and request ID (DefaultBase when 0).
	Base uint32
	// Every: each group's rate.
	Every Rates
	// Profile is the aircraft's systems profile (systems.For); only its
	// "inst." values are used. Zero: the default SimVars.
	Profile systems.Profile
}

// AttitudeData is the Attitude group.
type AttitudeData struct {
	Pitch, Bank      float64 // attitude indicator, degrees, signs as SimConnect gives them
	HeadingIndicator float64 // directional gyro, degrees
	HeadingMagnetic  float64 // degrees
	IAS              float64 // knots
	VerticalSpeed    float64 // feet per minute
	TurnRate         float64 // degrees per second
	Ball             float64 // turn coordinator ball, -127…127
	RPM              float64 // engine 1
}

// AltimetryData is the Altimetry group.
type AltimetryData struct {
	AltitudeFt        float64 // indicated
	BaroInHg, BaroHPa float64 // altimeter setting (Kohlsman)
	TAS, GroundSpeed  float64 // knots
	OATC              float64 // outside air, °C
	WindDirection     float64 // degrees, from
	WindKt            float64
}

// NavData is the Nav group.
type NavData struct {
	HeadingBug  float64 // degrees
	AltitudeSel float64 // feet
	VSSel       float64 // feet per minute
	// NAV 1: OBS degrees; CDI and GSI needles as SimConnect gives them
	// (−127…127, −119…119); ToFrom 0 off, 1 to, 2 from; DME nautical miles.
	OBS, CDI, GSI         float64
	ToFrom                int
	HasNav, HasGS, HasDME bool
	DME                   float64
	NavFreq, ComFreq      float64 // NAV 1 and COM 1 active, MHz
	Squawk                int     // 7000
	GPSDrivesNav1         bool
	// The GPS's active waypoint: desired track degrees, cross-track error
	// and distance nautical miles.
	ActiveWaypoint             bool
	NextWaypoint               string
	DesiredTrack, CrossTrack   float64
	WaypointDistance           float64
	APMaster, APHeading, APNav bool
	APApproach, APAltitude     bool
	APVS                       bool
}

// EngineGauges are one engine's.
type EngineGauges struct {
	RPM, FuelFlowGPH, OilTempF, OilPressPSI, EGTF float64
}

// EngineData is the Engine group.
type EngineData struct {
	Engines                   [MaxEngines]EngineGauges
	Count                     int
	FuelLeftGal, FuelRightGal float64
	SuctionInHg               float64
	BusVolts, BatteryAmps     float64
	StallWarning              bool
	OverspeedWarning          bool
}

// Frame is one group's data as sent: T, the group, its struct filled, and
// the profile's extra values of the group by name. Avail has the fields
// that are there: a field marked absent by the profile, or behind an
// availability var reading 0 (NAV HAS NAV:1, NAV HAS GLIDE SLOPE:1, NAV
// HAS DME:1, GPS IS ACTIVE WAY POINT, NUMBER OF ENGINES), is not, and reads
// 0. Only the fields of Group are ever in it.
type Frame struct {
	T         float64 // SIMULATION TIME, seconds
	Group     Group
	Avail     Fields
	Attitude  AttitudeData
	Altimetry AltimetryData
	Nav       NavData
	Engine    EngineData
	Values    map[string]float64
}

// Has reports whether f is there in fr.
func (fr Frame) Has(f Field) bool { return fr.Avail.Has(f) }

// slot is one datum of a group's definition.
type slot struct {
	f     Field  // a field, or noGate for an extra
	extra string // an extra's name
	name  string
	unit  string
	scale float64
	str   bool
	off   int
}

// group is one group's definition and request.
type group struct {
	idx      int
	period   types.SIMCONNECT_PERIOD
	flags    types.SIMCONNECT_DATA_REQUEST_FLAG
	interval uint32
	slots    []slot // SIMULATION TIME first, then floats, then strings
	size     int
	present  Fields // the fields defined
	subs     int
	defined  bool // on this connection, as slots are
	added    bool // defined on this connection at all (cleared before again)
	asked    bool // requested (not NEVER)
}

// strSize is a string datum's size (SIMCONNECT_DATATYPE_STRING32).
const strSize = 32

// Feed is the live instrument feed of the user aircraft. Feed it every
// message (Handle); it never reads the connection itself.
type Feed struct {
	client Client
	base   uint32

	reqMu sync.Mutex // orders the client calls of Subscribe, cancel, Reset, SetProfile
	mu    sync.Mutex
	g     [groupCount]*group
	subs  map[int]*sub
	next  int
}

type sub struct {
	groups Group
	fn     func(Frame)
}

// New returns a Feed on client.
func New(client Client, o Options) *Feed {
	if o.Base == 0 {
		o.Base = DefaultBase
	}
	every := [groupCount]uint32{o.Every.Attitude, o.Every.Altimetry, o.Every.Nav, o.Every.Engine}
	defaults := [groupCount]uint32{2, 4, 10, 20}
	flags := [groupCount]types.SIMCONNECT_DATA_REQUEST_FLAG{
		types.SIMCONNECT_DATA_REQUEST_FLAG_DEFAULT, types.SIMCONNECT_DATA_REQUEST_FLAG_DEFAULT,
		types.SIMCONNECT_DATA_REQUEST_FLAG_CHANGED, types.SIMCONNECT_DATA_REQUEST_FLAG_CHANGED,
	}
	f := &Feed{client: client, base: o.Base, subs: map[int]*sub{}}
	for i := range groupCount {
		e := every[i]
		if e == 0 {
			e = defaults[i]
		}
		f.g[i] = &group{idx: i, period: types.SIMCONNECT_PERIOD_SIM_FRAME, flags: flags[i], interval: e - 1}
	}
	f.layout(o.Profile)
	return f
}

// layout sets each group's slots from p; f.mu held (or not shared yet).
func (f *Feed) layout(p systems.Profile) {
	for i, g := range f.g {
		grp := Group(1 << i)
		g.slots = []slot{{f: noGate, name: "SIMULATION TIME", unit: "seconds"}}
		g.present = Fields{}
		var strs []slot
		for k := range fieldCount {
			d := fields[k]
			if d.group != grp {
				continue
			}
			s := slot{f: Field(k), name: d.name, unit: d.unit, str: d.str}
			if v, ok := p.Values[systems.InstrumentPrefix+d.key]; ok {
				if len(v.Vars) == 0 {
					continue // absent on this model
				}
				s.name, s.scale = v.Vars[0], v.Scale
				if v.Unit != "" && !d.str {
					s.unit = v.Unit
				}
			}
			g.present.set(Field(k))
			if s.str {
				strs = append(strs, s)
			} else {
				g.slots = append(g.slots, s)
			}
		}
		prefix := systems.InstrumentPrefix + groupNames[i] + "."
		var extras []string
		for k := range p.Values {
			if strings.HasPrefix(k, prefix) && len(p.Values[k].Vars) > 0 {
				extras = append(extras, k)
			}
		}
		sort.Strings(extras)
		for _, k := range extras {
			v := p.Values[k]
			unit := v.Unit
			if unit == "" {
				unit = "number"
			}
			g.slots = append(g.slots, slot{f: noGate, extra: strings.TrimPrefix(k, prefix), name: v.Vars[0], unit: unit, scale: v.Scale})
		}
		g.slots = append(g.slots, strs...)
		off := 0
		for j := range g.slots {
			g.slots[j].off = off
			if g.slots[j].str {
				off += strSize
			} else {
				off += 8
			}
		}
		g.size = off
	}
}

// Subscribe calls fn with each frame of the groups asked (a set: Attitude|
// Nav); the function returned ends it. A group is asked of the simulator
// while it has a subscriber; a new subscriber asks it again, so a group
// sent on change (Nav, Engine) gives its state now too.
//
// fn runs on the goroutine calling Handle (the dispatch loop): copy the
// frame and hand it off, never block. It may Subscribe or cancel.
func (f *Feed) Subscribe(groups Group, fn func(Frame)) (cancel func()) {
	groups &= AllGroups
	f.mu.Lock()
	f.next++
	id := f.next
	f.subs[id] = &sub{groups: groups, fn: fn}
	for i, g := range f.g {
		if groups&(1<<i) != 0 {
			g.subs++
		}
	}
	f.mu.Unlock()
	f.settle(groups, true)
	var once sync.Once
	return func() {
		once.Do(func() {
			f.mu.Lock()
			delete(f.subs, id)
			for i, g := range f.g {
				if groups&(1<<i) != 0 {
					g.subs--
				}
			}
			f.mu.Unlock()
			f.settle(groups, false)
		})
	}
}

// settle asks for each of groups as wanted now: requested (again, with
// again) while it has subscribers, PERIOD_NEVER once it has none.
func (f *Feed) settle(groups Group, again bool) error {
	f.reqMu.Lock()
	defer f.reqMu.Unlock()
	var first error
	for i := range groupCount {
		if groups&(1<<i) == 0 {
			continue
		}
		if err := f.ask(i, again); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// ask brings group i's request to its subscribers' wish; f.reqMu held.
func (f *Feed) ask(i int, again bool) error {
	f.mu.Lock()
	g := f.g[i]
	client, subs, asked, defined, added := f.client, g.subs, g.asked, g.defined, g.added
	slots := append([]slot(nil), g.slots...)
	period, flags, interval := g.period, g.flags, g.interval
	f.mu.Unlock()
	def, req := f.base+uint32(i), f.base+uint32(i)
	if subs <= 0 {
		if !asked {
			return nil
		}
		f.mu.Lock()
		g.asked = false
		f.mu.Unlock()
		return client.RequestDataOnSimObject(req, def, types.SIMCONNECT_OBJECT_ID_USER, types.SIMCONNECT_PERIOD_NEVER, types.SIMCONNECT_DATA_REQUEST_FLAG_DEFAULT, 0, 0, 0)
	}
	if asked && !again && defined {
		return nil
	}
	if !defined {
		if added {
			_ = client.ClearDataDefinition(def)
		}
		// Defined (in part, if a variable fails): cleared before the next
		// try, not added to.
		f.mu.Lock()
		g.added = true
		f.mu.Unlock()
		for j, s := range slots {
			typ := types.SIMCONNECT_DATATYPE_FLOAT64
			if s.str {
				typ = types.SIMCONNECT_DATATYPE_STRING32
			}
			var eps float32
			if j == 0 && flags == types.SIMCONNECT_DATA_REQUEST_FLAG_CHANGED {
				// The time never makes a frame changed on its own.
				eps = math.MaxFloat32
			}
			if err := client.AddToDataDefinition(def, s.name, s.unit, typ, eps, uint32(j)); err != nil {
				return fmt.Errorf("instruments: define %s: %w", s.name, err)
			}
		}
		f.mu.Lock()
		g.defined = true
		f.mu.Unlock()
	}
	f.mu.Lock()
	g.asked = true
	f.mu.Unlock()
	return client.RequestDataOnSimObject(req, def, types.SIMCONNECT_OBJECT_ID_USER, period, flags, 0, interval, 0)
}

// Reset forgets the definitions for a new connection on client (nil: the
// same); the groups subscribed to are asked again.
func (f *Feed) Reset(client Client) error {
	f.mu.Lock()
	if client != nil {
		f.client = client
	}
	for _, g := range f.g {
		g.defined, g.added, g.asked = false, false, false
	}
	f.mu.Unlock()
	return f.settle(AllGroups, true)
}

// SetProfile reads the instruments with p from now on (another aircraft
// loaded: systems.For); the groups subscribed to are defined and asked
// again.
func (f *Feed) SetProfile(p systems.Profile) error {
	f.mu.Lock()
	f.layout(p)
	for _, g := range f.g {
		g.defined = false
	}
	f.mu.Unlock()
	return f.settle(AllGroups, true)
}

// Handle takes a message: true when it was one of the Feed's frames.
func (f *Feed) Handle(msg engine.Message) bool {
	if msg.SIMCONNECT_RECV == nil || types.SIMCONNECT_RECV_ID(msg.DwID) != types.SIMCONNECT_RECV_ID_SIMOBJECT_DATA {
		return false
	}
	d := msg.AsSimObjectData()
	if d == nil {
		return false
	}
	req, def := uint32(d.DwRequestID), uint32(d.DwDefineID)
	if req < f.base || req >= f.base+IDs || def != req {
		return false
	}
	i := int(req - f.base)
	f.mu.Lock()
	g := f.g[i]
	header := int(unsafe.Offsetof(d.DwData))
	if !g.defined || int(d.DwDefineCount) != len(g.slots) || msg.Size != 0 && int(msg.Size) < header+g.size {
		f.mu.Unlock()
		return true // ours, but of a definition gone or cut short
	}
	raw := unsafe.Slice((*byte)(unsafe.Pointer(&d.DwData)), g.size)
	fr := decode(Group(1<<i), g, raw)
	var fns []func(Frame)
	for _, s := range f.subs {
		if s.groups&fr.Group != 0 {
			fns = append(fns, s.fn)
		}
	}
	f.mu.Unlock()
	for _, fn := range fns {
		fn(fr)
	}
	return true
}

// decode is the frame of group grp from raw, laid out as g.slots.
func decode(grp Group, g *group, raw []byte) Frame {
	fr := Frame{Group: grp, Avail: g.present}
	vals := map[Field]float64{}
	for _, s := range g.slots {
		if s.str {
			b := raw[s.off : s.off+strSize]
			if n := bytes.IndexByte(b, 0); n >= 0 {
				b = b[:n]
			}
			if d := fields[s.f]; d.puts != nil {
				d.puts(&fr, string(b))
			}
			continue
		}
		v := *(*float64)(unsafe.Pointer(&raw[s.off]))
		if s.scale != 0 {
			v *= s.scale
		}
		switch {
		case s.extra != "":
			if fr.Values == nil {
				fr.Values = map[string]float64{}
			}
			fr.Values[s.extra] = v
		case s.f == noGate:
			fr.T = v
		default:
			vals[s.f] = v
			fields[s.f].put(&fr, v)
		}
	}
	// Fields behind an availability var reading 0, and engines past the
	// count, are not there.
	for f := range Field(fieldCount) {
		if !fr.Avail.Has(f) {
			continue
		}
		d := fields[f]
		gone := d.gate != noGate && fr.Avail.Has(d.gate) && vals[d.gate] == 0 ||
			d.engine > 0 && fr.Avail.Has(EngineCount) && d.engine > int(vals[EngineCount])
		if gone {
			fr.Avail.clear(f)
			zero(&fr, f)
		}
	}
	return fr
}

// zero puts f back to its zero value in fr.
func zero(fr *Frame, f Field) {
	if d := fields[f]; d.str {
		d.puts(fr, "")
	} else {
		d.put(fr, 0)
	}
}
