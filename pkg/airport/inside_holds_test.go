package airport

import (
	"math"
	"testing"

	"github.com/mrlm-net/simconnect/pkg/types"
)

// holdsGraph is runway 09/27, 1000 m and 20 m wide, with B leaving it at
// its middle south to a holding point 34 m from the centreline, C 300 m
// east of it to one 30 m out, and an ILS critical area hold on C 15 m
// out (made up, VECTOR.PRO #133). It returns B's and C's holds too.
func holdsGraph(t *testing.T) (g *Graph, holdB, holdC NodeID) {
	t.Helper()
	raw := RawAirport{ICAO: "ZZHD", Latitude: 50, Longitude: 14,
		Runways: []RawRunway{{Latitude: 50, Longitude: 14, Heading: 90, Length: 1000, Width: 20, PrimaryNumber: 9, SecondaryNumber: 27}}}
	point := func(kind types.SIMCONNECT_FACILITY_TAXI_POINT_TYPE, x, z float64) int32 {
		raw.TaxiPoints = append(raw.TaxiPoints, RawTaxiPoint{Type: int32(kind), BiasX: float32(x), BiasZ: float32(z)})
		return int32(len(raw.TaxiPoints) - 1)
	}
	path := func(kind types.SIMCONNECT_FACILITY_TAXI_PATH_TYPE, pts ...int32) {
		for i := 1; i < len(pts); i++ {
			p := RawTaxiPath{Type: int32(kind), Width: 18, Start: pts[i-1], End: pts[i]}
			if kind == types.SIMCONNECT_FACILITY_TAXI_PATH_TYPE_RUNWAY {
				p.RunwayNumber, p.Width = 9, 20
			}
			raw.TaxiPaths = append(raw.TaxiPaths, p)
		}
	}
	normal, hold, ils := types.SIMCONNECT_FACILITY_TAXI_POINT_TYPE_NORMAL, types.SIMCONNECT_FACILITY_TAXI_POINT_TYPE_HOLD_SHORT, types.SIMCONNECT_FACILITY_TAXI_POINT_TYPE_ILS_HOLD_SHORT
	w, b, c, e := point(normal, -500, 0), point(normal, 0, 0), point(normal, 300, 0), point(normal, 500, 0)
	path(types.SIMCONNECT_FACILITY_TAXI_PATH_TYPE_RUNWAY, w, b, c, e)
	hb, hc := point(hold, 0, -34), point(hold, 300, -30)
	path(types.SIMCONNECT_FACILITY_TAXI_PATH_TYPE_TAXI, b, point(normal, 0, -20), hb, point(normal, 0, -60))
	path(types.SIMCONNECT_FACILITY_TAXI_PATH_TYPE_TAXI, c, point(ils, 300, -15), hc, point(normal, 300, -60))
	l, err := BuildLayout(raw)
	if err != nil {
		t.Fatal(err)
	}
	if g, err = BuildGraph(l); err != nil {
		t.Fatal(err)
	}
	return g, NodeID(hb), NodeID(hc)
}

// at is the point x m east and z m north of the field's reference.
func at(x, z float64) LatLon {
	return LatLon{Lat: 50 + z/111320, Lon: 14 + x/(111320*math.Cos(50*math.Pi/180))}
}

// TestNearerThanHolds (VECTOR.PRO #133): a place is inside a runway's
// holding points when it is nearer the runway than the nearest of them
// (C's, 30 m; the ILS critical area hold, 15 m, does not count), its
// centreline between the thresholds or a threshold beyond its ends; past
// a holding point when nearer the runway than that one (B's, 34 m).
func TestNearerThanHolds(t *testing.T) {
	g, holdB, holdC := holdsGraph(t)
	for _, tc := range []struct {
		name   string
		p      LatLon
		inside bool
	}{
		{"on the runway", at(100, 5), true},
		{"on B, 25 m out", at(0, -25), true},
		{"on B, 32 m out: nearer than B's hold, not C's", at(0, -32), false},
		{"on the apron, 60 m out", at(0, -60), false},
		{"20 m past 27's threshold", at(520, 0), true},
		{"40 m past 27's threshold", at(540, 0), false},
	} {
		if got := g.NearerThanHolds(tc.p); got != tc.inside {
			t.Errorf("%s: inside the holding points %v, want %v", tc.name, got, tc.inside)
		}
	}
	for _, tc := range []struct {
		name string
		hold NodeID
		p    LatLon
		past bool
	}{
		{"32 m out, past B's hold", holdB, at(0, -32), true},
		{"36 m out, behind B's hold", holdB, at(0, -36), false},
		{"28 m out, past C's hold", holdC, at(300, -28), true},
		{"40 m out, behind C's hold", holdC, at(300, -40), false},
		{"no hold", NodeID(0), at(0, -32), false},
	} {
		if got := g.PastHold(tc.hold, tc.p); got != tc.past {
			t.Errorf("%s: past %v, want %v", tc.name, got, tc.past)
		}
	}
}
