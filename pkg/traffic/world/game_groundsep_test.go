package world

import (
	"testing"

	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// TestGroundSepCharged (VECTOR.PRO #132 b): a ground separation is the
// player's to pay for only when the player moves one of the two
// (ControlView.Manual, taxiing), and never against one on its stand.
func TestGroundSepCharged(t *testing.T) {
	views := map[string]ControlView{
		"AFR1328": {Tail: "AFR1328", State: traffic.TaxiTaxiing.String()},                       // the AI's ground
		"LOT250":  {Tail: "LOT250", State: traffic.TaxiAwaitingPushback.String(), Manual: true}, // boarding, the player's delivery
		"KLM1830": {Tail: "KLM1830", State: traffic.TaxiPushback.String(), Manual: true},        // the player's ground
		"KLM537":  {Tail: "KLM537", State: traffic.TaxiAwaitingPushback.String()},
		"WIA1868": {Tail: "WIA1868", State: traffic.TaxiAwaitingTaxi.String()},
		"WIA799":  {Tail: "WIA799", State: traffic.TaxiTaxiing.String()},
		"DAL1":    {Tail: "DAL1", State: traffic.TaxiTaxiing.String(), Manual: true},
		"DAL2":    {Tail: "DAL2", State: traffic.TaxiHoldingShort.String()},
		"TVS1247": {Tail: "TVS1247", State: traffic.ArrivalParking.String(), Manual: true},
		"TVS698":  {Tail: "TVS698", State: traffic.ArrivalParked.String()},
		// TNCM (VECTOR.PRO #134): WIA682 started up on H1, kept there for
		// WIA212's way in; WIA212 parking on H2 beside it.
		"WIA682": {Tail: "WIA682", State: traffic.TaxiAwaitingTaxi.String(), startedOnStand: true},
		"WIA212": {Tail: "WIA212", State: traffic.ArrivalParking.String(), Manual: true},
		"WIA683": {Tail: "WIA683", State: traffic.TaxiAwaitingTaxi.String()}, // pushed off its stand
	}
	moving := func(cs string) Traffic { return Traffic{Tail: cs, GroundKts: 12} }
	still := func(cs string) Traffic { return Traffic{Tail: cs} }
	for _, c := range []struct {
		name string
		a, b Traffic
		want bool
	}{
		{"the AI's taxiing past the player's boarding", moving("AFR1328"), still("LOT250"), false},
		{"the player's push past one boarding", moving("KLM1830"), still("KLM537"), false},
		{"two on the AI's ground, nobody staffed", still("WIA1868"), moving("WIA799"), false},
		{"the player's taxiing into one holding short", moving("DAL1"), still("DAL2"), true},
		{"the same, the other way round", still("DAL2"), moving("DAL1"), true},
		{"the player's taxiing past the AI's taxiing", moving("DAL1"), moving("WIA799"), true},
		{"the player's parking next to one parked", moving("TVS1247"), still("TVS698"), false},
		{"the player's taxiing past a parked one not ours", moving("DAL1"), still("OKABC"), false},
		{"the player's taxiing into one not ours moving", moving("DAL1"), moving("OKABC"), true},
		{"the player's standing, the AI's moving", still("DAL1"), moving("WIA799"), false},
		{"the player's parking beside one started on its stand", moving("WIA212"), still("WIA682"), false},
		{"the player's parking by one pushed off its stand", moving("WIA212"), still("WIA683"), true},
	} {
		if got := groundSepCharged(c.a, c.b, views); got != c.want {
			t.Errorf("%s: charged %v, want %v", c.name, got, c.want)
		}
	}
}
