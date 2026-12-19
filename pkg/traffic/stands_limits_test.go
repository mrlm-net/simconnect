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
