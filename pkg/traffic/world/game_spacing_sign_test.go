package world

import (
	"testing"

	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// TestSpacingShortOnlyBehind (VECTOR.PRO #100): two arrivals on one final,
// the one sequenced second 20 NM nearer the threshold: no spacing penalty;
// one behind inside its spacing: short.
func TestSpacingShortOnlyBehind(t *testing.T) {
	lead := traffic.SequenceEntry{Callsign: "AFR3", DistanceToGoNM: 28}
	for _, c := range []struct {
		dtg  float64
		want bool
	}{
		{8, false},    // 20 NM ahead of its "leader"
		{28, false},   // level with it
		{31, true},    // 3 NM behind, 6 needed
		{34.5, false}, // 6.5 NM behind
	} {
		b := traffic.SequenceEntry{Callsign: "THY1", DistanceToGoNM: c.dtg, SpacingNM: 6}
		if gap, short := spacingShort(lead, b); short != c.want {
			t.Errorf("follower at %.1f NM (gap %.1f): short %v, want %v", c.dtg, gap, short, c.want)
		}
	}
}
