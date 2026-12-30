package world

import (
	"testing"

	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// TestGoAroundOvershootOverLink: a wind-shear go-around's overshoot
// (SetGoAroundOvershootFt) reaches an arrival over the link as in process:
// its go-around planned higher, the same both ways.
func TestGoAroundOvershootOverLink(t *testing.T) {
	top := func(split bool, over float64) float64 {
		b := newSplitBed(t, split)
		if over > 0 {
			b.arr.SetGoAroundOvershootFt(over)
		}
		if err := b.arr.GoAround(); err != nil {
			t.Fatalf("split %v: go-around: %v", split, err)
		}
		ft := 0.0
		for _, p := range b.arr.ProcedurePlan() {
			ft = max(ft, p.AltFt)
		}
		return ft
	}
	plain, local, linked := top(false, 0), top(false, traffic.WxShearOvershootFt), top(true, traffic.WxShearOvershootFt)
	// Higher as planned (the plan is flown ahead from where it is: the
	// climb-ahead point by its climb, not at its level; the +1000 ft points
	// themselves are TestGoAroundOvershoot's, in traffic).
	if local <= plain+100 {
		t.Errorf("in process up to %.0f ft, the plain go-around %.0f: no overshoot", local, plain)
	}
	if linked != local {
		t.Errorf("over the link up to %.0f ft, in process %.0f", linked, local)
	}
}
