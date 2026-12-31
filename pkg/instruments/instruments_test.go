//go:build windows
// +build windows

package instruments

import (
	"math"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"github.com/mrlm-net/simconnect/pkg/engine"
	"github.com/mrlm-net/simconnect/pkg/registry"
	"github.com/mrlm-net/simconnect/pkg/systems"
	"github.com/mrlm-net/simconnect/pkg/types"
)

type datum struct {
	name, unit string
	typ        types.SIMCONNECT_DATATYPE
	eps        float32
}

type request struct {
	req, def uint32
	period   types.SIMCONNECT_PERIOD
	flags    types.SIMCONNECT_DATA_REQUEST_FLAG
	interval uint32
}

type fakeClient struct {
	defs     map[uint32][]datum
	adds     int
	clears   []uint32
	requests []request
}

func newFake() *fakeClient { return &fakeClient{defs: map[uint32][]datum{}} }

func (c *fakeClient) AddToDataDefinition(def uint32, name, unit string, typ types.SIMCONNECT_DATATYPE, eps float32, _ uint32) error {
	c.defs[def] = append(c.defs[def], datum{name, unit, typ, eps})
	c.adds++
	return nil
}

func (c *fakeClient) ClearDataDefinition(def uint32) error {
	c.clears = append(c.clears, def)
	delete(c.defs, def)
	return nil
}

func (c *fakeClient) RequestDataOnSimObject(req, def, _ uint32, p types.SIMCONNECT_PERIOD, fl types.SIMCONNECT_DATA_REQUEST_FLAG, _, interval, _ uint32) error {
	c.requests = append(c.requests, request{req, def, p, fl, interval})
	return nil
}

// last is the last request of group i, and how many were NEVER.
func (c *fakeClient) last(i int) (r request, nevers int, ok bool) {
	for _, q := range c.requests {
		if q.req == DefaultBase+uint32(i) {
			r, ok = q, true
			if q.period == types.SIMCONNECT_PERIOD_NEVER {
				nevers++
			}
		}
	}
	return r, nevers, ok
}

// frameMessage is a SIMOBJECT_DATA message for definition def as the
// client has it: each datum from nums or strs by name (0 or "" else).
func (c *fakeClient) frameMessage(def uint32, nums map[string]float64, strs map[string]string) engine.Message {
	var d types.SIMCONNECT_RECV_SIMOBJECT_DATA
	off := int(unsafe.Offsetof(d.DwData))
	ds := c.defs[def]
	size := 0
	for _, x := range ds {
		if x.typ == types.SIMCONNECT_DATATYPE_STRING32 {
			size += 32
		} else {
			size += 8
		}
	}
	buf := make([]byte, off+size)
	h := (*types.SIMCONNECT_RECV_SIMOBJECT_DATA)(unsafe.Pointer(&buf[0]))
	h.DwID = types.DWORD(types.SIMCONNECT_RECV_ID_SIMOBJECT_DATA)
	h.DwRequestID, h.DwDefineID, h.DwDefineCount = types.DWORD(def), types.DWORD(def), types.DWORD(len(ds))
	p := off
	for _, x := range ds {
		if x.typ == types.SIMCONNECT_DATATYPE_STRING32 {
			copy(buf[p:p+32], strs[x.name])
			p += 32
			continue
		}
		*(*float64)(unsafe.Pointer(&buf[p])) = nums[x.name]
		p += 8
	}
	return engine.Message{SIMCONNECT_RECV: &h.SIMCONNECT_RECV, Size: uint32(len(buf))}
}

func names(ds []datum) []string {
	out := make([]string, len(ds))
	for i, d := range ds {
		out[i] = d.name
	}
	return out
}

