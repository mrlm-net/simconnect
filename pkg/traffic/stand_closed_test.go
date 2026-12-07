package traffic

import (
	"errors"
	"testing"

	"github.com/mrlm-net/simconnect/pkg/dict"
)

// TestStandClosedLKPRC19 (VECTOR.PRO #116): LKPR C19, out of use (roped
// off with cars on it on the 2024 orthophoto, no bridge reaching an
// aircraft on its stop), is closed by a shipped stand rule: Occupy refuses
// it (ErrStandClosed), Assign never gives it however full the field, the
// parked draw leaves it empty; a local rule opening it takes it back.
func TestStandClosedLKPRC19(t *testing.T) {
	defer dict.Reset("traffic.standRules")
	g := lkprGraph(t)
	c19, err := g.Layout.ParkingIndex("C19")
	if err != nil {
		t.Fatal(err)
	}
	if why, closed := StandClosed("LKPR", "C19"); !closed || why == "" {
		t.Fatalf("LKPR C19 not closed (%q)", why)
	}
	if _, closed := StandClosed("LKPR", "C20"); closed {
		t.Error("LKPR C20 closed")
	}
	if _, ok := StandRuleFor("LKPR", "C19", 35.8); ok {
		t.Error("a closed stand's rule moved a stop")
	}
	alloc := NewStandAllocator(nil, g)
	if err := alloc.Occupy(c19, "TVS204", 17.9); !errors.Is(err, ErrStandClosed) {
		t.Errorf("Occupy C19: %v, want ErrStandClosed", err)
	}
	// Every A320 the field takes: never C19.
	for i := 0; ; i++ {
		s, err := alloc.Assign(StandRequirements{Owner: "A" + string(rune('A'+i/26)) + string(rune('A'+i%26)), HalfSpan: 17.9})
		if errors.Is(err, ErrNoStand) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if s == c19 {
			t.Fatalf("Assign gave closed C19 (the %d-th)", i+1)
		}
		if i > len(g.Layout.Parking) {
			t.Fatal("Assign never ran out of stands")
		}
	}
	for _, when := range []struct{ name string }{{"night"}, {"noon"}} {
		at := parkedNight
		if when.name == "noon" {
			at = parkedNoon
		}
		for _, p := range ParkedAt(g, DefaultScheduleConfig(), DefaultParkedOptions(), nil, at) {
			if p.Stand == c19 {
				t.Errorf("%s: %s parked on closed C19", when.name, p.Type)
			}
		}
	}
	// Opened by a local rule over the shipped one.
	if err := dict.Use("traffic.standRules", []byte(`[{"stand":"LKPR C19","closed":false}]`)); err != nil {
		t.Fatal(err)
	}
	if _, closed := StandClosed("LKPR", "C19"); closed {
		t.Fatal("C19 still closed with a local rule opening it")
	}
	if err := NewStandAllocator(nil, g).Occupy(c19, "TVS204", 17.9); err != nil {
		t.Errorf("Occupy C19 opened: %v", err)
	}
}
