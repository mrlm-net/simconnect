package world

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/mrlm-net/simconnect/pkg/addons"
	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/engine"
	"github.com/mrlm-net/simconnect/pkg/jetway"
	"github.com/mrlm-net/simconnect/pkg/traffic"
	"github.com/mrlm-net/simconnect/pkg/types"
)

// ownSim is the simulator for our own bridges: creations answered later
// by the test, poses kept.
type ownSim struct {
	jwSim
	reqs  []uint32
	poses map[uint32]int
}

func (f *ownSim) AICreateSimulatedObject(title string, p types.SIMCONNECT_DATA_INITPOSITION, req uint32) error {
	f.reqs = append(f.reqs, req)
	return nil
}
func (f *ownSim) SetDataOnSimObject(def, obj uint32, fl types.SIMCONNECT_DATA_SET_FLAG, n, size uint32, d unsafe.Pointer) error {
	if f.poses == nil {
		f.poses = map[uint32]int{}
	}
	f.poses[obj]++
	return nil
}

// TestOwnJetwaysWorld (#572): with SetOwnJetways the World docks our own
// bridge to the door of an arrival parked on its gate (where the model's
// interactive_point.0 and its height at rest put it), and sends it home
// once the aircraft has gone; the helpers are not used.
func TestOwnJetwaysWorld(t *testing.T) {
	b := newJWBed(t)
	stand := b.stand("A3")
	p := b.g.Layout.Parking[stand]
	const model = "FSLTL A320 Test"
	// The door 12 m ahead of the reference point, 2 m to the left, 3.4 m up.
	setDoors(map[string]addons.ModelDoor{model: {Type: "A320", First: addons.InteractivePoint{Long: 12 / 0.3048, Lat: -2 / 0.3048}, FirstUpFt: 3.4 / 0.3048, HasFirstUp: true}}, nil)
	t.Cleanup(func() { setDoors(nil, nil) })
	// The rotunda 26 m out on the aircraft's left of the door, its rest
	// heading along the aircraft.
	door := doorOnGround(p.Position, p.Heading, 12, -2)
	rot := doorOnGround(door, p.Heading, -6, -26)
	sim := &ownSim{}
	own := ownBackend{jetway.NewOwn(sim, jetway.OwnOptions{Gates: func(string) []jetway.OwnGate {
		return []jetway.OwnGate{{Stand: stand, Lat: rot.Lat, Lon: rot.Lon, ParkedYaw: math.Mod(p.Heading+60, 360)}}
	}, DoorAt: b.cc.ownDoorAt, RequestBase: 60_000, DefineID: 60_000})}
	b.cc.jw.mu.Lock()
	b.cc.jw.svc = own
	b.cc.jw.prepared, b.cc.jw.docked = map[string]bool{}, map[string]bool{}
	b.cc.jw.mu.Unlock()
	b.cc.mu.Lock()
	b.cc.stands = map[string]*traffic.StandAllocator{"LKPR": nil}
	b.cc.mu.Unlock()
	it := b.park(1, "CSA1", model, stand, 700, true)
	it.view.Position, it.view.Heading = p.Position, p.Heading
	b.tick(time.Second)
	if len(sim.reqs) != 1 {
		t.Fatalf("bridges created %d, want 1", len(sim.reqs))
	}
	msg := &types.SIMCONNECT_RECV_ASSIGNED_OBJECT_ID{DwRequestID: types.DWORD(sim.reqs[0]), DwObjectID: 901}
	msg.DwID = types.DWORD(types.SIMCONNECT_RECV_ID_ASSIGNED_OBJECT_ID)
	own.Handle(engine.Message{SIMCONNECT_RECV: &msg.SIMCONNECT_RECV})
	for i := 0; i < 600 && own.Status("LKPR", stand) != jetway.StatusDocked; i++ {
		b.tick(time.Second)
		for k := 0; k < 59; k++ {
			own.Update(b.now.Add(time.Duration(k+1) * time.Second / 60))
		}
	}
	if s := own.Status("LKPR", stand); s != jetway.StatusDocked {
		t.Fatalf("status %q, want docked", s)
	}
	if len(sim.created) != 0 {
		t.Errorf("helpers created: %v", sim.created)
	}
	pose, _ := own.Pose("LKPR", stand)
	fe, fn := jetway.DefaultRig().Face(pose)
	const m = 6371008.8 * math.Pi / 180
	de := (door.Lon - rot.Lon) * m * math.Cos(rot.Lat*math.Pi/180)
	dn := (door.Lat - rot.Lat) * m
	if d := math.Hypot(fe-de, fn-dn); d > 0.05 || math.Abs(pose.FloorM-3.4) > 0.01 {
		t.Errorf("docked %.2f m off the door, floor %.2f", d, pose.FloorM)
	}
	b.leave(1)
	for i := 0; i < 600 && own.Status("LKPR", stand) != jetway.StatusNone; i++ {
		b.tick(time.Second)
		for k := 0; k < 59; k++ {
			own.Update(b.now.Add(time.Duration(k+1) * time.Second / 60))
		}
	}
	if s := own.Status("LKPR", stand); s != jetway.StatusNone {
		t.Errorf("status %q after the aircraft left, want home", s)
	}
}

// The own-bridge table (#572): POST /api/jetways/own sets it, GET gives it
// back; each gate's Label is put on its stand, an unknown label left out;
// no airports, the helpers again.
func TestOwnJetwayTable(t *testing.T) {
	b := newJWBed(t)
	b.cc.layout = func(string) (*airport.Layout, bool) { return b.g.Layout, true }
	w := New(Options{})
	t.Cleanup(func() { w.SetOwnJetwayTable(OwnJetwayTable{}) })
	mux := http.NewServeMux()
	registerJetways(mux, w)
	body := `{"airports": {"LKPR": [{"label": "A3", "lat": 50.1, "lon": 14.26, "parkedYaw": 4.1}, {"label": "ZZ9", "lat": 50.1, "lon": 14.26}]}}`
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest("POST", "/api/jetways/own", strings.NewReader(body)))
	if rr.Code != 200 {
		t.Fatalf("POST %d %s", rr.Code, rr.Body)
	}
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest("GET", "/api/jetways/own", nil))
	var got OwnJetwayTable
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil || len(got.Airports["LKPR"]) != 2 {
		t.Fatalf("GET %s (%v)", rr.Body, err)
	}
	ownJetways.mu.Lock()
	gates := ownJetways.gates
	ownJetways.mu.Unlock()
	on := b.cc.ownGatesOn("LKPR", gates("LKPR"))
	if len(on) != 1 || on[0].Stand != b.stand("A3") || on[0].ParkedYaw != 4.1 {
		t.Errorf("gates on stands %+v, want A3 (%d) only", on, b.stand("A3"))
	}
	w.SetOwnJetwayTable(OwnJetwayTable{})
	ownJetways.mu.Lock()
	gates = ownJetways.gates
	ownJetways.mu.Unlock()
	if gates != nil {
		t.Error("no airports: still own bridges")
	}
}