// TestRefcount: a group is defined once and asked while it has
// subscribers, one request shared by them; the last one gone, it is
// asked PERIOD_NEVER, once.
func TestRefcount(t *testing.T) {
	c := newFake()
	f := New(c, Options{})
	stopA := f.Subscribe(Attitude|Nav, func(Frame) {})
	if len(c.defs) != 2 || len(c.defs[DefaultBase]) == 0 || len(c.defs[DefaultBase+2]) == 0 {
		t.Fatalf("defined %v", c.defs)
	}
	if r, _, ok := c.last(0); !ok || r.period != types.SIMCONNECT_PERIOD_SIM_FRAME || r.def != DefaultBase {
		t.Fatalf("attitude request %+v", r)
	}
	if _, _, ok := c.last(1); ok {
		t.Error("altimetry asked with no subscriber")
	}
	adds := c.adds
	stopB := f.Subscribe(Attitude, func(Frame) {})
	if c.adds != adds {
		t.Errorf("defined again for a second subscriber: %d datums", c.adds-adds)
	}
	for _, q := range c.requests {
		if q.req != DefaultBase && q.req != DefaultBase+2 {
			t.Errorf("request %d: not one per group", q.req)
		}
	}
	stopA()
	stopA()
	if r, n, _ := c.last(2); r.period != types.SIMCONNECT_PERIOD_NEVER || n != 1 {
		t.Errorf("nav after its last subscriber: %+v, %d NEVER", r, n)
	}
	if r, n, _ := c.last(0); r.period == types.SIMCONNECT_PERIOD_NEVER || n != 0 {
		t.Errorf("attitude stopped with a subscriber left: %+v", r)
	}
	stopB()
	if r, n, _ := c.last(0); r.period != types.SIMCONNECT_PERIOD_NEVER || n != 1 {
		t.Errorf("attitude after its last subscriber: %+v, %d NEVER", r, n)
	}
	stop := f.Subscribe(Attitude, func(Frame) {})
	if c.adds != adds || len(c.clears) != 0 {
		t.Errorf("subscribed again: defined again (%d datums, %d clears)", c.adds-adds, len(c.clears))
	}
	stop()
	if err := f.Reset(nil); err != nil || len(c.requests) != 0 && c.requests[len(c.requests)-1].period != types.SIMCONNECT_PERIOD_NEVER {
		t.Errorf("reset with no subscriber asked: %v", err)
	}
}

// TestPeriods: each group's period, flags and interval; Every overrides
// one; the time never makes a group sent on change changed.
func TestPeriods(t *testing.T) {
	c := newFake()
	f := New(c, Options{Every: Rates{Engine: 5}})
	defer f.Subscribe(AllGroups, func(Frame) {})()
	want := []struct {
		flags    types.SIMCONNECT_DATA_REQUEST_FLAG
		interval uint32
	}{{types.SIMCONNECT_DATA_REQUEST_FLAG_DEFAULT, 1}, {types.SIMCONNECT_DATA_REQUEST_FLAG_DEFAULT, 3},
		{types.SIMCONNECT_DATA_REQUEST_FLAG_CHANGED, 9}, {types.SIMCONNECT_DATA_REQUEST_FLAG_CHANGED, 4}}
	for i, w := range want {
		r, _, ok := c.last(i)
		if !ok || r.period != types.SIMCONNECT_PERIOD_SIM_FRAME || r.flags != w.flags || r.interval != w.interval {
			t.Errorf("%s: %+v, want flags %d interval %d", Group(1<<i), r, w.flags, w.interval)
		}
		d := c.defs[DefaultBase+uint32(i)]
		if d[0].name != "SIMULATION TIME" {
			t.Errorf("%s: first datum %s", Group(1<<i), d[0].name)
		}
		if changed := w.flags == types.SIMCONNECT_DATA_REQUEST_FLAG_CHANGED; changed != (d[0].eps == math.MaxFloat32) {
			t.Errorf("%s: time epsilon %g", Group(1<<i), d[0].eps)
		}
	}
	nav := names(c.defs[DefaultBase+2])
	if nav[len(nav)-1] != "GPS WP NEXT ID" || c.defs[DefaultBase+2][len(nav)-1].typ != types.SIMCONNECT_DATATYPE_STRING32 {
		t.Errorf("nav: the string not last: %v", nav)
	}
	if eng := names(c.defs[DefaultBase+3]); !slices.Contains(eng, "GENERAL ENG RPM:4") || !slices.Contains(eng, "ENG FUEL FLOW GPH:1") {
		t.Errorf("engine: %v", eng)
	}
}

