package traffic

import (
	"fmt"
	"strings"
	"testing"

	"github.com/mrlm-net/simconnect/pkg/airport"
)

// fakeVehicleATC clears a request after asks calls and records them.
type fakeVehicleATC struct {
	asks    int
	got     map[string]int
	vacated []string
}

func (f *fakeVehicleATC) Cleared(r VehicleRequest) bool {
	k := fmt.Sprintf("%s %s%s", r.Gate, r.Runway, strings.Join(r.Taxiways, ","))
	f.got[k]++
	return f.got[k] > f.asks
}
func (f *fakeVehicleATC) Vacated(r VehicleRequest) { f.vacated = append(f.vacated, r.Runway) }

// The vehicle routes of real airports: the ones across a runway hold
// short of it and ask to cross; stretches along taxiways are asked for;
// LKPR's depot routes cross no runway (#752).
func TestVehicleGatesOnRealRoutes(t *testing.T) {
	runways, taxiways := 0, 0
	for _, icao := range []string{"LKPR", "EDDF", "EGLL"} {
		l := airportGraph(t, icao).Layout
		for i, p := range l.Parking {
			if i%3 != 0 {
				continue
			}
			d, ok := nearestDepot(l, p.Position)
			if !ok {
				continue
			}
			r, err := l.VehicleRoute(d, p.Position)
			if err != nil {
				continue
			}
			path, err := NewGroundPath(r, tugRoadProfile())
			if err != nil {
				continue
			}
			for _, g := range vehicleGates(l, path) {
				switch g.Gate {
				case GateRunway:
					runways++
					if icao == "LKPR" {
						t.Errorf("LKPR %s: crosses %s", p.Label(), g.Runway)
					}
					// Held outside the runway: the hold point is not on it.
					if rw, on := l.RunwayAt(path.PointAt(g.at), 0); on {
						t.Errorf("%s %s: holds on runway %s", icao, p.Label(), rw.Name())
					}
				case GateTaxiway:
					taxiways++
					if g.end-g.at < VehicleTaxiwayAlongM {
						t.Errorf("%s: a %0.f m taxiway stretch asked for", icao, g.end-g.at)
					}
				}
			}
		}
	}
	if runways < 1 || taxiways < 1 {
		t.Errorf("%d runway and %d taxiway gates on the routes", runways, taxiways)
	}
}

// A vehicle holds at its first gate until ATC clears it, then drives on;
// off the runway it reports vacated.
func TestVehicleHoldsUntilCleared(t *testing.T) {
	l := airportGraph(t, "EGLL").Layout
	var path *GroundPath
	var gates []vehicleGate
	for _, p := range l.Parking {
		d, ok := nearestDepot(l, p.Position)
		if !ok {
			continue
		}
		r, err := l.VehicleRoute(d, p.Position)
		if err != nil {
			continue
		}
		if gp, err := NewGroundPath(r, tugRoadProfile()); err == nil {
			for _, g := range vehicleGates(l, gp) {
				if g.Gate == GateRunway {
					path, gates = gp, vehicleGates(l, gp)
				}
			}
		}
		if path != nil {
			break
		}
	}
	if path == nil {
		t.Fatal("no EGLL vehicle route across a runway")
	}
	atc := &fakeVehicleATC{asks: 5, got: map[string]int{}}
	y := &vehicleYield{self: 7}
	y.SetATC(atc, l, "tug")
	a, b := path.PointAt(0), path.PointAt(5)
	m := NewGroundMoverFrom(path, tugRoadProfile(), localBearing(a, b), 0)
	first := gates[0]
	held := false
	for i := 0; i < 20000 && !m.Pose().Arrived; i++ {
		y.check(m)
		pose := m.Step(0.1)
		if pose.Distance > first.at+1.5 && atc.got[fmt.Sprintf("%s %s%s", first.Gate, first.Runway, strings.Join(first.Taxiways, ","))] <= atc.asks {
			t.Fatalf("passed its first gate (%s at %.0f m) at %.0f m before cleared", first.Gate, first.at, pose.Distance)
		}
		if pose.GroundSpeedKts < 0.2 && pose.Distance > 0 && pose.Distance <= first.at+1 {
			held = true
		}
	}
	if !held || !m.Pose().Arrived {
		t.Errorf("held %v, arrived %v", held, m.Pose().Arrived)
	}
	if len(atc.vacated) == 0 {
		t.Error("crossed a runway, reported nothing")
	}
}

