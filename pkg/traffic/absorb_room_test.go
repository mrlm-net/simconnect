package traffic

import (
	"errors"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
)

// TestCanLoseTime (VECTOR.PRO #133, #135 a): an arrival that came onto
// its procedure with none of its STAR left before the final part (put at
// its STAR's last fix) cannot be made to lose time, and says so for good,
// whatever approach asks; one flying its STAR can, and still counts as
// able on its last leg (it had the STAR to lose time on).
func TestCanLoseTime(t *testing.T) {
	g := lkprGraph(t)
	route, err := lkprProcedures(t).Arrival("06", "GOLOP")
	if err != nil {
		t.Fatal(err)
	}
	start := func(proc []airport.NavPoint) *ArrivalController {
		ec := &eventClient{}
		ctl := NewArrivalController(NewFleet(ec), ArrivalWithInjector(NewInjector(ec)))
		c22, _ := g.Layout.ParkingIndex("C22")
		if err := ctl.Start(ArrivalRequest{Graph: g, Runway: "06", Parking: c22, Model: "FSLTL A320 Air France SL", Tail: "CSA8",
			InjectApproach: true, Procedure: proc}); err != nil {
			t.Fatal(err)
		}
		go func() {
			for range ctl.Events() {
			}
		}()
		ctl.Handle(assignedMsg(DefaultArrivalRequestBase, 77))
		ctl.Handle(arrivalPositionMsg(DefaultArrivalRequestBase+arrReqMonitor, 77, proc[0].Position, 9000, 90, 250, false))
		return ctl
	}
	whole := start(route)
	if !whole.CanLoseTime() {
		t.Fatal("at the start of its STAR: cannot lose time")
	}
	if _, err := whole.AbsorbDelay(2 * time.Minute); err != nil {
		t.Fatalf("at the start of its STAR: %v", err)
	}
	end := start(route[len(route)-1:])
	if _, err := end.AbsorbDelay(2 * time.Minute); !errors.Is(err, ErrNotOnProcedure) {
		t.Fatalf("put at its STAR's last fix: absorbed (%v)", err)
	}
	if end.CanLoseTime() {
		t.Error("put at its STAR's last fix: can lose time")
	}
	if end.CanLoseTime() {
		t.Error("asked again: can lose time")
	}
}

// TestCanLoseTimeNoSTAR (#1728, VECTOR.PRO #133): an arrival with no STAR
// at all, put on its injected approach, can still be made to lose time
// (its final speed and dog-leg, finalSpeedForGap): not counted fixed, or
// the gap for a departure off the other end went and the departure waited
// for it (XDEC, TestDeclaredFieldTypes jetBoth).
func TestCanLoseTimeNoSTAR(t *testing.T) {
	g := lkprGraph(t)
	route, err := lkprProcedures(t).Arrival("06", "GOLOP")
	if err != nil {
		t.Fatal(err)
	}
	ec := &eventClient{}
	ctl := NewArrivalController(NewFleet(ec), ArrivalWithInjector(NewInjector(ec)))
	c22, _ := g.Layout.ParkingIndex("C22")
	if err := ctl.Start(ArrivalRequest{Graph: g, Runway: "06", Parking: c22, Model: "FSLTL A320 Air France SL", Tail: "CSA9", InjectApproach: true}); err != nil {
		t.Fatal(err)
	}
	go func() {
		for range ctl.Events() {
		}
	}()
	ctl.Handle(assignedMsg(DefaultArrivalRequestBase, 78))
	ctl.Handle(arrivalPositionMsg(DefaultArrivalRequestBase+arrReqMonitor, 78, route[len(route)-1].Position, 5000, 60, 220, false))
	for i := 0; i < 2; i++ {
		if !ctl.CanLoseTime() {
			t.Fatalf("no STAR, on its injected approach (asked %d): cannot lose time", i+1)
		}
	}
}
