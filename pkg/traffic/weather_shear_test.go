package traffic

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/types"
)

// A crew's report has the warning, where, when and the effect (CAP 493 S2
// Ch4 §5.3); ATC's relay names the reporting type (§5.2); the tailwind has
// its question (S2 Ch1 §24.2).
func TestWindShearPhrases(t *testing.T) {
	at := time.Date(2026, 12, 29, 14, 32, 10, 0, time.UTC)
	s := WxShear{Runway: "24", LossKts: 20, AtFt: 500, At: at, Type: "A320"}
	if got, want := WindShearReport(PosTower, "Ruzyne Tower", "CSA1", s).Text, "Ruzyne Tower, CSA1, windshear on final runway 24 at 1432, loss of 20 knots at 500 feet"; got != want {
		t.Errorf("report %q, want %q", got, want)
	}
	w := WindShearWarning(PosTower, "EZY12", s)
	if want := "EZY12, windshear warning, A320 reported windshear on final runway 24 at 1432, loss of 20 knots at 500 feet"; w.Text != want || w.Intent != IntentWindShearWarning || w.Pilot {
		t.Errorf("relay %+v, want %q", w, want)
	}
	s.Departure, s.LossKts, s.Type = true, -15, ""
	if got, want := WindShearWarning(PosTower, "EZY12", s).Text, "EZY12, windshear warning, windshear reported on climb-out runway 24 at 1432, gain of 15 knots at 500 feet"; got != want {
		t.Errorf("relay %q, want %q", got, want)
	}
	if got, want := TailwindIntentions(PosTower, "CSA1", 4.4).Text, "CSA1, tailwind 4 knots, report your intentions?"; got != want {
		t.Errorf("tailwind %q, want %q", got, want)
	}
	if got, want := TailwindIntentions(PosTower, "CSA1", 0).Text, "CSA1, caution tailwind, report your intentions?"; got != want {
		t.Errorf("tailwind %q, want %q", got, want)
	}
	if a := TailwindAccept(PosTower, "CSA1", "06"); a.Text != "CSA1, we can accept runway 06" || !a.Pilot {
		t.Errorf("accept %+v", a)
	}
}

// The gust additive is half the gust factor, at most 10 kt; none without
// gusts.
func TestWxGustAdd(t *testing.T) {
	for _, c := range []struct{ wind, gust, want float64 }{{10, 0, 0}, {10, 10, 0}, {10, 18, 4}, {10, 25, 8}, {10, 45, 10}} {
		if got := WxGustAdd(c.wind, c.gust); got != c.want {
			t.Errorf("wind %.0f gust %.0f: +%.0f, want +%.0f", c.wind, c.gust, got, c.want)
		}
	}
}

// The go-around roll is the same for the same seed and near the level's
// share over many approaches; the generated shear is the same for a seed,
// none at fun.
func TestWxShearRolls(t *testing.T) {
	for _, lv := range []WxLevel{WxFun, WxStandard, WxSimulation} {
		n := 0
		const N = 4000
		for i := range N {
			cs := "T" + strings.Repeat("X", i%3) + string(rune('A'+i%26)) + string(rune('0'+i/26%10)) + string(rune('0'+i/260))
			a := WxShearGoesAround(7, cs, i%2, lv)
			if a != WxShearGoesAround(7, cs, i%2, lv) {
				t.Fatal("not the same for the same seed")
			}
			if a {
				n++
			}
		}
		if got, want := float64(n)/N, WxShearGoAroundShare(lv); math.Abs(got-want) > 0.03 {
			t.Errorf("%s: %.3f went around, want %.2f", lv, got, want)
		}
	}
	any := 0
	for seed := range uint64(200) {
		if _, ok := GenerateShear(seed, WxFun, "LKPR"); ok {
			t.Fatal("generated at fun")
		}
		a, ok := GenerateShear(seed, WxSimulation, "LKPR")
		b, _ := GenerateShear(seed, WxSimulation, "LKPR")
		if a != b {
			t.Fatal("not the same for the same seed")
		}
		if ok {
			any++
			if a.LossKts < 10 || a.LossKts > 25 || a.AtFt < 200 || a.AtFt > 800 {
				t.Errorf("seed %d: %+v", seed, a)
			}
		}
	}
	if any < 40 || any > 80 {
		t.Errorf("%d of 200 seeds with shear at simulation, want about 60", any)
	}
}

// A wind-shear go-around climbs WxShearOvershootFt above its level on the
// climb straight ahead and is back at it from the turn (CAP 493 S2 Ch4
// §5.1), round the circuit and back onto a STAR's downwind alike; the
// overshoot is used once.
func TestGoAroundOvershoot(t *testing.T) {
	g := lkprGraph(t)
	procs := lkprProcedures(t)
	fly := func(over float64, route []airport.NavPoint) []types.SIMCONNECT_DATA_WAYPOINT {
		now := time.Now()
		ec := &eventClient{}
		inj := NewInjector(ec)
		ctl := NewArrivalController(NewFleet(ec), ArrivalWithInjector(inj))
		c22, _ := g.Layout.ParkingIndex("C22")
		if err := ctl.Start(ArrivalRequest{Graph: g, Runway: "24", Parking: c22, Model: "A320", Tail: "CSA1",
			InjectApproach: true, RollThroughChance: -1, Procedure: route}); err != nil {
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
		ctl.mu.Lock()
		if ctl.proc != nil {
			joinAt := ctl.proc.Join
			ctl.mu.Unlock()
			ctl.Handle(arrivalPositionMsg(mon, 77, joinAt, 3000, p.End.Heading, 160, false))
		} else {
			ctl.mu.Unlock()
		}
		for i := 0; i < 60*600 && (ctl.approach == nil || ctl.approach.Pose().HeightFt > 300); i++ {
			now = now.Add(time.Second / 60)
			ctl.Handle(arrivalPositionMsg(mon, 77, p.End.Threshold, 0, 0, 0, false))
		}
		ctl.SetGoAroundOvershootFt(over)
		if err := ctl.GoAround(); err != nil {
			t.Fatal(err)
		}
		ctl.mu.Lock()
		defer ctl.mu.Unlock()
		if ctl.gaOvershootFt != 0 {
			t.Error("the overshoot kept after its go-around")
		}
		return append([]types.SIMCONNECT_DATA_WAYPOINT(nil), ctl.proc.Waypoints...)
	}
	lomk, err := procs.Arrival("24", "LOMKI")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name  string
		route []airport.NavPoint
	}{{"circuit", nil}, {"downwind", lomk}} {
		plain, over := fly(0, c.route), fly(WxShearOvershootFt, c.route)
		if len(plain) < 3 || len(over) != len(plain) {
			t.Fatalf("%s: %d and %d waypoints", c.name, len(plain), len(over))
		}
		// The climb ahead (its turn rounded: a few points) above, then
		// every point as without.
		k := 0
		for k < len(over) && over[k].Altitude-plain[k].Altitude > WxShearOvershootFt-1 {
			k++
		}
		if k == 0 || k > 4 {
			t.Errorf("%s: %d points %.0f ft above the plain go-around, want the climb ahead's (1 to 4)", c.name, k, WxShearOvershootFt)
		}
		for i := k; i < len(plain); i++ {
			if math.Abs(over[i].Altitude-plain[i].Altitude) > 1 {
				t.Errorf("%s: point %d at %.0f ft, want %.0f as without", c.name, i, over[i].Altitude, plain[i].Altitude)
			}
		}
		t.Logf("%s: %d of %d points above, the climb ahead at %.0f ft", c.name, k, len(over), over[0].Altitude)
	}
}
