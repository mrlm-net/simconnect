package world

import (
	"testing"

	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// TestGameDutyIsWhatTheCrewAsked (#107 VECTOR.PRO): a game's wait is charged
// for the clearance the crew asked for, on the position it is with, and only
// while that position is the player's. LKPR Game mode, 2026-12-07: SWR398
// called "Delivery … request clearance to Zurich" and the score charged
// "waiting (awaiting pushback)" every 30 s; and a departure pushed back and
// starting its engines was charged "awaiting taxi" before it asked for taxi.
func TestGameDutyIsWhatTheCrewAsked(t *testing.T) {
	push, taxi := traffic.TaxiAwaitingPushback.String(), traffic.TaxiAwaitingTaxi.String()
	for _, c := range []struct {
		name string
		v    ControlView
		want gameDuty
		ok   bool
	}{
		{"asked delivery for its clearance", ControlView{Kind: "departure", State: push, ATC: "delivery", Manual: true, Actions: []string{"clearance"}},
			gameDuty{"delivery", "its IFR clearance"}, true},
		{"the same, delivery the AI's", ControlView{Kind: "departure", State: push, ATC: "delivery", Actions: []string{"clearance"}}, gameDuty{}, false},
		{"boarding", ControlView{Kind: "departure", State: push, ATC: "ground", Manual: true}, gameDuty{}, false},
		{"asked for pushback", ControlView{Kind: "departure", State: push, ATC: "ground", Manual: true, Request: "pushback", Actions: []string{"pushback", "pushstart"}},
			gameDuty{"ground", "pushback"}, true},
		{"asked for pushback, ground the AI's", ControlView{Kind: "departure", State: push, ATC: "ground", Request: "pushback"}, gameDuty{}, false},
		{"pushed back, starting up", ControlView{Kind: "departure", State: taxi, ATC: "ground", Manual: true}, gameDuty{}, false},
		{"asked for start-up", ControlView{Kind: "departure", State: taxi, ATC: "ground", Manual: true, Request: "start_up"}, gameDuty{"ground", "start-up"}, true},
		{"asked for taxi", ControlView{Kind: "departure", State: taxi, ATC: "ground", Manual: true, Request: "taxi"}, gameDuty{"ground", "taxi"}, true},
		{"vacated", ControlView{Kind: "arrival", State: traffic.ArrivalAwaitingTaxi.String(), ATC: "ground", Manual: true}, gameDuty{"ground", "taxi"}, true},
		{"holding short of its runway", ControlView{Kind: "departure", State: traffic.TaxiHoldingShort.String(), ATC: "tower", Manual: true, HoldingShortOf: "24"},
			gameDuty{"tower", "holding short of 24"}, true},
		{"lined up", ControlView{Kind: "departure", State: traffic.TaxiLinedUp.String(), ATC: "tower", Manual: true}, gameDuty{"tower", "take-off, lined up"}, true},
		{"lined up, tower the AI's", ControlView{Kind: "departure", State: traffic.TaxiLinedUp.String(), ATC: "tower"}, gameDuty{}, false},
		{"arrival awaiting its approach clearance", ControlView{Kind: "arrival", State: traffic.ArrivalApproaching.String(), ATC: "approach", Manual: true, Actions: []string{"clearance"}},
			gameDuty{"approach", "its approach clearance"}, true},
	} {
		got, ok := playerWait(c.v)
		if ok != c.ok || got != c.want {
			t.Errorf("%s: %+v %v, want %+v %v", c.name, got, ok, c.want, c.ok)
		}
	}
}
