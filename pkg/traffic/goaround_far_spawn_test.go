package traffic

import (
	"math"
	"testing"
	"time"
)

// An arrival that appeared far out on a straight-in final (SpawnNm 40)
// goes round its circuit onto the final at ProcedureJoinNm, as any other:
// not back out at 40 NM at the glide path's height there. The declared
// field's DHC6 went round at FL128 and flew a 97 NM circuit, down 64 min
// later (nightly race run 47660626096).
func TestGoAroundFarSpawnRejoinsAtJoin(t *testing.T) {
	g := lkprGraph(t)
	now := time.Now()
	ec := &altClient{now: &now}
	inj := NewInjector(ec)
	ctl := NewArrivalController(NewFleet(ec), ArrivalWithInjector(inj))
	c22, _ := g.Layout.ParkingIndex("C22")
	if err := ctl.Start(ArrivalRequest{Graph: g, Runway: "24", Parking: c22, Model: "B738", Tail: "FAR40",
		SpawnNm: 40, InjectApproach: true, RollThroughChance: -1}); err != nil {
		t.Fatal(err)
	}
	go func() {
		for range ctl.Events() {
		}
	}()
	ctl.now = func() time.Time { return now }
	ctl.Handle(assignedMsg(DefaultArrivalRequestBase, 77))
	inj.Handle(groundMsg(DefaultInjectRequestBase+1, 77, 1200, 12))
	mon := DefaultArrivalRequestBase + arrReqMonitor
	p := ctl.Plan()
	if p.SpawnNm != 40 {
		t.Fatalf("spawned %.0f NM out, want 40", p.SpawnNm)
	}
	for i := 0; i < 60*3600 && ctl.approach != nil && ctl.approach.Pose().HeightFt > 300; i++ {
		now = now.Add(time.Second / 60)
		ctl.Handle(arrivalPositionMsg(mon, 77, p.End.Threshold, 0, 0, 0, false))
	}
	if ctl.approach == nil {
		t.Fatal("no injected approach to go around from")
	}
	if err := ctl.GoAround(); err != nil {
		t.Fatal(err)
	}
	if got, want := ctl.proc.JoinMeters/1852, ProcedureJoinNm; math.Abs(got-want) > 0.01 {
		t.Errorf("rejoins the final %.1f NM out, want %.1f", got, want)
	}
	fieldFt := g.Layout.Altitude / 0.3048
	join := NewApproachMover(p.End.LandingThreshold(), p.End.Heading, ProcedureJoinNm*1852, ctl.approachProfile()).Pose()
	want := fieldFt + math.Max(GoAroundHeightFt, join.HeightFt)
	if top := ctl.proc.Waypoints[0].Altitude; top > want+1 {
		t.Errorf("the circuit at %.0f ft, want %.0f at most (the join's height %.0f ft above the field, or GoAroundHeightFt)", top, want, join.HeightFt)
	}
}
