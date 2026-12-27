package nav

import (
	"bytes"
	"math"
	"testing"

	"github.com/mrlm-net/simconnect/pkg/airport"
)

// TestPLNPlanWriteRead: a PLNPlan written and read back is the same plan.
func TestPLNPlanWriteRead(t *testing.T) {
	in := PLNPlan{Title: "Fun flight", Rules: "VFR", RouteType: "Direct", CruiseFt: 2500, Departure: "LKPR", Destination: "LKVO",
		Waypoints: []PLNWaypoint{
			{ID: "LKPR", Type: "Airport", Ident: "LKPR", Position: airport.LatLon{Lat: 50.1008, Lon: 14.26}, AltFt: 1247},
			{ID: "VLT", Type: "VOR", Ident: "VLT", Region: "LK", Position: airport.LatLon{Lat: 50.2, Lon: 14.1}, AltFt: 2500, Airway: "Z1"},
			{ID: `My "point"`, Position: airport.LatLon{Lat: -33.5, Lon: -70.25}},
			{ID: "LKVO", Type: "Airport", Ident: "LKVO", Position: airport.LatLon{Lat: 50.2164, Lon: 14.3956}, AltFt: 1007},
		}}
	b, err := in.PLN()
	if err != nil {
		t.Fatal(err)
	}
	out, err := ReadPLN(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	if out.Title != in.Title || out.Rules != "VFR" || out.RouteType != "Direct" || out.CruiseFt != 2500 || out.Departure != "LKPR" || out.Destination != "LKVO" {
		t.Fatalf("plan %+v", out)
	}
	if len(out.Waypoints) != 4 {
		t.Fatalf("%d waypoints", len(out.Waypoints))
	}
	want := in.Waypoints
	want[2].ID, want[2].Type = "My point", "User"
	for i, w := range out.Waypoints {
		x := want[i]
		if w.ID != x.ID || w.Type != x.Type || w.Ident != x.Ident || w.Region != x.Region || w.Airway != x.Airway ||
			math.Abs(w.Position.Lat-x.Position.Lat) > 5e-6 || math.Abs(w.Position.Lon-x.Position.Lon) > 5e-6 || math.Abs(w.AltFt-x.AltFt) > 0.01 {
			t.Errorf("%d: %+v, want %+v", i, w, x)
		}
	}
	if _, err := (&PLNPlan{}).PLN(); err == nil {
		t.Error("empty plan written")
	}
}
