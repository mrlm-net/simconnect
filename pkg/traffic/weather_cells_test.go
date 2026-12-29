package traffic

import (
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
)

// north is a point nm north of p (south when negative).
func north(p airport.LatLon, nm float64) airport.LatLon {
	lat, lon := calc.DisplaceByHeading(p.Lat, p.Lon, 0, nm*1852)
	return airport.LatLon{Lat: lat, Lon: lon}
}

func east(p airport.LatLon, nm float64) airport.LatLon {
	lat, lon := calc.DisplaceByHeading(p.Lat, p.Lon, 90, nm*1852)
	return airport.LatLon{Lat: lat, Lon: lon}
}

// minDistNM is the least distance of a path from c.
func minDistNM(path []airport.LatLon, c airport.LatLon) float64 {
	best := math.Inf(1)
	pl := newWxPlane(c)
	for i := 0; i+1 < len(path); i++ {
		ax, ay := pl.xy(path[i])
		bx, by := pl.xy(path[i+1])
		d, _ := segDistNM(ax, ay, bx, by)
		best = math.Min(best, d)
	}
	return best
}

// TestWxRouteHit: a route through a cell meets it where it comes within the
// radius and margin; one past it, flown over high above its top, or
// beside it does not.
func TestWxRouteHit(t *testing.T) {
	c := airport.LatLon{Lat: 50, Lon: 14}
	cell := WxCell{ID: "A", Center: c, RadiusNM: 4, TopFt: 30000}
	m := func(WxCell) float64 { return 5 }
	pos := north(c, -50)
	route := []airport.LatLon{north(c, -20), north(c, 0), north(c, 20), north(c, 40)}
	h, ok := WxRouteHit(pos, route, nil, []WxCell{cell}, m)
	if !ok {
		t.Fatal("no hit")
	}
	if math.Abs(h.AheadNM-41) > 0.2 {
		t.Errorf("ahead %.2f NM, want 41", h.AheadNM)
	}
	if h.Exit != 2 || math.Abs(h.ExitNM-70) > 0.2 {
		t.Errorf("exit %d at %.1f NM, want 2 at 70", h.Exit, h.ExitNM)
	}
	if _, ok := WxRouteHit(pos, route, []float64{36000, 36000, 36000, 36000, 36000}, []WxCell{cell}, m); ok {
		t.Error("met flown 6000 ft over its top")
	}
	if _, ok := WxRouteHit(pos, route, []float64{33000, 33000, 33000, 33000, 33000}, []WxCell{cell}, m); !ok {
		t.Error("not met 3000 ft over its top")
	}
	beside := []airport.LatLon{east(north(c, -20), 10), east(north(c, 20), 10)}
	if _, ok := WxRouteHit(east(pos, 10), beside, nil, []WxCell{cell}, m); ok {
		t.Error("met 10 NM beside it (radius and margin 9)")
	}
}

// TestWxSidesClear: both ways round keep outside the radius and the margin
// all along, left of track west of a cell ahead to the north, right east.
func TestWxSidesClear(t *testing.T) {
	c := airport.LatLon{Lat: 50, Lon: 14}
	cell := WxCell{ID: "A", Center: c, RadiusNM: 4}
	pos, rejoin := north(c, -30), north(c, 25)
	l, r, ok := WxSides(pos, rejoin, cell, 5)
	if !ok {
		t.Fatal("no way round")
	}
	for _, d := range []WxDetour{l, r} {
		path := append(append([]airport.LatLon{pos}, d.Via...), rejoin)
		if got := minDistNM(path, c); got < 9 {
			t.Errorf("%s: %.2f NM from the centre, want ≥ 9", d.Side, got)
		}
		if d.LengthNM <= d.DirectNM || d.LengthNM > d.DirectNM*1.3 {
			t.Errorf("%s: %.1f NM round, %.1f direct", d.Side, d.LengthNM, d.DirectNM)
		}
		for _, p := range d.Via {
			if (p.Lon < c.Lon) != (d.Side == "left") {
				t.Errorf("%s side point %+v on the other side", d.Side, p)
			}
		}
	}
	if _, _, ok := WxSides(north(c, -5), rejoin, cell, 5); ok {
		t.Error("a way round from inside the margin")
	}
}

