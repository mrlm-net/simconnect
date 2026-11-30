package traffic

import (
	"errors"
	"strings"
	"testing"

	"github.com/mrlm-net/simconnect/pkg/calc"
)

// Direct to a fix by name (the controller's "proceed direct PR523"): a
// named fix ahead on its route, said in any case; a fix behind it or not on
// its route is refused, and the route stays as it was.
func TestArrivalDirectToFix(t *testing.T) {
	g := lkprGraph(t)
	route, err := lkprProcedures(t).Arrival("06", "VLM")
	if err != nil {
		t.Fatal(err)
	}
	start := func() *ArrivalController {
		ec := &eventClient{}
		ctl := NewArrivalController(NewFleet(ec), ArrivalWithInjector(NewInjector(ec)))
		c22, _ := g.Layout.ParkingIndex("C22")
		if err := ctl.Start(ArrivalRequest{Graph: g, Runway: "06", Parking: c22, Model: "FSLTL A320 Air France SL", Tail: "OKYDV",
			InjectApproach: true, Procedure: route}); err != nil {
			t.Fatal(err)
		}
		go func() {
			for range ctl.Events() {
			}
		}()
		ctl.Handle(assignedMsg(DefaultArrivalRequestBase, 77))
		hdg := calc.BearingDegrees(route[0].Position.Lat, route[0].Position.Lon, route[1].Position.Lat, route[1].Position.Lon)
		ctl.Handle(arrivalPositionMsg(DefaultArrivalRequestBase+arrReqMonitor, 77, route[0].Position, 9000, hdg, 250, false))
		return ctl
	}
	var names []string
	for _, n := range route {
		if n.Ident != "" {
			names = append(names, n.Ident)
		}
	}
	if len(names) < 4 {
		t.Fatalf("VLM arrival 06: named fixes %v", names)
	}
	// Two fixes on: direct there, said in lower case, answered as the route
	// spells it.
	target := names[2]
	ctl := start()
	before := len(ctl.ProcedureRoute())
	fix, err := ctl.DirectToFix(strings.ToLower(target))
	if err != nil || fix != target {
		t.Fatalf("direct %s: %q %v (route %v)", target, fix, err, names)
	}
	if after := len(ctl.ProcedureRoute()); after >= before {
		t.Errorf("direct %s: route %d points, was %d: nothing cut", target, after, before)
	}
	// Not a fix of its route.
	if _, err := start().DirectToFix("NOSUCH"); !errors.Is(err, ErrFixNotAhead) {
		t.Errorf("NOSUCH: %v, want ErrFixNotAhead", err)
	}
	// Behind it now: a fix before the one it went direct to.
	n := len(ctl.ProcedureRoute())
	if _, err := ctl.DirectToFix(names[1]); !errors.Is(err, ErrFixNotAhead) {
		t.Errorf("%s behind it: %v, want ErrFixNotAhead", names[1], err)
	}
	if len(ctl.ProcedureRoute()) != n {
		t.Errorf("refused, yet the route changed")
	}
}
