package airport

import (
	"slices"
	"testing"
)

// starsIntoFixture is LOWI in miniature: the "B" STAR ends at ELMEM,
// where only the approach to 08 begins; the "A" STAR ends at RTT, where
// approaches to both runways begin; the "C" STAR ends at a fix no
// approach starts from; the "D" STAR has runway transitions.
func starsIntoFixture() Procedures {
	fix := func(id string, lat float64) Leg {
		return Leg{Fix: id, FixKind: "W", Position: LatLon{Lat: lat, Lon: 11.3}}
	}
	return Procedures{
		Arrivals: []Procedure{
			{Name: "NORIN1A", Legs: []Leg{fix("NORIN", 47.6), fix("RTT", 47.4)}},
			{Name: "NORIN1B", Legs: []Leg{fix("NORIN", 47.6), fix("ELMEM", 47.3)}},
			{Name: "NORIN1C", Legs: []Leg{fix("NORIN", 47.6), fix("KUHTA", 47.5)}},
			{Name: "NORIN1D", Legs: []Leg{fix("NORIN", 47.6), fix("ELMEM", 47.3)},
				RunwayTransitions: []Transition{{Runway: "26", Legs: []Leg{fix("RTT", 47.4)}}}},
		},
		Approaches: []Approach{
			{Name: "LOC 08", Runway: "08", Transitions: []Transition{{Name: "ELMEM"}, {Name: "RTT"}}},
			{Name: "RNP 26", Runway: "26", Transitions: []Transition{{Name: "RTT"}}},
		},
	}
}

func starNames(ps []Procedure) []string {
	var out []string
	for _, p := range ps {
		out = append(out, p.Name)
	}
	return out
}

// TestSTARsIntoDropsOtherRunwayEnd: to 26 the STAR ending at ELMEM (only
// 08's approaches begin there) is left out; to 08 it is kept. STARsFor
// lists it for both.
func TestSTARsIntoDropsOtherRunwayEnd(t *testing.T) {
	p := starsIntoFixture()
	if got := starNames(p.STARsFor("26")); !slices.Contains(got, "NORIN1B") {
		t.Fatalf("fixture: STARsFor(26) = %v, want NORIN1B in it", got)
	}
	got26 := starNames(p.STARsInto("26"))
	if slices.Contains(got26, "NORIN1B") {
		t.Errorf("STARsInto(26) = %v: NORIN1B ends at ELMEM, where only 08's approaches begin", got26)
	}
	for _, want := range []string{"NORIN1A", "NORIN1C", "NORIN1D"} {
		if !slices.Contains(got26, want) {
			t.Errorf("STARsInto(26) = %v, want %s kept", got26, want)
		}
	}
	got08 := starNames(p.STARsInto("08"))
	for _, want := range []string{"NORIN1A", "NORIN1B", "NORIN1C"} {
		if !slices.Contains(got08, want) {
			t.Errorf("STARsInto(08) = %v, want %s kept", got08, want)
		}
	}
}

// TestSTARsIntoNoneLeftKeepsAll: when every STAR ends where only another
// runway's approaches begin, all are returned (an arrival still gets one).
func TestSTARsIntoNoneLeftKeepsAll(t *testing.T) {
	p := starsIntoFixture()
	p.Arrivals = p.Arrivals[1:2]
	if got := starNames(p.STARsInto("26")); !slices.Equal(got, []string{"NORIN1B"}) {
		t.Errorf("STARsInto(26) = %v, want [NORIN1B] (none left: all)", got)
	}
}
