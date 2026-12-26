package jetway

import (
	"errors"
	"math"
	"testing"
	"time"
	"unsafe"

	"github.com/mrlm-net/simconnect/pkg/types"
)

// lkprDoors are door positions from three of our generated LKPR bridges
// (rotunda to the L1 door of the stand's design aircraft, metres east and
// north), with a fuselage-facing cab.
var lkprDoors = []Door{
	{E: 18.31, N: 23.48, HeightM: 3.4, FacingDeg: 100},
	{E: -3.70, N: 26.74, HeightM: 3.4, FacingDeg: 20},
	{E: -10.85, N: -24.73, HeightM: 3.4, FacingDeg: 230},
}

// TestBridgeSolve (#572): the solved pose puts the bellows face on the
// door within a centimetre, facing it; doors out of reach are refused.
func TestBridgeSolve(t *testing.T) {
	r := DefaultRig()
	for i, d := range lkprDoors {
		p, err := r.Solve(d)
		if err != nil {
			t.Fatalf("door %d: %v", i, err)
		}
		e, n := r.Face(p)
		if math.Hypot(e-d.E, n-d.N) > 0.01 || math.Abs(norm180(p.Yaw+p.CabYaw-d.FacingDeg)) > 0.01 || p.FloorM != d.HeightM {
			t.Errorf("door %d: pose %+v puts the face at %.2f, %.2f", i, p, e, n)
		}
	}
	for _, d := range []Door{
		{E: 0, N: 10, HeightM: 3.4, FacingDeg: 0},   // inside the tunnel
		{E: 0, N: 60, HeightM: 3.4, FacingDeg: 0},   // too far
		{E: 0, N: 25, HeightM: 9, FacingDeg: 0},     // too high
		{E: 0, N: 25, HeightM: 3.4, FacingDeg: 180}, // the cab turned back
	} {
		if _, err := r.Solve(d); !errors.Is(err, ErrOutOfReach) {
			t.Errorf("%+v: %v, want out of reach", d, err)
		}
	}
}

// TestBridgeMoveSmooth (#572): docking from rest and home again, frame by
// frame: the bogie never faster than the drive speed, the cab and lift
// within their rates, no jump, the last metre to the door at creep speed,
// and it ends on the door, then at rest.
func TestBridgeMoveSmooth(t *testing.T) {
	r := DefaultRig()
	const dt = 1.0 / 60
	for i, d := range lkprDoors {
		// At rest clear of the aircraft: the tunnel towards a point 8 m out
		// from the door, retracted, the cab straight.
		ue, un := unit(d.FacingDeg)
		home := BridgePose{Yaw: math.Mod(math.Atan2(d.E-ue*8, d.N-un*8)*180/math.Pi+360, 360), FloorM: r.FloorRestM}
		check := func(what string, m *BridgeMove, end func(BridgePose)) {
			prev, _ := m.Step(0)
			for k := 0; ; k++ {
				p, done := m.Step(dt)
				be, bn := r.Bogie(p)
				pe, pn := r.Bogie(prev)
				if v := math.Hypot(be-pe, bn-pn) / dt; v > BridgeDriveMps*1.02 {
					t.Fatalf("door %d %s: bogie at %.2f m/s", i, what, v)
				}
				if w := math.Abs(norm180(p.CabYaw-prev.CabYaw)) / dt; w > BridgeCabDegS*1.02 {
					t.Fatalf("door %d %s: cab turning %.1f °/s", i, what, w)
				}
				if l := math.Abs(p.FloorM-prev.FloorM) / dt; l > BridgeLiftMps*1.02 {
					t.Fatalf("door %d %s: lift at %.2f m/s", i, what, l)
				}
				fe, fn := r.Face(p)
				qe, qn := r.Face(prev)
				ue, un := unit(d.FacingDeg)
				if in := (fe-d.E)*ue + (fn-d.N)*un; in > 0.01 {
					t.Fatalf("door %d %s: the cab %.2f m into the fuselage", i, what, in)
				}
				if math.Hypot(fe-d.E, fn-d.N) < BridgeCreepM*0.9 && math.Hypot(fe-qe, fn-qn)/dt > BridgeCreepMps*1.6 {
					t.Fatalf("door %d %s: %.2f m/s within the last metre", i, what, math.Hypot(fe-qe, fn-qn)/dt)
				}
				prev = p
				if done {
					end(p)
					return
				}
				if k > 60*600 {
					t.Fatalf("door %d %s: never arrived", i, what)
				}
			}
		}
		m, err := r.DockMove(home, d)
		if err != nil {
			t.Fatal(err)
		}
		if s := m.Duration(); s < 15 || s > 120 {
			t.Errorf("door %d: docks in %.0f s", i, s)
		}
		var docked BridgePose
		check("docking", m, func(p BridgePose) {
			docked = p
			if e, n := r.Face(p); math.Hypot(e-d.E, n-d.N) > 0.01 || math.Abs(p.FloorM-d.HeightM) > 0.001 {
				t.Errorf("door %d: docked %.2f m off", i, math.Hypot(e-d.E, n-d.N))
			}
		})
		check("home", r.HomeMove(docked, d, home), func(p BridgePose) {
			if math.Abs(norm180(p.Yaw-home.Yaw)) > 0.01 || math.Abs(p.Extend) > 0.001 || math.Abs(p.CabYaw) > 0.01 || p.FloorM != r.FloorRestM {
				t.Errorf("door %d: home at %+v", i, p)
			}
		})
	}
}

