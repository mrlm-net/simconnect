package traffic

import (
	"testing"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/types"
)

// holdsField is a made-up field shaped as TFFJ's B (VECTOR.PRO #133):
// runway 09/27, 640 m and 20 m wide; B leaves it 14 m east of the middle
// and bends south to its holding point 34 m from the centreline, on to a
// junction with the apron lane 47 m out; a stand south of the lane, 60 m
// east of B, faces east, its lead-in off the lane. A departure to 27 holds
// short on B.
func holdsField(t *testing.T) *airport.Graph {
	t.Helper()
	raw := airport.RawAirport{ICAO: "ZZPH", Latitude: 18, Longitude: -63,
		Runways: []airport.RawRunway{{Latitude: 18, Longitude: -63, Heading: 90, Length: 640, Width: 20, PrimaryNumber: 9, SecondaryNumber: 27}}}
	point := func(kind types.SIMCONNECT_FACILITY_TAXI_POINT_TYPE, x, z float64) int32 {
		raw.TaxiPoints = append(raw.TaxiPoints, airport.RawTaxiPoint{Type: int32(kind), BiasX: float32(x), BiasZ: float32(z)})
		return int32(len(raw.TaxiPoints) - 1)
	}
	path := func(kind types.SIMCONNECT_FACILITY_TAXI_PATH_TYPE, name uint32, pts ...int32) {
		for i := 1; i < len(pts); i++ {
			p := airport.RawTaxiPath{Type: int32(kind), Width: 15, Start: pts[i-1], End: pts[i], NameIndex: name}
			if kind == types.SIMCONNECT_FACILITY_TAXI_PATH_TYPE_RUNWAY {
				p.RunwayNumber, p.Width = 9, 20
			}
			raw.TaxiPaths = append(raw.TaxiPaths, p)
		}
	}
	n := types.SIMCONNECT_FACILITY_TAXI_POINT_TYPE_NORMAL
	w, rb, e := point(n, -320, 0), point(n, 14, 0), point(n, 320, 0)
	path(types.SIMCONNECT_FACILITY_TAXI_PATH_TYPE_RUNWAY, 0, w, rb, e)
	j := point(n, 18, -47)
	path(types.SIMCONNECT_FACILITY_TAXI_PATH_TYPE_TAXI, 1, rb, point(n, 4, -3.5), point(n, -4, -11), point(n, -7, -19), point(n, -4, -28),
		point(types.SIMCONNECT_FACILITY_TAXI_POINT_TYPE_HOLD_SHORT, 0, -34), point(n, 7, -41), j)
	lead := point(n, 60, -46)
	path(types.SIMCONNECT_FACILITY_TAXI_PATH_TYPE_TAXI, 0, j, point(n, 36, -47), lead, point(n, 93, -45), point(n, 152, -44))
	path(types.SIMCONNECT_FACILITY_TAXI_PATH_TYPE_TAXI, 0, j, point(n, 3, -49), point(n, -7, -55))
	raw.Parking = []airport.RawParking{{Name: 1, Number: 2, Type: 3, Heading: 86, Radius: 12, BiasX: 61, BiasZ: -63}}
	raw.TaxiPaths = append(raw.TaxiPaths, airport.RawTaxiPath{Type: int32(types.SIMCONNECT_FACILITY_TAXI_PATH_TYPE_PARKING), Width: 15, Start: lead, End: 0})
	raw.TaxiNames = []string{"", "B"}
	l, err := airport.BuildLayout(raw)
	if err != nil {
		t.Fatal(err)
	}
	g, err := airport.BuildGraph(l)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// TestPushEndsBehindHolds (VECTOR.PRO #133): a push never ends with any
// of the aircraft past a runway holding point. At TFFJ the push from 2P,
// the cheapest by its taxi to the holding point it was routed to, ended
// on B 3 m past the holding point of 10/28, the tail 10 m from the
// runway's edge; the departure then taxied back to the holding point,
// and stood on the way off the runway the arrivals were given.
func TestPushEndsBehindHolds(t *testing.T) {
	g := holdsField(t)
	const model = "FSLTL DHC6 WIA Winair"
	pp, err := PlanPush(TaxiRequest{Graph: g, Parking: 0, Runway: "27", Model: model})
	if err != nil {
		t.Fatal(err)
	}
	prof := MotionProfileFor(model)
	body := map[string]airport.LatLon{
		"nose gear": pp.Pose,
		"tail":      offsetHeading(pp.Pose, pp.Heading+180, prof.WheelbaseMeters+prof.TailMeters),
	}
	var hold airport.NodeID = -1
	for _, n := range g.Nodes {
		if n.Kind == airport.NodeHoldShort {
			hold = n.ID
		}
	}
	for what, p := range body {
		if g.PastHold(hold, p) || g.NearerThanHolds(p) {
			t.Errorf("push to %+v facing %.0f: its %s past the holding point", pp.Pose, pp.Heading, what)
		}
	}
}

// TestPushNotAcrossRunway (VECTOR.PRO #133): a push does not pass inside a
// runway's holding points (at TFFJ one from 17N, north of 10/28, was
// pushed across it to a lane south of it); one from a stand that is itself
// inside them may.
func TestPushNotAcrossRunway(t *testing.T) {
	g := holdsField(t)
	o := airport.LatLon{Lat: 18, Lon: -63}
	at := func(x, z float64) airport.LatLon { return offsetHeading(offsetHeading(o, 90, x), 0, z) }
	for _, tc := range []struct {
		name    string
		pts     []airport.LatLon
		crosses bool
	}{
		{"north of the runway, along it", []airport.LatLon{at(100, 70), at(60, 60), at(20, 60)}, false},
		{"from the north across to the south", []airport.LatLon{at(100, 70), at(80, 0), at(60, -60)}, true},
		{"south, behind the holding point", []airport.LatLon{at(61, -63), at(40, -50), at(10, -47)}, false},
		{"from inside the holding points out", []airport.LatLon{at(100, 15), at(100, 60)}, false},
	} {
		if got := crossesHolds(g, tc.pts[0], tc.pts); got != tc.crosses {
			t.Errorf("%s: crosses %v, want %v", tc.name, got, tc.crosses)
		}
	}
}
