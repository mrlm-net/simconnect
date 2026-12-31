package traffic

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/calc"
)

// TestCreepPastHoldingPoint: a departure holding short rolls past the
// line (Creep) and stops with its nose still clear of the runway strip,
// moving smoothly; its runway cannot be changed then; cleared, it lines
// up from there on the same path, aligned, with no jump. Not holding
// short, or creeping twice: ErrNotApplicable. LKPR both runway ends and
// one more airport.
func TestCreepPastHoldingPoint(t *testing.T) {
	for _, c := range []struct{ icao, stand, rwy string }{{"LKPR", "C22", "24"}, {"LKPR", "C22", "06"}, {"EDDM", "214", "26R"}} {
		g := airportGraph(t, c.icao)
		i, err := g.Layout.ParkingIndex(c.stand)
		if err != nil {
			t.Fatal(err)
		}
		ec := &eventClient{}
		inj := NewInjector(ec)
		ctl := NewTaxiController(NewFleet(ec), TaxiWithInjector(inj))
		model := "FSLTL_B738_KLM"
		if err := ctl.Start(TaxiRequest{Graph: g, Parking: i, Runway: c.rwy, Model: model, Tail: "T1", RollingTakeoffChance: -1, HoldForClearances: true}); err != nil {
			t.Fatal(err)
		}
		now := time.Now()
		ctl.now = func() time.Time { return now }
		ctl.Handle(assignedMsg(DefaultTaxiRequestBase+reqOffSpawn, 77))
		inj.Handle(groundMsg(DefaultInjectRequestBase+1, 77, 1200, 12))
		mon := DefaultTaxiRequestBase + reqOffMonitor
		st := g.Layout.Parking[i]
		var last GroundPose
		jump := 0.0
		frame := func() {
			now = now.Add(time.Second / 60)
			ctl.Handle(positionMsg(mon, 77, st.Position, 0, 0, true))
			if ctl.mover != nil {
				p := ctl.mover.Pose()
				if last.Position.Lat != 0 {
					jump = math.Max(jump, calc.HaversineMeters(last.Position.Lat, last.Position.Lon, p.Position.Lat, p.Position.Lon))
				}
				last = p
			}
		}
		run := func(until func() bool, n int) bool {
			for k := 0; k < n && !until() && !ctl.State().Terminal(); k++ {
				frame()
			}
			return until()
		}
		state := func(s TaxiState) func() bool { return func() bool { return ctl.State() == s } }
		if _, err := ctl.Creep(15); !errors.Is(err, ErrNotApplicable) {
			t.Errorf("%s: crept before taxiing: %v", c.icao, err)
		}
		run(state(TaxiAwaitingPushback), 60*900)
		ctl.ClearPushback()
		run(state(TaxiAwaitingTaxi), 60*900)
		ctl.ClearToTaxi()
		crossing := func() bool {
			ctl.mu.Lock()
			defer ctl.mu.Unlock()
			return ctl.holdingCrossing
		}
		for {
			if !run(state(TaxiHoldingShort), 60*1800) {
				t.Fatalf("%s %s: state %v, want holding short", c.icao, c.rwy, ctl.State())
			}
			run(func() bool { return ctl.mover.Pose().Stopped }, 60*60)
			if !crossing() {
				break
			}
			// Short of a runway it crosses: not that one.
			if _, err := ctl.Creep(15); !errors.Is(err, ErrNotApplicable) {
				t.Errorf("%s %s: crept at a crossing: %v", c.icao, c.rwy, err)
			}
			ctl.ClearToCross()
			run(func() bool { return ctl.State() != TaxiHoldingShort }, 60*120)
		}
		r := ctl.runway
		a, b := r.Primary.Threshold, r.Secondary.Threshold
		off := func() float64 {
			n := NoseGear(last.Position, last.Heading, MotionProfileFor(model))
			return math.Abs(calc.CrossTrackMeters(a.Lat, a.Lon, b.Lat, b.Lon, n.Lat, n.Lon))
		}
		before := off()
		past, err := ctl.Creep(15)
		if err != nil || past < IncursionPastLineM+1 || past > 15 {
			t.Fatalf("%s %s: creep %.1f m, %v", c.icao, c.rwy, past, err)
		}
		if _, err := ctl.Creep(15); !errors.Is(err, ErrNotApplicable) {
			t.Errorf("%s: crept twice: %v", c.icao, err)
		}
		jump = 0
		for k := 0; k < 60*5; k++ {
			frame()
		}
		run(func() bool { return ctl.mover.Pose().Stopped }, 60*120)
		after := off()
		if ctl.State() != TaxiHoldingShort || !ctl.Crept() {
			t.Fatalf("%s %s: state %v after the creep", c.icao, c.rwy, ctl.State())
		}
		if before-after < IncursionPastLineM || after < r.Width/2+RunwayClearMeters+IncursionRunwayClearM-1 {
			t.Errorf("%s %s: nose %.1f m off the centreline, was %.1f m (runway %.0f m wide)", c.icao, c.rwy, after, before, r.Width)
		}
		if err := ctl.ChangeRunway(c.rwy, "", nil); !errors.Is(err, ErrTooLate) {
			t.Errorf("%s: runway changed past the line: %v", c.icao, err)
		}
		ctl.ClearToLineUp()
		if !run(state(TaxiLinedUp), 60*600) {
			t.Fatalf("%s %s: state %v, want lined up", c.icao, c.rwy, ctl.State())
		}
		if off := math.Abs(headingDiff(last.Heading, ctl.end.Heading)); off > 1 {
			t.Errorf("%s %s: lined up %.1f° off", c.icao, c.rwy, off)
		}
		if jump > 0.5 {
			t.Errorf("%s %s: %.2f m in one frame", c.icao, c.rwy, jump)
		}
	}
}
