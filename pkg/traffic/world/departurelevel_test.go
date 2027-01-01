package world

import (
	"testing"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/nav"
)

// TestDepartureLevel: FL240, or the filed cruise level when lower.
func TestDepartureLevel(t *testing.T) {
	lim := airport.Limits{TransitionAltitudeFt: 5000}
	for _, c := range []struct {
		p    *planned
		said string
		ft   float64
	}{
		{nil, "flight level 240", 24000},
		{&planned{plan: &nav.FlightPlan{CruiseFL: 370}}, "flight level 240", 24000},
		{&planned{plan: &nav.FlightPlan{CruiseFL: 150}}, "flight level 150", 15000},
	} {
		if said, ft := departureLevel(c.p, lim, "FSLTL_A320_EZY-easyJet"); said != c.said || ft != c.ft {
			t.Errorf("%v: %q %.0f, want %q %.0f", c.p, said, ft, c.said, c.ft)
		}
	}
}

// TestDepartureLevelByType: a type planned below FL240 is cleared no
// higher than its table's MaxFL (TFFJ: a DHC-6 told "climb to flight level
// 240"), its cruise level when lower still; an unknown type FL240.
func TestDepartureLevelByType(t *testing.T) {
	lim := airport.Limits{TransitionAltitudeFt: 5000}
	maxFL := nav.PerformanceFor("DHC6").MaxFL
	if maxFL <= 0 || maxFL >= 240 {
		t.Fatalf("fixture: DHC6 MaxFL %d", maxFL)
	}
	for _, c := range []struct {
		model string
		p     *planned
		ft    float64
	}{
		{"FSLTL_DHC6_WIA-Winair", nil, float64(maxFL) * 100},
		{"FSLTL_DHC6_WIA-Winair", &planned{plan: &nav.FlightPlan{CruiseFL: 370}}, float64(maxFL) * 100},
		{"FSLTL_DHC6_WIA-Winair", &planned{plan: &nav.FlightPlan{CruiseFL: 60}}, 6000},
		{"FSLTL_AT76_XXX", nil, float64(nav.PerformanceFor("AT76").MaxFL) * 100},
		{"Some Unknown Jet", nil, 24000},
	} {
		said, ft := departureLevel(c.p, lim, c.model)
		if ft != c.ft {
			t.Errorf("%s %v: %q %.0f ft, want %.0f", c.model, c.p, said, ft, c.ft)
		}
	}
	if said, _ := departureLevel(nil, lim, "FSLTL_DHC6_WIA-Winair"); said != "flight level 120" {
		t.Errorf("DHC6: said %q, want flight level 120", said)
	}
	if said, _ := departureLevel(&planned{plan: &nav.FlightPlan{CruiseFL: 40}}, lim, "FSLTL_DHC6_WIA-Winair"); said != "4000 feet" {
		t.Errorf("DHC6 at FL40 below the transition altitude: said %q, want 4000 feet", said)
	}
}