// fakeOwnSim records what Own asks of the simulator.
type fakeOwnSim struct {
	created []uint32
	removed []uint32
	defs    []string
	writes  map[uint32][]ownPoseData
}

func (f *fakeOwnSim) AICreateSimulatedObject(title string, p types.SIMCONNECT_DATA_INITPOSITION, req uint32) error {
	f.created = append(f.created, req)
	return nil
}
func (f *fakeOwnSim) AIRemoveObject(obj, req uint32) error {
	f.removed = append(f.removed, obj)
	return nil
}
func (f *fakeOwnSim) AddToDataDefinition(def uint32, name, unit string, dt types.SIMCONNECT_DATATYPE, eps float32, id uint32) error {
	f.defs = append(f.defs, name)
	return nil
}
func (f *fakeOwnSim) SetDataOnSimObject(def, obj uint32, flags types.SIMCONNECT_DATA_SET_FLAG, n, size uint32, data unsafe.Pointer) error {
	if f.writes == nil {
		f.writes = map[uint32][]ownPoseData{}
	}
	f.writes[obj] = append(f.writes[obj], *(*ownPoseData)(data))
	return nil
}

// TestOwnBackend (#572): the bridges are created as the airport is
// prepared, posed only once created, dock to the door, write each change
// (none while still), and go home on undock; released, removed.
func TestOwnBackend(t *testing.T) {
	const lat, lon = 50.1, 14.26
	f := &fakeOwnSim{}
	d := lkprDoors[1]
	dLat := lat + d.N/6371008.8*180/math.Pi
	dLon := lon + d.E/(6371008.8*math.Cos(lat*math.Pi/180))*180/math.Pi
	o := NewOwn(f, OwnOptions{
		Gates: func(icao string) []OwnGate {
			return []OwnGate{{Stand: 3, Lat: lat, Lon: lon, ParkedYaw: 30}, {Stand: 4, Lat: lat + 0.001, Lon: lon, ParkedYaw: 200}}
		},
		DoorAt: func(icao string, stand int, model string) (OwnDoor, bool) {
			return OwnDoor{Lat: dLat, Lon: dLon, HeightM: d.HeightM, HeadingDeg: d.FacingDeg - 90}, stand == 3
		},
		RequestBase: 5000, DefineID: 77,
	})
	if ok, why := o.Available(); !ok {
		t.Fatal(why)
	}
	if err := o.Prepare("LKPR"); err != nil || len(f.created) != 2 {
		t.Fatalf("prepared %d, %v", len(f.created), err)
	}
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	o.Update(now)
	if len(f.writes) != 0 {
		t.Fatal("posed before it was created")
	}
	o.Handle(assigned(f.created[0], 901))
	o.Handle(assigned(f.created[1], 902))
	o.Update(now)
	if len(f.writes[901]) != 1 || len(f.defs) != 4 {
		t.Fatalf("writes %d, definitions %v", len(f.writes[901]), f.defs)
	}
	o.Update(now.Add(time.Second))
	if len(f.writes[901]) != 1 {
		t.Error("written again standing still")
	}
	if err := o.Dock("LKPR", 4, "A320"); err == nil {
		t.Error("docked with no door known")
	}
	if err := o.Dock("LKPR", 3, "A320"); err != nil {
		t.Fatal(err)
	}
	if s := o.Status("LKPR", 3); s != StatusDocking {
		t.Fatalf("status %q", s)
	}
	at := now.Add(time.Second)
	for i := 0; i < 60*300 && o.Status("LKPR", 3) == StatusDocking; i++ {
		at = at.Add(time.Second / 60)
		o.Update(at)
	}
	if s := o.Status("LKPR", 3); s != StatusDocked {
		t.Fatalf("status %q after 5 min", s)
	}
	last := f.writes[901][len(f.writes[901])-1]
	p, _ := o.Pose("LKPR", 3)
	if e, n := DefaultRig().Face(p); math.Hypot(e-d.E, n-d.N) > 0.05 || last.Extend <= 0 || last.Extend > 100 {
		t.Errorf("docked %.2f m off the door, extend %.0f", math.Hypot(e-d.E, n-d.N), last.Extend)
	}
	if err := o.Undock("LKPR", 3); err != nil || o.Status("LKPR", 3) != StatusUndocking {
		t.Fatalf("undock %v %q", err, o.Status("LKPR", 3))
	}
	for i := 0; i < 60*300 && o.Status("LKPR", 3) == StatusUndocking; i++ {
		at = at.Add(time.Second / 60)
		o.Update(at)
	}
	if s := o.Status("LKPR", 3); s != StatusNone {
		t.Fatalf("status %q after undock", s)
	}
	if len(f.writes[902]) != 1 {
		t.Errorf("the other bridge written %d times", len(f.writes[902]))
	}
	o.Release("LKPR")
	if len(f.removed) != 2 {
		t.Errorf("removed %v", f.removed)
	}
}
