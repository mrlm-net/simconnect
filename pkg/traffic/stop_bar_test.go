package traffic

import (
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/calc"
)

// TestTaxiControllerStopBar (#1765): a departure cleared to its runway
// stops short of a lit stop bar on its way (HoldAtStopBar), HoldShortStopMeters
// before it; a taxi clearance given again does not lift it, only
// ClearStopBar does, and it goes on to hold short of its runway.
func TestTaxiControllerStopBar(t *testing.T) {
	ctl, _, run, now := injectedDeparture(t, TaxiRequest{HoldForClearances: true})
	if !run(TaxiAwaitingPushback, 60*60) {
		t.Fatal(ctl.State())
	}
	ctl.ClearPushback()
	if !run(TaxiAwaitingTaxi, 60*600) {
		t.Fatal(ctl.State())
	}
	route := ctl.Route()
	bar := route.Nodes[len(route.Nodes)/2]
	if err := ctl.HoldAtStopBar(bar); err != ErrNotTaxiing {
		t.Errorf("before the taxi: %v, want ErrNotTaxiing", err)
	}
	ctl.ClearToTaxi()
	if !run(TaxiTaxiing, 60*600) {
		t.Fatal(ctl.State())
	}
	if err := ctl.HoldAtStopBar(bar); err != nil {
		t.Fatal(err)
	}
	stopped := func() float64 {
		t.Helper()
		last := -1.0
		for i := 0; i < 60*600; i++ {
			run(TaxiComplete, 1)
			p := ctl.mover.Pose()
			if p.Stopped && p.Distance == last {
				break
			}
			last = p.Distance
		}
		pose := ctl.mover.Pose()
		nose := NoseGear(pose.Position, pose.Heading, DefaultMotionProfile())
		want := ctl.req.Graph.Nodes[bar].Position
		return calc.HaversineMeters(nose.Lat, nose.Lon, want.Lat, want.Lon)
	}
	if d := stopped(); d < HoldShortStopMeters-3 || d > HoldShortStopMeters+3 {
		t.Errorf("nose gear %.1f m from the stop bar, want about %.0f", d, HoldShortStopMeters)
	}
	at := ctl.mover.Pose().Distance
	ctl.ClearToTaxi() // the clearance again: the crew still waits for the light
	*now = now.Add(time.Minute)
	run(TaxiComplete, 60*20)
	if ctl.mover.Pose().Distance != at {
		t.Fatal("moved past the lit stop bar on a taxi clearance")
	}
	ctl.ClearStopBar()
	if !run(TaxiHoldingShort, 60*900) || ctl.last.HoldingShortOf != ctl.runway.Name() {
		t.Fatalf("state %v (%s), want holding short of the runway", ctl.State(), ctl.last.HoldingShortOf)
	}
	if err := ctl.HoldAtStopBar(route.Nodes[1]); err == nil {
		t.Error("a stop bar behind the aircraft was accepted")
	}
}
