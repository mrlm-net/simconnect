package world

import (
	"testing"

	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// TestEngineHoldsNotCharged (VECTOR.PRO #134): a departure of the player's
// whose runway clearance the engine held (departHeld) is not charged as
// waiting, whoever the hold names and wherever that one is now: an arrival
// long gone, or another departure told to line up behind first (TNCM:
// WIA957, -1 every 30 s for 13 minutes). One with no hold waits on the
// player as before.
func TestEngineHoldsNotCharged(t *testing.T) {
	for _, c := range []struct {
		name    string
		held    string
		charged bool
	}{
		{"held for an arrival long gone", "KLM1573", false},
		{"held for one told to line up behind first", "JBU1371", false},
		{"nothing held", "", true},
	} {
		v := ControlView{Tail: "WIA957", Kind: "departure", ATC: "tower", Manual: true, State: traffic.TaxiHoldingShort.String(), HoldingShortOf: "10/28", DepartHeld: c.held}
		_, waits := playerWait(v)
		if got := waits && !engineHolds(v); got != c.charged {
			t.Errorf("%s: charged %v, want %v", c.name, got, c.charged)
		}
	}
}