// TestDecode: a frame into its group's struct, with the Has bits of the
// availability vars, the string and the engine count.
func TestDecode(t *testing.T) {
	c := newFake()
	f := New(c, Options{})
	var got []Frame
	defer f.Subscribe(Nav|Engine|Altimetry, func(fr Frame) { got = append(got, fr) })()
	nav := map[string]float64{
		"SIMULATION TIME": 42.5, "NAV HAS NAV:1": 1, "NAV HAS GLIDE SLOPE:1": 0, "NAV HAS DME:1": 1,
		"NAV CDI:1": -40, "NAV GSI:1": 30, "NAV DME:1": 12.3, "NAV TOFROM:1": 1, "TRANSPONDER CODE:1": 0x7000,
		"GPS IS ACTIVE WAY POINT": 1, "GPS WP DISTANCE": 4.2, "AUTOPILOT MASTER": 1, "NAV ACTIVE FREQUENCY:1": 110.3,
	}
	msg := c.frameMessage(DefaultBase+2, nav, map[string]string{"GPS WP NEXT ID": "LKPR"})
	if !f.Handle(msg) || len(got) != 1 {
		t.Fatalf("nav frame: %d heard", len(got))
	}
	fr := got[0]
	if fr.T != 42.5 || fr.Group != Nav || fr.Nav.CDI != -40 || fr.Nav.DME != 12.3 || fr.Nav.ToFrom != 1 || fr.Nav.Squawk != 7000 ||
		fr.Nav.NextWaypoint != "LKPR" || fr.Nav.WaypointDistance != 4.2 || !fr.Nav.APMaster || fr.Nav.NavFreq != 110.3 {
		t.Errorf("nav %+v", fr.Nav)
	}
	for f, want := range map[Field]bool{NavCDI: true, NavToFrom: true, NavDME: true, NavGSI: false, GPSNextID: true, GPSDistance: true, NavOBS: true, Pitch: false, FuelLeft: false} {
		if fr.Has(f) != want {
			t.Errorf("Has(%s) %v", f, !want)
		}
	}
	if fr.Nav.GSI != 0 {
		t.Errorf("GSI without a glide slope: %g", fr.Nav.GSI)
	}
	nav["GPS IS ACTIVE WAY POINT"], nav["NAV HAS NAV:1"] = 0, 0
	f.Handle(c.frameMessage(DefaultBase+2, nav, map[string]string{"GPS WP NEXT ID": "LKPR"}))
	if fr = got[1]; fr.Has(GPSNextID) || fr.Nav.NextWaypoint != "" || fr.Has(GPSDesiredTrack) || fr.Has(NavCDI) || !fr.Has(NavDME) {
		t.Errorf("no active waypoint, no nav: %+v %v", fr.Nav, fr.Avail)
	}

	f.Handle(c.frameMessage(DefaultBase+3, map[string]float64{"NUMBER OF ENGINES": 1, "GENERAL ENG RPM:1": 2300, "GENERAL ENG RPM:2": 99}, nil))
	if fr = got[2]; fr.Engine.Count != 1 || fr.Engine.Engines[0].RPM != 2300 || !fr.Has(EngineRPM(1)) || fr.Has(EngineRPM(2)) || fr.Engine.Engines[1].RPM != 0 || !fr.Has(EngineCount) {
		t.Errorf("one engine: %+v", fr.Engine)
	}
	f.Handle(c.frameMessage(DefaultBase+1, map[string]float64{"KOHLSMAN SETTING HG:1": 29.92}, nil))
	if fr = got[3]; math.Abs(fr.Altimetry.BaroHPa-1013.2) > 0.1 || fr.Altimetry.BaroInHg != 29.92 {
		t.Errorf("altimetry %+v", fr.Altimetry)
	}

	short := c.frameMessage(DefaultBase+2, nav, nil)
	short.Size -= 8
	if !f.Handle(short) || len(got) != 4 {
		t.Error("a frame cut short read")
	}
	other := c.frameMessage(DefaultBase+2, nav, nil)
	(*types.SIMCONNECT_RECV_SIMOBJECT_DATA)(unsafe.Pointer(other.SIMCONNECT_RECV)).DwRequestID = 7
	if f.Handle(other) {
		t.Error("another request taken")
	}
	if f.Handle(c.frameMessage(DefaultBase, nav, nil)) && len(got) != 4 {
		t.Error("attitude heard by a nav subscriber")
	}
}

