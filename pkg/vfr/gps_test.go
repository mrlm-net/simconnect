package vfr

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"github.com/mrlm-net/simconnect/pkg/nav"
	"github.com/mrlm-net/simconnect/pkg/types"
)

func TestRoutePLNRoundTrip(t *testing.T) {
	r := testRoute()
	r.Waypoints = append([]Waypoint{{Name: "Praha", ICAO: "lkpr", Lat: 50.1008, Lon: 14.26, AltFt: 1247}}, r.Waypoints...)
	r.Waypoints = append(r.Waypoints, Waypoint{Lat: 50.3, Lon: 14.5, AltFt: 1500}, Waypoint{Name: `Karlštejn "castle"`, Lat: 49.94, Lon: 14.19})
	b, err := RoutePLN(r, "")
	if err != nil {
		t.Fatal(err)
	}
	p, err := nav.ReadPLN(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	if p.Rules != "VFR" || p.RouteType != "Direct" || p.Departure != "LKPR" || p.Destination != "Karlštejn castle" || p.CruiseFt != 3000 {
		t.Fatalf("plan %+v", p)
	}
	if p.Title != "LKPR to Karlštejn castle" {
		t.Errorf("title %q", p.Title)
	}
	if len(p.Waypoints) != len(r.Waypoints) {
		t.Fatalf("%d waypoints, want %d", len(p.Waypoints), len(r.Waypoints))
	}
	wantID := []string{"LKPR", "A", "B", "C", "WP5", "Karlštejn castle"}
	for i, w := range p.Waypoints {
		in := r.Waypoints[i]
		if w.ID != wantID[i] {
			t.Errorf("%d: id %q, want %q", i, w.ID, wantID[i])
		}
		wantType := "User"
		if i == 0 {
			wantType = "Airport"
			if w.Ident != "LKPR" {
				t.Errorf("airport ident %q", w.Ident)
			}
		}
		if w.Type != wantType {
			t.Errorf("%d: type %q", i, w.Type)
		}
		near(t, w.ID+" lat", w.Position.Lat, in.Lat, 5e-6)
		near(t, w.ID+" lon", w.Position.Lon, in.Lon, 5e-6)
		near(t, w.ID+" alt", w.AltFt, in.AltFt, 0.01)
	}
	if _, err := RoutePLN(Route{}, ""); err == nil {
		t.Error("empty route written")
	}
}

type fakeGPS struct{ loaded string }

func (f *fakeGPS) FlightPlanLoad(path string) error { f.loaded = path; return nil }

func TestLoadIntoGPS(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vfr.pln")
	g := &fakeGPS{}
	if err := LoadIntoGPS(g, testRoute(), path); err != nil {
		t.Fatal(err)
	}
	if g.loaded != path {
		t.Fatalf("loaded %q", g.loaded)
	}
	p, err := nav.ReadPLNFile(path)
	if err != nil || len(p.Waypoints) != 3 || p.Departure != "A" || p.Destination != "C" {
		t.Fatalf("file: %+v %v", p, err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

type fakePlace struct {
	added, cleared uint32
	name           string
	kind           types.SIMCONNECT_DATATYPE
	object         uint32
	pos            types.SIMCONNECT_DATA_INITPOSITION
	size           uint32
}

func (f *fakePlace) AddToDataDefinition(def uint32, name, _ string, kind types.SIMCONNECT_DATATYPE, _ float32, _ uint32) error {
	f.added, f.name, f.kind = def, name, kind
	return nil
}
func (f *fakePlace) ClearDataDefinition(def uint32) error { f.cleared = def; return nil }
func (f *fakePlace) SetDataOnSimObject(_ uint32, object uint32, _ types.SIMCONNECT_DATA_SET_FLAG, _ uint32, size uint32, data unsafe.Pointer) error {
	f.object, f.size, f.pos = object, size, *(*types.SIMCONNECT_DATA_INITPOSITION)(data)
	return nil
}

func TestPlace(t *testing.T) {
	f := &fakePlace{}
	s := OnFinal(lkpr24(), 2, 65)
	if err := Place(f, s, 0); err != nil {
		t.Fatal(err)
	}
	if f.added != DefaultPlaceDefinition || f.cleared != DefaultPlaceDefinition || f.name != "Initial Position" || f.kind != types.SIMCONNECT_DATATYPE_INITPOSITION {
		t.Fatalf("definition %+v", f)
	}
	if f.object != types.SIMCONNECT_OBJECT_ID_USER || f.size != uint32(unsafe.Sizeof(f.pos)) {
		t.Fatalf("set %+v", f)
	}
	if f.pos.Latitude != s.Lat || f.pos.OnGround != 0 || f.pos.Airspeed != 65 || f.pos.Altitude != s.AltFt {
		t.Fatalf("position %+v", f.pos)
	}
}
