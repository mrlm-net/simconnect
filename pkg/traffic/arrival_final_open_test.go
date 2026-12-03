package traffic

import (
	"errors"
	"math"
	"testing"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/convert"
)

// finalOnlyArrival is an LKPR arrival to 24 whose procedure is only its
// final (CI24, FF24, RW24), as one whose STAR ends where it is joined
// (EDDM LAND2A at MIQ), seen at pos, aglFt, flying hdg.
func finalOnlyArrival(t *testing.T, pos airport.LatLon, aglFt, hdg float64) *ArrivalController {
	t.Helper()
	g := lkprGraph(t)
	route, err := lkprProcedures(t).Arrival("24", "VLM")
	if err != nil {
		t.Fatal(err)
	}
	var final []airport.NavPoint
	for _, n := range route {
		if n.Ident == "CI24" || n.Ident == "FF24" || n.Ident == "RW24" {
			final = append(final, n)
		}
	}
	ec := &eventClient{}
	ctl := NewArrivalController(NewFleet(ec), ArrivalWithInjector(NewInjector(ec)))
	c22, _ := g.Layout.ParkingIndex("C22")
	if err := ctl.Start(ArrivalRequest{Graph: g, Runway: "24", Parking: c22, Model: "FSLTL A320 Air France SL", Tail: "OKXIH",
		InjectApproach: true, Procedure: final}); err != nil {
		t.Fatal(err)
	}
	go func() {
		for range ctl.Events() {
		}
	}()
	ctl.Handle(assignedMsg(DefaultArrivalRequestBase, 77))
	ctl.Handle(arrivalPositionMsg(DefaultArrivalRequestBase+arrReqMonitor, 77, pos, aglFt, hdg, 220, false))
	return ctl
}

// Approach control on an arrival with only its final ahead (VECTOR.PRO ask
// #97: OKXIH at EDDM, sequenced, refused every heading, level and speed
// "not flying the STAR"): far out it takes them, the level held to where a
// 3° descent meets the final; within FinalOpenNM of the align point it is
// on its final and refuses them.
func TestArrivalFinalOnlyTakesInstructions(t *testing.T) {
	g := lkprGraph(t)
	_, end, _ := g.Layout.RunwayEnd("24")
	th := end.LandingThreshold()
	field := convert.MetersToFeet(g.Layout.Altitude)
	// 30 NM out, 6 NM north of the extended centreline, flying toward it.
	lat, lon := calc.DisplaceByHeading(th.Lat, th.Lon, end.Heading+180, 30*1852)
	lat, lon = calc.DisplaceByHeading(lat, lon, end.Heading-90, 6*1852)
	far := airport.LatLon{Lat: lat, Lon: lon}

	ctl := finalOnlyArrival(t, far, 6000, end.Heading+40)
	if n := len(ctl.corners); n != 2 {
		t.Fatalf("%d corners, want the final's align and join only (names %q)", n, ctl.cornerNames)
	}
	if v, err := ctl.FlyHeadingTurn(math.Mod(end.Heading+60, 360), ""); err != nil {
		t.Errorf("heading 30 NM out: %v", err)
	} else if math.Abs(headingDiff(v.HeadingDeg, end.Heading+60)) > 1 {
		t.Errorf("heading: %+v", v)
	}

	ctl = finalOnlyArrival(t, far, 6000, end.Heading+40)
	if set, err := ctl.AssignSpeed(230); err != nil || set != 230 {
		t.Errorf("speed 230: %.0f %v", set, err)
	} else if ctl.corners[0].KtsSpeed != 230 {
		t.Errorf("speed 230: on the way to the final at %.0f kt", ctl.corners[0].KtsSpeed)
	}

	ctl = finalOnlyArrival(t, far, 6000, end.Heading+40)
	from := 6000 + field
	if err := ctl.ClimbTo(from, 9000, 220); err != nil {
		t.Fatalf("climb 9000: %v", err)
	}
	wps := ctl.proc.Waypoints
	if len(wps) != 4 || wps[0].Altitude != 9000 || wps[1].Altitude != 9000 {
		t.Fatalf("climb 9000: waypoints %d, first at %.0f / %.0f ft", len(wps), wps[0].Altitude, wps[1].Altitude)
	}
	align := wps[2]
	tod := calc.HaversineNM(wps[1].Latitude, wps[1].Longitude, align.Latitude, align.Longitude)
	if want := (9000 - align.Altitude) / ProcedureDescentFtPerNm; math.Abs(tod-want) > 0.2 {
		t.Errorf("down from 9000 ft %.1f NM before the final, want %.1f (3°)", tod, want)
	}
	ctl = finalOnlyArrival(t, far, 6000, end.Heading+40)
	if err := ctl.DescendTo(1000); err == nil {
		t.Error("descend below the final's height taken")
	}
	ctl = finalOnlyArrival(t, far, 6000, end.Heading+40)
	if err := ctl.DescendExpedited(from, 5000, 0, 220); err != nil {
		t.Errorf("descend 5000: %v", err)
	}

	// Abeam its join point 10 NM off the centreline (EDDM: PGT1964 handed
	// over at MIQ, the join point nearer than the align point, counted
	// passed): still short of its final.
	lat, lon = calc.DisplaceByHeading(th.Lat, th.Lon, end.Heading+180, 8*1852)
	lat, lon = calc.DisplaceByHeading(lat, lon, end.Heading-90, 10*1852)
	abeam := finalOnlyArrival(t, airport.LatLon{Lat: lat, Lon: lon}, 6000, end.Heading+180)
	if k := abeam.cornerAhead(); k != 1 {
		t.Logf("abeam the join: corner ahead %d", k)
	}
	if _, err := abeam.FlyHeadingTurn(math.Mod(end.Heading+150, 360), ""); err != nil {
		t.Errorf("heading abeam the join, 10 NM off: %v", err)
	}
	if fixes := abeam.FixesAhead(); fixes == nil {
		t.Error("abeam the join: no fixes ahead")
	}

	// Near the align point: on the final.
	a := ctl.corners[0]
	lat, lon = calc.DisplaceByHeading(a.Latitude, a.Longitude, end.Heading+180, 1.5*1852)
	near := finalOnlyArrival(t, airport.LatLon{Lat: lat, Lon: lon}, 4000, end.Heading)
	if _, err := near.FlyHeadingTurn(end.Heading+30, ""); !errors.Is(err, ErrNotOnProcedure) {
		t.Errorf("heading 1.5 NM from the final: %v, want ErrNotOnProcedure", err)
	}
	if err := near.ClimbTo(4000+field, 6000, 160); !errors.Is(err, ErrNotOnProcedure) {
		t.Errorf("climb 1.5 NM from the final: %v, want ErrNotOnProcedure", err)
	}
}
