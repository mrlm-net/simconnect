package traffic

import (
	"fmt"
	"time"
)

// Slots and start-up delays on the radio (flow.go). CAP 413 (Ed. 24,
// Chapter 4) gives the start-up words: "start up approved", "expect start
// up at time 35" (§4.10, the time in minutes past the hour), and the
// pushback held for traffic: "negative. Expect one minute delay due B747
// taxiing behind" (§4.11). No source read words the CTOT itself, its
// revision or its cancellation: "slot time 1435", "slot revised, new slot
// time 1512" and "slot cancelled" are the project's (estimate).

// The slot intents.
const (
	// IntentExpectStartUp: ground's start-up time to a crew held for its
	// slot (CAP 413 §4.10): "CSA1, expect start up at time 35".
	IntentExpectStartUp Intent = "expect_start_up"
	// IntentSlotRevised: a new CTOT for a missed slot (an SRM), with the
	// start-up time it gives: "CSA1, slot revised, new slot time 1512,
	// expect start up at time 58".
	IntentSlotRevised Intent = "slot_revised"
	// IntentSlotCancelled: the flight out of its regulation (an SLC):
	// "CSA1, slot cancelled".
	IntentSlotCancelled Intent = "slot_cancelled"
	// IntentPushbackDelay: a push held for traffic taxiing behind (CAP 413
	// §4.11): "CSA1, negative. Expect one minute delay due B747 taxiing
	// behind".
	IntentPushbackDelay Intent = "pushback_delay"
)

// ParamSlot is a CTOT as said, "1435" (UTC); ParamStartUpAt a start-up
// time as said, its minutes ("35").
const (
	ParamSlot      = "slot"
	ParamStartUpAt = "startUpAt"
)

// SlotSaid is a CTOT as said: its hours and minutes, UTC ("1435").
func SlotSaid(t time.Time) string { return t.UTC().Format("1504") }

// minuteSaid is a time as CAP 413 says it for the start-up: its minutes
// past the hour ("time 35"; "time 05").
func minuteSaid(t time.Time) string { return t.UTC().Format("04") }

// ExpectStartUp is ground's answer to a crew asking for start-up before
// its slot allows (CAP 413 §4.10): "CSA1, expect start up at time 35".
func ExpectStartUp(cs string, at time.Time) Transmission {
	return Transmission{Position: PosGround, Callsign: cs, Intent: IntentExpectStartUp,
		Params: map[string]string{ParamStartUpAt: minuteSaid(at)}, Text: cs + ", expect start up at time " + minuteSaid(at)}
}

// SlotRevised is a missed slot's new CTOT and the start-up time it gives:
// "CSA1, slot revised, new slot time 1512, expect start up at time 58"
// (the slot's words estimate, the start-up's CAP 413 §4.10).
func SlotRevised(cs string, ctot, startUp time.Time) Transmission {
	return Transmission{Position: PosGround, Callsign: cs, Intent: IntentSlotRevised,
		Params: map[string]string{ParamSlot: SlotSaid(ctot), ParamStartUpAt: minuteSaid(startUp)},
		Text:   cs + ", slot revised, new slot time " + SlotSaid(ctot) + ", expect start up at time " + minuteSaid(startUp)}
}

// SlotCancelled tells a crew its flight is no longer regulated: "CSA1,
// slot cancelled" (estimate).
func SlotCancelled(cs string) Transmission {
	return Transmission{Position: PosGround, Callsign: cs, Intent: IntentSlotCancelled, Text: cs + ", slot cancelled"}
}

// PushbackHeldFor holds a push for traffic taxiing behind (CAP 413 §4.11):
// "CSA1, negative. Expect one minute delay due B747 taxiing behind";
// what is the traffic's type ("" "traffic"), minutes at least 1.
func PushbackHeldFor(cs string, minutes int, what string) Transmission {
	if what == "" {
		what = "traffic"
	}
	n := "one minute"
	if minutes > 1 {
		n = fmt.Sprintf("%d minutes", minutes)
	}
	return Transmission{Position: PosGround, Callsign: cs, Intent: IntentPushbackDelay,
		Params: map[string]string{ParamDelay: fmt.Sprint(max(minutes, 1))},
		Text:   cs + ", negative. Expect " + n + " delay due " + what + " taxiing behind"}
}
