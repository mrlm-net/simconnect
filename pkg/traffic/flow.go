package traffic

import (
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"strings"
	"time"
)

// Air traffic flow management: departure slots (CTOT) and the start-up
// delays they bring. The rules are the EUROCONTROL ATFCM Users Manual's
// (Wave 2.6), the words CAP 413's (Ed. 24, Chapter 4) where it has them,
// and the aerodrome controller's part CAP 493's (S1 Ch4 §14.1: "the
// controller at the aerodrome is to arrange the traffic so that the
// aircraft departs within the tolerance"). The World keeps the settings
// (world.FlowOps); the rules are here. Numbers no source read gives are
// marked "estimate".

// FlowMode says where departures' slots come from.
type FlowMode string

const (
	// FlowOff: no slots, the traffic as without them (the zero value: ""
	// is off too).
	FlowOff FlowMode = "off"
	// FlowScripted: only the regulations and slots the host sets.
	FlowScripted FlowMode = "scripted"
	// FlowRandom: departures regulated at random by the level, the same for
	// the same seed; the host's regulations and slots on top.
	FlowRandom FlowMode = "random"
)

// Active reports a mode that does something.
func (m FlowMode) Active() bool { return m == FlowScripted || m == FlowRandom }

// ParseFlowMode reads a mode by its name ("" off).
func ParseFlowMode(s string) (FlowMode, error) {
	switch m := FlowMode(strings.TrimSpace(s)); m {
	case "", FlowOff:
		return FlowOff, nil
	case FlowScripted, FlowRandom:
		return m, nil
	}
	return FlowOff, fmt.Errorf("traffic: flow mode %q: off, scripted or random", s)
}

// The slot tolerance window: a regulated flight takes off no earlier than
// SlotEarly before its CTOT and no later than SlotLate after it (ATFCM
// Users Manual 7.3 "the CTOT tolerance window (-5, +10)", 8.2.2.1 d; the
// SIP table, "The slot tolerance (-5' to +10') is available only to ATC and only to organise
// the departure sequence"). SlotExtension: the most a CTOT is extended
// once, for a flight that cannot meet it (2.2 "a CTOT extension of maximum
// 10 minutes"; 8.4.3 "a 10 minute slot extension may be given", once:
// "If a flight has already been given a slot extension no further
// extension should be given").
const (
	SlotEarly     = 5 * time.Minute
	SlotLate      = 10 * time.Minute
	SlotExtension = 10 * time.Minute
)

// SlotWindow is the take-off window of a CTOT (SlotEarly, SlotLate).
func SlotWindow(ctot time.Time) (from, to time.Time) {
	return ctot.Add(-SlotEarly), ctot.Add(SlotLate)
}

// SlotCompliance says how a take-off at tot meets ctot: "early" before its
// window, "late" after it, "in" inside.
func SlotCompliance(ctot, tot time.Time) string {
	from, to := SlotWindow(ctot)
	switch {
	case tot.Before(from):
		return "early"
	case tot.After(to):
		return "late"
	}
	return "in"
}

// COBT is the off-block time a CTOT needs: the CTOT less the taxi time
// (ATFCM Users Manual 8.4.3: "the COBT (CTOT -Taxi time)"), rounded up to
// the whole minute it is said in.
func COBT(ctot time.Time, taxi time.Duration) time.Time {
	return ceilMinute(ctot.Add(-taxi))
}

func ceilMinute(t time.Time) time.Time {
	if r := t.Truncate(time.Minute); !r.Equal(t) {
		return r.Add(time.Minute)
	}
	return t
}

// SlotMissed reports whether a flight not yet off its stand at now can no
// longer take off inside its CTOT's window: its off-block past the COBT by
// more than SlotLate. ATC may then deny its start-up until a revised CTOT
// is issued (ATFCM Users Manual 8.2.2.1 e).
func SlotMissed(ctot time.Time, taxi time.Duration, now time.Time) bool {
	return now.After(COBT(ctot, taxi).Add(SlotLate))
}

// SlotInterval is the time between a regulation's slots: its rate an hour
// spread evenly ("a basic rate of 28 flights per hour, would result in a
// Slot List made up of 112 slots separated from one another by
// approximately 2 minutes", ATFCM Users Manual 8.1.2.1).
func SlotInterval(ratePerHour int) time.Duration {
	if ratePerHour <= 0 {
		return 0
	}
	return time.Hour / time.Duration(ratePerHour)
}

