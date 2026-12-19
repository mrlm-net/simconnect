package traffic

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// TestStandsWithinSpanLimits (VECTOR.PRO #131 c): at LKPR a stand is
// given only to types that taxi to it and from it within the published
// span limits (eAIP LKPR AD 2.20.4.7: B1, B2, H1 and the others code C,
// 36 m; KnownTaxiwayMaxSpan). A B757-200 (38.05 m) is no longer given the
// gates behind them, an MD-11 (51.97 m) no longer C24, and each still has
// stands: the allocator gives out exactly the rest. Spans: Boeing
// D6-58327 (757-200) and MDC K0388 (MD-11) airport planning documents.
func TestStandsWithinSpanLimits(t *testing.T) {
	g := lkprGraph(t)
	l := g.Layout
	labels := func(idx []int) string {
		var out []string
		for _, i := range idx {
			out = append(out, l.Parking[i].Label())
		}
		return strings.Join(out, " ")
	}
	for _, c := range []struct {
		name       string
		half       float64
		kept, lost string
	}{
		{"B752", 38.05 / 2,
			"A1 A3 B14 B15 B16 C17 C18 C19 C20 C21 C22 C23 N50 N51 N52 N53 N54 N55 N58 E3 E4 E5 E6 E7",
			"A4 A5 A6 A7 B9 B10 B11 B13 C24 C26 C27 C28 C29 C30 C31"},
		{"MD11", 51.97 / 2, "B14 C22 N50 N51 N52 N53 N54 N55 N58 E6 E7", "C24"},
	} {
		got := l.SuitableStands(c.half)
		if labels(got) != c.kept {
			t.Errorf("%s stands: %s\nwant %s", c.name, labels(got), c.kept)
		}
		lost := slices.DeleteFunc(l.StandsWithin(c.half), func(i int) bool { return slices.Contains(got, i) })
		if labels(lost) != c.lost {
			t.Errorf("%s: no longer given %s, want %s", c.name, labels(lost), c.lost)
		}
		// The allocator gives out the stands that fit and no other.
		a := NewStandAllocator(nil, g)
		var given []int
		for n := 0; ; n++ {
			s, err := a.Assign(StandRequirements{Owner: c.name + string(rune('A'+n%26)) + string(rune('A'+n/26)), HalfSpan: c.half})
			if errors.Is(err, ErrNoStand) {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			given = append(given, s)
		}
		if len(given) == 0 {
			t.Errorf("%s: no stand given", c.name)
		}
		for _, s := range given {
			if !slices.Contains(got, s) {
				t.Errorf("%s given %s, over the span limits", c.name, l.Parking[s].Label())
			}
		}
	}
	// A code C type keeps every stand its circle fits.
	if a, b := l.SuitableStands(35.8/2), l.StandsWithin(35.8/2); !slices.Equal(a, b) {
		t.Errorf("A320: %s, by the circle %s", labels(a), labels(b))
	}
}

// TestShippedCodeDSpans (VECTOR.PRO #131): with no table override, the
// engine itself knows the B757-200, B767-300 and MD-11 by their published
// spans (Boeing D6-58327, D6-58328, MDC K0388), not the default A320's,
// from a type or a simulator title; and so its own allocator keeps the
// LKPR stands TestStandsWithinSpanLimits pins. Before, all three were
// 35.8 m and given every code C gate.
func TestShippedCodeDSpans(t *testing.T) {
	for _, c := range []struct {
		model string
		span  float64
	}{
		{"B752", 38.05}, {"FSLTL_FAIB_B752_DHL", 38.05}, {"757-200", 38.05},
		{"B763", 47.57}, {"FSLTL_B763F", 47.57},
		{"MD11", 51.97}, {"FSLTL_MD11F", 51.97},
	} {
		if got := ProfileFor(c.model).Motion.SpanMeters; got != c.span {
			t.Errorf("%s: span %.2f, want %.2f", c.model, got, c.span)
		}
	}
	for ty, want := range map[string]string{"B738": "B738", "B739": "B739", "A321": "A321", "B772": "B772", "B77L": "B77L"} {
		if got := ProfileFor(ty).Type; got != want {
			t.Errorf("%s resolves to %s", ty, got)
		}
	}
	g := lkprGraph(t)
	l := g.Layout
	labels := func(idx []int) string {
		var out []string
		for _, i := range idx {
			out = append(out, l.Parking[i].Label())
		}
		return strings.Join(out, " ")
	}
	for ty, want := range map[string]string{
		"B752": "A1 A3 B14 B15 B16 C17 C18 C19 C20 C21 C22 C23 N50 N51 N52 N53 N54 N55 N58 E3 E4 E5 E6 E7",
		"B763": "B14 C22 N50 N51 N52 N53 N54 N55 N58 E6 E7",
		"MD11": "B14 C22 N50 N51 N52 N53 N54 N55 N58 E6 E7",
	} {
		if got := labels(l.SuitableStands(StandHalfSpan(ty))); got != want {
			t.Errorf("%s stands by the engine's own span: %s\nwant %s", ty, got, want)
		}
	}
}
