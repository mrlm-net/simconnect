package traffic

import (
	"errors"
	"math"
	"testing"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
)

// TestArrivalDeviateVia: round a cell on its VLM STAR to LKPR 24 the arrival
// flies the way round, then its route from the fix it rejoins at; its plan
// (what the sequence and the conflict watch read) is that way, clear of the
// cell; nothing climbs; a fix not ahead is refused and nothing changes.
func TestArrivalDeviateVia(t *testing.T) {
	ctl, route := lkprArrivalAt(t, "24", nil, 9000, math.NaN())
	fixes := ctl.FixesAhead()
	if len(fixes) < 3 {
		t.Fatalf("fixes ahead: %v", fixes)
	}
	// A cell on the longest leg between two fixes ahead.
	at := map[string]airport.LatLon{}
	for _, p := range route {
		if p.Ident != "" {
			at[p.Ident] = p.Position
		}
	}
	k, long := 1, 0.0
	for i := 1; i+1 < len(fixes); i++ {
		a, b := at[fixes[i]], at[fixes[i+1]]
		if d := calc.HaversineNM(a.Lat, a.Lon, b.Lat, b.Lon); d > long {
			k, long = i, d
		}
	}
	a, b := at[fixes[k]], at[fixes[k+1]]
	cell := WxCell{ID: "A", Center: airport.LatLon{Lat: (a.Lat + b.Lat) / 2, Lon: (a.Lon + b.Lon) / 2}, RadiusNM: 1}
	m := 1.0
	if long < 2*(cell.RadiusNM+m)*wxClearExtra*1.1+1 {
		t.Skipf("the longest leg is %.1f NM: too short for a cell", long)
	}
	rejoin := fixes[k+1]
	pos := ctl.last.Position
	det, ok := PlanWxDetour(pos, b, cell, m, 240, 10, nil)
	if !ok {
		t.Fatal("no way round")
	}
	before := len(ctl.corners)
	if err := ctl.DeviateVia(det.Via, "NOSUCH"); !errors.Is(err, ErrFixNotAhead) {
		t.Fatalf("a fix not ahead: %v", err)
	}
	if len(ctl.corners) != before {
		t.Fatal("refused, yet the route changed")
	}
	if err := ctl.DeviateVia(det.Via, rejoin); err != nil {
		t.Fatal(err)
	}
	if got := ctl.cornerName(len(det.Via)); got != rejoin {
		t.Errorf("rejoins at %q, want %s", got, rejoin)
	}
	plan := ctl.ProcedurePlan()
	var path []airport.LatLon
	alt := math.Inf(1)
	for _, p := range plan {
		path = append(path, p.Position)
		if p.AltFt > 0 {
			if p.AltFt > alt+1 {
				t.Errorf("climbs to %.0f ft after %.0f", p.AltFt, alt)
			}
			alt = math.Min(alt, p.AltFt)
		}
	}
	if WxPathHits(append([]airport.LatLon{pos}, path...), []WxCell{cell}, func(WxCell) float64 { return m }) {
		t.Error("its plan crosses the cell")
	}
	if got := ctl.FixesAhead(); len(got) == 0 || got[0] != rejoin {
		t.Errorf("fixes ahead now %v, want from %s", got, rejoin)
	}
}