// TestPlanWxDetourUpwind: the upwind side (Airbus SF#22), unless the other
// meets another cell; in a calm the shorter.
func TestPlanWxDetourUpwind(t *testing.T) {
	c := airport.LatLon{Lat: 50, Lon: 14}
	cell := WxCell{ID: "A", Center: c, RadiusNM: 4}
	pos, rejoin := north(c, -30), east(north(c, 25), 3)
	cells := []WxCell{cell}
	m := func(WxCell) float64 { return 5 }
	clear := func(p []airport.LatLon) bool { return !WxPathHits(p, cells, m) }
	if d, ok := PlanWxDetour(pos, rejoin, cell, 5, 270, 20, clear); !ok || d.Side != "left" || !d.Upwind {
		t.Errorf("west wind: %s upwind %v, want left", d.Side, d.Upwind)
	}
	if d, ok := PlanWxDetour(pos, rejoin, cell, 5, 90, 20, clear); !ok || d.Side != "right" {
		t.Errorf("east wind: %s, want right", d.Side)
	}
	if d, ok := PlanWxDetour(pos, rejoin, cell, 5, 270, 2, clear); !ok || d.Side != "right" {
		t.Errorf("calm: %s, want the shorter right", d.Side)
	}
	// Another cell west: right round, upwind or not.
	cells = append(cells, WxCell{ID: "B", Center: east(c, -14), RadiusNM: 3})
	if d, ok := PlanWxDetour(pos, rejoin, cell, 5, 270, 20, clear); !ok || d.Side != "right" {
		t.Errorf("cell to the west: %s, want right", d.Side)
	}
	// Both sides blocked: none.
	cells = append(cells, WxCell{ID: "C", Center: east(c, 14), RadiusNM: 3})
	if _, ok := PlanWxDetour(pos, rejoin, cell, 5, 270, 20, clear); ok {
		t.Error("a way round between three cells")
	}
}

// TestWxCellMoved: a cell drifts with its motion.
func TestWxCellMoved(t *testing.T) {
	c := WxCell{Center: airport.LatLon{Lat: 50, Lon: 14}, RadiusNM: 3, MoveDirTrue: 90, MoveKts: 30}
	m := c.Moved(30 * time.Minute)
	if d := calc.HaversineNM(c.Center.Lat, c.Center.Lon, m.Center.Lat, m.Center.Lon); math.Abs(d-15) > 0.05 {
		t.Errorf("moved %.2f NM in 30 min at 30 kt", d)
	}
	if m.Center.Lon <= c.Center.Lon {
		t.Error("not east")
	}
	if s := (WxCell{Center: c.Center}).Moved(time.Hour); s.Center != c.Center {
		t.Error("a still cell moved")
	}
}

// TestGenerateWxSeeded: the same seed, the same weather; another seed or
// airport, other weather; the levels scale it.
func TestGenerateWxSeeded(t *testing.T) {
	f := airport.LatLon{Lat: 50.1, Lon: 14.26}
	a := GenerateWx(42, WxStandard, "LKPR", f, 240, 15)
	if b := GenerateWx(42, WxStandard, "lkpr", f, 240, 15); !reflect.DeepEqual(a, b) {
		t.Errorf("the same seed: %+v and %+v", a, b)
	}
	if b := GenerateWx(43, WxStandard, "LKPR", f, 240, 15); reflect.DeepEqual(a, b) {
		t.Error("another seed, the same weather")
	}
	if len(a.Cells) != 2 {
		t.Errorf("standard: %d cells", len(a.Cells))
	}
	for _, c := range a.Cells {
		d := calc.HaversineNM(f.Lat, f.Lon, c.Center.Lat, c.Center.Lon)
		if d < 19.9 || d > 60.1 || c.RadiusNM < 4 || c.RadiusNM > 8 || c.MoveDirTrue != 60 || !strings.HasPrefix(c.ID, "LKPR-") {
			t.Errorf("cell %+v %.0f NM out", c, d)
		}
	}
	fogs := 0
	for s := uint64(1); s <= 200; s++ {
		if g := GenerateWx(s, WxFun, "LKPR", f, 240, 15); len(g.Cells) != 1 || g.RVRM != 0 {
			t.Fatalf("fun, seed %d: %d cells, RVR %v", s, len(g.Cells), g.RVRM)
		}
		if g := GenerateWx(s, WxSimulation, "LKPR", f, 240, 15); g.RVRM > 0 {
			fogs++
		}
	}
	if fogs < 40 || fogs > 100 {
		t.Errorf("simulation fog in %d of 200", fogs)
	}
}
