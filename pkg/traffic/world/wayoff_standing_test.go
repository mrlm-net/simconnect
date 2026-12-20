package world

import (
	"testing"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// plainArrival is an arrival planned off by an exit ahead with no other
// exit clear of what stands on its way off (PlanWayOff finds none).
type plainArrival struct {
	staleArrival
}

func (a *plainArrival) Plan() *traffic.ArrivalPlan { return &traffic.ArrivalPlan{} }

func (a *plainArrival) PlanWayOff(int, []airport.Occupied) func() bool {
	if a.during != nil {
		a.during()
		a.during = nil
	}
	return nil
}

// standingCase is an aircraft of TestExitWayOffSeesStanding.
type standingCase struct {
	name     string
	dep      traffic.TaxiState
	arr      traffic.ArrivalState
	onStand  bool   // where its stand is
	stopped  string // stoppedBy
	other    bool   // at another field
	standing bool   // its place taken
}

// TestExitWayOffSeesStanding (VECTOR.PRO #133): an arrival off by an exit
// ahead keeps that exit clear of every aircraft standing on the ground
// off its stand, not only of the departures holding short (#1719): at
// TFFJ one pushed back onto B waiting for its tug, and an arrival off by
// B stopped behind the departures queued for C, stood on B, and the next
// arrival off by B stopped on the runway at B's mouth for good. Not of
// one boarding or waiting on its stand, one taxiing on, one on its
// landing roll, or one at another field.
func TestExitWayOffSeesStanding(t *testing.T) {
	g, err := airport.BuildGraph(lkprLayout(t))
	if err != nil {
		t.Fatal(err)
	}
	const model = "FSLTL_A320_LYX"
	cases := []standingCase{
		{name: "departure holding short", dep: traffic.TaxiHoldingShort, standing: true},
		{name: "departure pushed back, waiting for its taxi", dep: traffic.TaxiAwaitingTaxi, standing: true},
		{name: "departure stopped taxiing", dep: traffic.TaxiTaxiing, stopped: "traffic ahead #7", standing: true},
		{name: "arrival waiting for its taxi", arr: traffic.ArrivalAwaitingTaxi, standing: true},
		{name: "arrival holding short", arr: traffic.ArrivalHoldingShort, standing: true},
		{name: "arrival stopped taxiing in", arr: traffic.ArrivalTaxiing, stopped: "traffic ahead #7", standing: true},
		{name: "departure waiting on its stand", dep: traffic.TaxiAwaitingTaxi, onStand: true},
		{name: "departure taxiing on", dep: traffic.TaxiTaxiing},
		{name: "departure boarding", dep: traffic.TaxiAwaitingPushback},
		{name: "arrival taxiing on", arr: traffic.ArrivalTaxiing},
		{name: "arrival on its landing roll", arr: traffic.ArrivalRollout},
		{name: "departure holding short at another field", dep: traffic.TaxiHoldingShort, other: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			me := &controlled{ID: 1, Tail: "TST1", ICAO: "LKPR", arr: &plainArrival{staleArrival{state: traffic.ArrivalApproaching}}, graph: g, removed: make(chan struct{})}
			o := standingAt(g, tc, model)
			occ := standingTaken(me, []*controlled{me, o})
			if got := len(occ) == 1; got != tc.standing {
				t.Fatalf("its place taken %v (%d), want %v", got, len(occ), tc.standing)
			}
			if tc.standing && (occ[0].Points[0] != o.view.Position || occ[0].HalfSpan != traffic.MotionProfileFor(model).SpanMeters/2) {
				t.Errorf("taken %+v, want at %+v by its half-span", occ[0], o.view.Position)
			}
		})
	}
}

// standingAt is the aircraft of case tc, on stand 0 of g or 100 m north of
// it.
func standingAt(g *airport.Graph, tc standingCase, model string) *controlled {
	o := &controlled{ID: 2, Tail: "TST2", ICAO: "LKPR", graph: g, stand: 0, removed: make(chan struct{})}
	if tc.other {
		o.ICAO = "LKKB"
	}
	if tc.arr != 0 {
		o.arr = &staleArrival{state: tc.arr}
	} else {
		o.dep = &staleDeparture{state: tc.dep}
	}
	o.view.Model, o.view.Stand, o.view.Position = model, g.Layout.Parking[0].Label(), g.Layout.Parking[0].Position
	if !tc.onStand {
		o.view.Position.Lat += 100.0 / 111195
	}
	o.stoppedBy = tc.stopped
	return o
}

// TestExitBlockedGoesAround (VECTOR.PRO #133): an arrival of the AI's off
// by an exit ahead, with every exit it makes taken by one standing on it,
// is held off the runway: not down yet, its way off is blocked
// (RunwayUser.WayOffBlocked: not cleared to land, sent round while it
// can, #1640), rather than landing to stand at its exit's mouth with the
// departures holding for it; also when what stands there moved on while
// it was looked for (a queue creeping on: at TFFJ every search outlasted
// the queue's next step, and none was taken). On its landing roll it
// keeps its exit.
func TestExitBlockedGoesAround(t *testing.T) {
	g, err := airport.BuildGraph(lkprLayout(t))
	if err != nil {
		t.Fatal(err)
	}
	const model = "FSLTL_A320_LYX"
	for _, tc := range []struct {
		state   traffic.ArrivalState
		moved   bool // the one standing moved on during the search
		blocked bool
	}{
		{traffic.ArrivalApproaching, false, true},
		{traffic.ArrivalApproaching, true, true},
		{traffic.ArrivalLanding, false, true},
		{traffic.ArrivalRollout, false, false},
	} {
		name := tc.state.String()
		if tc.moved {
			name += ", moved on meanwhile"
		}
		t.Run(name, func(t *testing.T) {
			w := New(Options{DataDir: t.TempDir()})
			cc := newControlCenter(nil, w.st.core)
			stop := make(chan struct{})
			defer close(stop)
			go func() {
				for {
					select {
					case f := <-cc.cmds:
						f()
					case <-stop:
						return
					}
				}
			}()
			arr := &plainArrival{staleArrival{state: tc.state}}
			it := &controlled{ID: 1, Tail: "TST1", ICAO: "LKPR", cc: cc, arr: arr, graph: g, stand: 3, removed: make(chan struct{})}
			it.view.Model = model
			o := standingAt(g, standingCase{dep: traffic.TaxiHoldingShort}, model)
			o.cc = cc
			cc.mu.Lock()
			cc.items[1], cc.items[2] = it, o
			cc.mu.Unlock()
			l := cc.lookWayOff(it, arr, cc.snapshotItems())
			if !l.exitOnly || len(l.occ) != 1 {
				t.Fatalf("look %+v: want off by an exit ahead, one place taken", l)
			}
			if tc.moved {
				arr.during = func() {
					o.mu.Lock()
					o.view.Position.Lat += 5.0 / 111195
					o.mu.Unlock()
				}
			}
			it.wayOffBlocked.Store(!tc.blocked) // what it was before does not matter
			it.wayOffPlanning.Store(true)
			cc.planWayOff(it, arr, l.occ)
			if got := it.wayOffBlocked.Load(); got != tc.blocked {
				t.Errorf("way off blocked %v, want %v", got, tc.blocked)
			}
		})
	}
}