// A vehicle asks for a gate as it comes up to it, never from afar: the
// call is heard when it is about to drive on (not as it sets off).
func TestVehicleAsksWhenNear(t *testing.T) {
	l := airportGraph(t, "EGLL").Layout
	asked := 0
	for _, p := range l.Parking {
		d, ok := nearestDepot(l, p.Position)
		if !ok {
			continue
		}
		r, err := l.VehicleRoute(d, p.Position)
		if err != nil {
			continue
		}
		path, err := NewGroundPath(r, tugRoadProfile())
		if err != nil {
			continue
		}
		gates := vehicleGates(l, path)
		if len(gates) == 0 || gates[0].at < VehicleAskAheadM*2 {
			continue // its first gate near the start: asked at once anyway
		}
		atc := &fakeVehicleATC{asks: 3, got: map[string]int{}}
		y := &vehicleYield{self: 7}
		y.SetATC(atc, l, "tug")
		a, b := path.PointAt(0), path.PointAt(5)
		m := NewGroundMoverFrom(path, tugRoadProfile(), localBearing(a, b), 0)
		first := gates[0]
		k := fmt.Sprintf("%s %s%s", first.Gate, first.Runway, strings.Join(first.Taxiways, ","))
		for i := 0; i < 20000 && !m.Pose().Arrived && atc.got[k] == 0; i++ {
			y.check(m)
			if atc.got[k] > 0 {
				if far := first.at - m.Pose().Distance; far > VehicleAskAheadM+1 {
					t.Fatalf("asked for its first gate %.0f m before it", far)
				}
				asked++
			}
			m.Step(0.1)
		}
		if asked >= 3 {
			break
		}
	}
	if asked == 0 {
		t.Fatal("no EGLL vehicle route with a gate far from its start")
	}
}

// A vehicle starting beside a runway, inside its holding distance, on a
// way that leaves it (a tug backing off the nose of one pushed out next
// to the runway) asks no crossing and reports none vacated: it does not
// cross the runway (VECTOR.PRO #133: at TFFJ the tug of each departure
// pushed onto B asked to cross 10/28, was held at the nose while the
// runway was busy, and the departure waiting for its tug never asked to
// taxi). From the same place onto and across the runway it asks.
func TestVehicleLeavingRunwaySideAsksNothing(t *testing.T) {
	l := airportGraph(t, "LKPR").Layout
	rw := l.Runways[0]
	side := rw.Heading + 90
	at := offsetHeading(rw.Center, side, rw.Width/2+VehicleHoldRunwayM/2) // inside the holding distance
	if _, on := l.RunwayAt(at, VehicleHoldRunwayM); !on {
		t.Fatalf("%s: start %.0f m off the centreline not inside the holding distance", rw.Name(), rw.Width/2+VehicleHoldRunwayM/2)
	}
	ways := []struct {
		name string
		to   airport.LatLon
		asks bool
	}{
		{"backing off, away from the runway", offsetHeading(at, side, 2*VehicleHoldRunwayM), false},
		{"across the runway", offsetHeading(at, side+180, rw.Width+2*VehicleHoldRunwayM), true},
	}
	for _, w := range ways {
		t.Run(w.name, func(t *testing.T) {
			path, err := NewGroundPath([]airport.LatLon{at, w.to}, tugProfile())
			if err != nil {
				t.Fatal(err)
			}
			if gs := vehicleGates(l, path); len(gs) == 0 || gs[0].Gate != GateRunway || gs[0].at >= vehicleGateStep {
				t.Fatalf("gates %+v: want a runway gate where it starts", gs)
			}
			atc := &fakeVehicleATC{got: map[string]int{}} // each gate cleared as asked
			y := &vehicleYield{self: 7}
			y.SetATC(atc, l, "tug")
			m := NewGroundMoverFrom(path, tugProfile(), localBearing(at, w.to), 0)
			for i := 0; i < 5000 && !m.Pose().Arrived; i++ {
				y.check(m)
				m.Step(0.1)
			}
			if !m.Pose().Arrived {
				t.Fatalf("not at the end of its way: %+v", m.Pose())
			}
			asked := atc.got[fmt.Sprintf("%s %s", GateRunway, rw.Name())] > 0
			if asked != w.asks {
				t.Errorf("asked to cross %s: %v, want %v", rw.Name(), asked, w.asks)
			}
			if vacated := len(atc.vacated) > 0; vacated != w.asks {
				t.Errorf("reported vacated %v, want %v", atc.vacated, w.asks)
			}
		})
	}
}
