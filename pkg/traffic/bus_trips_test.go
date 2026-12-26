package traffic

import (
	"math"
	"testing"

	"github.com/mrlm-net/simconnect/pkg/airport"
)

// TestBusTrips (#1767–#1770): at an LKPR remote stand a boarding bus with
// a stop and two of the flight's three loads (2 buses) drives to its stop,
// waits there for its load, brings it to the aircraft, waits until it is
// off, goes back to its stop for the third load and home after it. Its
// doors open only standing, it moves only with them closed, and never jumps.
func TestBusTrips(t *testing.T) {
	g := lkprGraph(t)
	l := g.Layout
	prof := ProfileFor("A320").Motion
	stand, ok := -1, false
	for i, p := range l.Parking {
		if !p.IsGate() && p.Size() != airport.StandNone && p.Radius*2 >= prof.SpanMeters {
			stand, ok = i, true
			break
		}
	}
	if !ok {
		t.Fatal("no remote stand at LKPR")
	}
	pose := GroundPose{Position: StandPoint(l.Parking[stand], 0), Heading: l.Parking[stand].Heading}
	near, _ := nearestDepot(l, pose.Position)
	door, found := airport.LatLon{}, false
	for _, i := range l.VehicleDepots() {
		p := l.Parking[i].Position
		if d := localDist(p, pose.Position); d > 250 && d < 1500 && localDist(p, near) > 100 {
			door, found = p, true
			break
		}
	}
	if !found {
		t.Fatal("no depot to stand in for a bus gate")
	}
	c := &tugClient{}
	inj := NewInjector(c)
	b := NewSimObjectBus(c, inj, "FSDT_Cobus_3000", 9002, 0, prof)
	b.Layout = l
	b.SetStop(door, 0)
	b.SetLoads(3, 2, true)
	if n := b.Loads(); n != 2 {
		t.Fatalf("bus 1 of 2 carries %d of 3 loads, want 2", n)
	}
	if err := b.Attach(pose); err != nil {
		t.Fatal(err)
	}
	b.Handle(assignedMsg(9002, 56))
	inj.Handle(groundMsg(DefaultInjectRequestBase+1, 56, 1200, 3))
	var last *GroundPose
	jumped := false
	step := func() {
		t.Helper()
		if err := b.Update(pose, false, 1.0/60); err != nil {
			t.Fatal(err)
		}
		p := b.pose
		if last != nil && !jumped && (localDist(last.Position, p.Position) > 0.5 || math.Abs(math.Remainder(p.Heading-last.Heading, 360)) > 3) {
			jumped = true
			t.Errorf("jumped %.1f m, %.1f° in a frame (%s)", localDist(last.Position, p.Position), math.Abs(math.Remainder(p.Heading-last.Heading, 360)), b.State())
		}
		if d, _ := b.Doors(); d != BusDoorsClosed && (b.arrive != nil || b.away != nil) {
			t.Fatalf("moving with its doors %s", d)
		}
		last = &p
	}
	until := func(what string, done func() bool) {
		t.Helper()
		for i := 0; i < 60*1200 && !done(); i++ {
			step()
		}
		if !done() {
			t.Fatalf("never %s: %s (atBase %v toBase %v arrive %v away %v doors %v wait %.0f s, trip %d, signalled %v)", what, b.State(), b.atBase, b.toBase, b.arrive != nil, b.away != nil, b.doors, b.waitT, b.tripNo(), b.signalled)
		}
	}
	atGate := func() bool { return b.State() == VehicleAtGate }
	until("at its stop", atGate)
	if d := localDist(b.pose.Position, b.stop.Position); d > 1.5 {
		t.Errorf("stopped %.1f m off its stop", d)
	}
	if trip, trips := b.Trip(); trip != 1 || trips != 3 {
		t.Errorf("trip %d of %d, want 1 of 3", trip, trips)
	}
	for range 60 * 10 {
		step()
	}
	if d, _ := b.Doors(); d != BusDoorsOpen || !atGate() {
		t.Fatalf("waiting for its load: doors %s, %s", d, b.State())
	}
	b.Signal(2, "loaded") // the other bus's
	for range 60 * 10 {
		step()
	}
	if !atGate() {
		t.Fatal("left on another bus's load")
	}
	b.Signal(1, "loaded")
	until("at the aircraft", b.Fuelling)
	if d := localDist(b.pose.Position, BusSpotOn(l, 0, pose, prof).Position); d > 1.5 {
		t.Errorf("parked %.1f m off its spot", d)
	}
	b.Signal(1, "empty")
	until("back at its stop", atGate)
	if trip, _ := b.Trip(); trip != 3 {
		t.Errorf("trip %d, want the flight's third", trip)
	}
	b.Signal(3, "loaded")
	until("at the aircraft again", b.Fuelling)
	b.Signal(3, "empty")
	until("home", b.Done)
}

// TestBusTripsOff: without a stop, loads or signals a bus is not in trip
// mode and leaves its aircraft only when told, as before.
func TestBusTripsOff(t *testing.T) {
	b := NewSimObjectBus(nil, nil, "Bus", 1, 0, DefaultMotionProfile())
	if b.ManagesStay() || b.Loads() != 1 {
		t.Fatal("trip mode without being asked")
	}
	if trip, trips := b.Trip(); trip != 0 || trips != 0 {
		t.Errorf("trip %d of %d outside trip mode", trip, trips)
	}
}