// NextSlot is the first slot of a regulation starting at from with
// ratePerHour at or after etot that none of taken has: flights are placed
// in the slot list in the order of their estimates, first come first
// served (ATFCM Users Manual 8.1.1, 8.1.2.2). A slot is taken by a CTOT
// within half an interval of it. Zero for a rate of 0.
func NextSlot(from time.Time, ratePerHour int, etot time.Time, taken []time.Time) time.Time {
	iv := SlotInterval(ratePerHour)
	if iv <= 0 {
		return time.Time{}
	}
	k := 0
	if etot.After(from) {
		k = int((etot.Sub(from) + iv - 1) / iv)
	}
	for ; ; k++ {
		s := from.Add(time.Duration(k) * iv)
		free := true
		for _, t := range taken {
			if d := t.Sub(s); d > -iv/2 && d < iv/2 {
				free = false
				break
			}
		}
		if free {
			return s.Truncate(time.Minute)
		}
	}
}

// The regulation reasons (ATFCM Users Manual Annex D, "NM Regulation
// Reasons"): shown in the view, never said (no source gives the words).
const (
	FlowReasonATCCapacity       = "ATC capacity"       // C
	FlowReasonATCStaffing       = "ATC staffing"       // S
	FlowReasonATCEquipment      = "ATC equipment"      // T
	FlowReasonWeather           = "weather"            // W
	FlowReasonAerodromeCapacity = "aerodrome capacity" // G
)

// flowRandomReasons: those a random regulation gives, equally often
// (estimate: no source gives their shares).
var flowRandomReasons = []string{FlowReasonATCCapacity, FlowReasonATCStaffing, FlowReasonWeather, FlowReasonAerodromeCapacity}

// FlowRegulatedShare is the share of departures given a slot in mode
// random, by level (estimate: no source read gives it).
func FlowRegulatedShare(l WxLevel) float64 {
	switch l {
	case WxFun:
		return 0.1
	case WxSimulation:
		return 0.3
	}
	return 0.2
}

// FlowDelayRange is the delay a random slot gives past the flight's
// estimate, by level (estimate).
func FlowDelayRange(l WxLevel) (min, max time.Duration) {
	switch l {
	case WxFun:
		return 5 * time.Minute, 15 * time.Minute
	case WxSimulation:
		return 15 * time.Minute, 45 * time.Minute
	}
	return 10 * time.Minute, 30 * time.Minute
}

// FlowCancelShare is the share of missed slots that get no new CTOT but
// leave the regulation (an SLC, ATFCM Users Manual 2.2: "You will receive
// either: SRM, SLC or FLS") in mode random (estimate).
const FlowCancelShare = 0.25

// The taxi-out estimate a CTOT's COBT is worked back with, beside the
// drive along the taxi route (ATFCM Users Manual 8.1.10.1: a default taxi
// time per runway, overridden by the flight's): the start-up on a stand
// it taxis out of, and from the holding point to airborne, the ready call
// and the line-up included (estimates; FlowLineUpTime set so the World's
// departures at LKPR and EDDF took off within a minute of their CTOT).
const (
	FlowStartUpTime = time.Minute
	FlowLineUpTime  = 2 * time.Minute
)

// FlowRoll is a departure's random slot (mode random): whether it is
// regulated, how long past its estimate its CTOT is (whole minutes) and
// the reason; the same for the same seed and call sign.
func FlowRoll(seed uint64, cs string, l WxLevel) (regulated bool, delay time.Duration, reason string) {
	u := flowRand(seed, cs, 0)
	if u >= FlowRegulatedShare(l) {
		return false, 0, ""
	}
	lo, hi := FlowDelayRange(l)
	d := lo + time.Duration(flowRand(seed, cs, 1)*float64(hi-lo))
	reason = flowRandomReasons[int(flowRand(seed, cs, 2)*float64(len(flowRandomReasons)))%len(flowRandomReasons)]
	return true, d.Truncate(time.Minute), reason
}

// FlowRevisedDelay is the delay past its new estimate a random SRM gives
// the n-th time a flight's slot is revised (estimate: the level's range).
func FlowRevisedDelay(seed uint64, cs string, n int, l WxLevel) time.Duration {
	lo, hi := FlowDelayRange(l)
	return (lo + time.Duration(flowRand(seed, cs, 10+2*n)*float64(hi-lo))).Truncate(time.Minute)
}

// FlowCancels reports whether the n-th missed slot of cs is answered with
// an SLC (FlowCancelShare) in mode random.
func FlowCancels(seed uint64, cs string, n int) bool {
	return flowRand(seed, cs, 11+2*n) < FlowCancelShare
}

// flowRand is a number in [0, 1) from the seed, the call sign and n.
func flowRand(seed uint64, cs string, n int) float64 {
	h := fnv.New64a()
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], seed^0xf10f)
	h.Write(b[:])
	h.Write([]byte(strings.ToUpper(cs)))
	binary.LittleEndian.PutUint64(b[:], uint64(n))
	h.Write(b[:])
	return float64(h.Sum64()>>11) / float64(1<<53)
}