// TestProfileOverride: a profile replaces a field's var, marks one
// absent and adds its own value; a new profile redefines the groups
// asked.
func TestProfileOverride(t *testing.T) {
	p, err := systems.ReadProfile(strings.NewReader(`{"name": "test", "values": {
		"inst.ias": {"vars": ["L:MY_IAS"], "unit": "knots", "scale": 2},
		"inst.navDme": {"note": "no DME"},
		"inst.attitude.vacuum": {"vars": ["L:MY_VACUUM"]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	c := newFake()
	f := New(c, Options{Profile: systems.Merge(systems.Default(), p)})
	var got []Frame
	defer f.Subscribe(Attitude|Nav, func(fr Frame) { got = append(got, fr) })()
	att, nav := names(c.defs[DefaultBase]), names(c.defs[DefaultBase+2])
	if !slices.Contains(att, "L:MY_IAS") || slices.Contains(att, "AIRSPEED INDICATED") || !slices.Contains(att, "L:MY_VACUUM") {
		t.Errorf("attitude defined %v", att)
	}
	if slices.Contains(nav, "NAV DME:1") || !slices.Contains(nav, "NAV HAS DME:1") {
		t.Errorf("nav defined %v", nav)
	}
	f.Handle(c.frameMessage(DefaultBase, map[string]float64{"L:MY_IAS": 50, "L:MY_VACUUM": 4.8}, nil))
	f.Handle(c.frameMessage(DefaultBase+2, map[string]float64{"NAV HAS DME:1": 1}, nil))
	if len(got) != 2 || got[0].Attitude.IAS != 100 || got[0].Values["vacuum"] != 4.8 || !got[0].Has(IAS) {
		t.Fatalf("attitude %+v", got)
	}
	if got[1].Has(NavDME) || !got[1].Has(NavHasDME) {
		t.Errorf("DME marked absent: %v", got[1].Avail)
	}
	if err := f.SetProfile(systems.Default()); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(c.clears, DefaultBase) || !slices.Contains(names(c.defs[DefaultBase]), "AIRSPEED INDICATED") || !slices.Contains(names(c.defs[DefaultBase+2]), "NAV DME:1") {
		t.Errorf("new profile: clears %v, attitude %v", c.clears, names(c.defs[DefaultBase]))
	}
	if slices.Contains(c.clears, DefaultBase+1) {
		t.Error("a group never defined cleared")
	}
}

// unregistered are the SimVars read that pkg/registry does not list (MSFS
// SDK names, not checked against it).
var unregistered = []string{
	"ATTITUDE INDICATOR PITCH DEGREES", "ATTITUDE INDICATOR BANK DEGREES", "HEADING INDICATOR", "TURN INDICATOR RATE",
	"TURN COORDINATOR BALL", "GENERAL ENG RPM", "KOHLSMAN SETTING HG", "NAV CDI", "NAV TOFROM", "NAV GSI",
	"NAV HAS GLIDE SLOPE", "NAV HAS NAV", "NAV HAS DME", "NAV DME", "GPS DRIVES NAV1", "GPS WP DESIRED TRACK",
	"GPS WP CROSS TRK", "GPS IS ACTIVE WAY POINT", "GPS WP NEXT ID", "GPS WP DISTANCE", "GENERAL ENG OIL TEMPERATURE",
	"GENERAL ENG OIL PRESSURE", "GENERAL ENG EXHAUST GAS TEMPERATURE", "FUEL LEFT QUANTITY", "FUEL RIGHT QUANTITY",
	"SUCTION PRESSURE", "ELECTRICAL BATTERY LOAD", "STALL WARNING", "OVERSPEED WARNING",
	"ELECTRICAL MAIN BUS VOLTAGE", // read by pkg/systems' default profile
}

// TestVarsKnown: every field's SimVar the registry lists is read in a unit
// it takes; the rest are the ones listed unregistered.
func TestVarsKnown(t *testing.T) {
	seen := map[string]bool{}
	keys := map[string]bool{}
	for i, d := range fields {
		if d.key == "" || d.group == 0 || (d.put == nil) == (d.puts == nil) {
			t.Fatalf("field %d not defined", i)
		}
		if keys[d.key] {
			t.Errorf("key %s twice", d.key)
		}
		keys[d.key] = true
		base := d.name
		if j := strings.IndexByte(base, ':'); j >= 0 {
			base = base[:j]
		}
		if _, ok := registry.Lookup(base); !ok {
			seen[base] = true
			continue
		}
		if d.unit == "Bco16" {
			continue // the MSFS SDK's spelling, as pkg/systems reads the code
		}
		if err := registry.Validate(d.name, d.unit); err != nil {
			t.Error(err)
		}
	}
	for _, n := range unregistered {
		if !seen[n] {
			t.Errorf("%s: listed unregistered, but registered or not read", n)
		}
		delete(seen, n)
	}
	for n := range seen {
		t.Errorf("%s: not in the registry", n)
	}
}
