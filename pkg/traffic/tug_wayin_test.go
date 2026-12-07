package traffic

import (
	"testing"

	"github.com/mrlm-net/simconnect/pkg/airport"
)

// TestTugWayInBounded (VECTOR.PRO #99, #105): a tug's way in is never
// longer than TugWayInMaxMeters (and its last turn onto the nose): from a
// depot further along the roads it appears on its way in and says so
// (KJFK: 25 tugs' depots for 242 stands, up to 4 km of road); from a near
// one it drives the whole way (LKPR: none further than 802 m).
func TestTugWayInBounded(t *testing.T) {
	for _, c := range []struct {
		icao    string
		bounded bool
	}{{"KJFK", true}, {"LKPR", false}} {
		l := airportGraph(t, c.icao).Layout
		prof := MotionProfileFor("A320")
		bounded, whole := 0, 0
		for _, p := range l.Parking {
			if p.Size() == airport.StandNone || p.Radius*2 < prof.SpanMeters {
				continue
			}
			cl := &tugClient{}
			tug := NewSimObjectTug(cl, NewInjector(cl), DefaultTugTitle, 9001, prof)
			tug.Layout = l
			pose := GroundPose{Position: StandPoint(p, prof.RefAheadMeters), Heading: p.Heading}
			if err := tug.Attach(pose); err != nil || tug.inPath == nil {
				continue
			}
			// Its way along the roads, the last turn onto the nose aside.
			if n := tug.inPath.Length(); n > TugWayInMaxMeters+150 {
				t.Errorf("%s %s: way in %.0f m", c.icao, p.Label(), n)
			}
			if tug.WayInBounded() {
				bounded++
			} else {
				whole++
			}
		}
		t.Logf("%s: %d tugs from their depot, %d appeared on their way in", c.icao, whole, bounded)
		if whole+bounded == 0 || (bounded > 0) != c.bounded {
			t.Errorf("%s: %d bounded, %d whole", c.icao, bounded, whole)
		}
	}
}

// TestLastOf: the last meters of a route, from a point on it.
func TestLastOf(t *testing.T) {
	a := airport.LatLon{Lat: 50, Lon: 14}
	b := offsetHeading(a, 90, 600)
	c := offsetHeading(b, 0, 900)
	got, ok := lastOf([]airport.LatLon{a, b, c}, 1000)
	if !ok || len(got) != 3 || localDist(got[0], b) < 99 || localDist(got[0], b) > 101 || got[2] != c {
		t.Fatalf("lastOf: %v %v", got, ok)
	}
	if _, ok := lastOf([]airport.LatLon{a, b}, 1000); ok {
		t.Error("a 600 m route cut to 1000 m")
	}
}
