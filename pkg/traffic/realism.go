package traffic

import (
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"strconv"
	"strings"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
)

// Realism extras: a noise-abatement runway at night, transmissions blocked
// by two stations at once, and crews asking for a longer runway. The rules
// are UK CAA CAP 493 (Section 2 Chapter 1 §23A, the out-of-wind runway) and
// CAP 413 (Chapter 2 §2.79–2.81, simultaneous transmissions); the World
// keeps the settings (world.RealismOps). Numbers no source read gives are
// marked "estimate".

// RealismMode says where the realism extras come from.
type RealismMode string

const (
	// RealismOff: none, the traffic as without them (the zero value: "" is
	// off too).
	RealismOff RealismMode = "off"
	// RealismScripted: only what the host sets: its noise runways, its
	// shares, its crews asking for a longer runway.
	RealismScripted RealismMode = "scripted"
	// RealismRandom: blocked transmissions and longer-runway requests at
	// the level's shares, seeded; the host's settings on top.
	RealismRandom RealismMode = "random"
)

// Active reports a mode that does something.
func (m RealismMode) Active() bool { return m == RealismScripted || m == RealismRandom }

// ParseRealismMode reads a mode by its name ("" off).
func ParseRealismMode(s string) (RealismMode, error) {
	switch m := RealismMode(strings.TrimSpace(s)); m {
	case "", RealismOff:
		return RealismOff, nil
	case RealismScripted, RealismRandom:
		return m, nil
	}
	return RealismOff, fmt.Errorf("traffic: realism mode %q: off, scripted or random", s)
}

// The night a noise runway is preferred in by default, UTC (estimate: CAP
// 493 nominates noise runways but gives no hours; each aerodrome's are its
// own, set per airport).
const (
	NoiseNightFrom  = "22:00"
	NoiseNightUntil = "06:00"
)

// ParseClock reads "HH:MM" (24 h) as minutes after midnight.
func ParseClock(s string) (int, error) {
	h, m, ok := strings.Cut(strings.TrimSpace(s), ":")
	hh, err1 := strconv.Atoi(h)
	mm, err2 := strconv.Atoi(m)
	if !ok || err1 != nil || err2 != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 {
		return 0, fmt.Errorf("traffic: time %q: HH:MM", s)
	}
	return hh*60 + mm, nil
}

// InWindow reports whether now (its UTC clock) is in the window from until
// (minutes after midnight, ParseClock), past midnight when until is before
// from; from == until is the whole day.
func InWindow(now time.Time, from, until int) bool {
	u := now.UTC()
	t := u.Hour()*60 + u.Minute()
	switch {
	case from == until:
		return true
	case from < until:
		return t >= from && t < until
	}
	return t >= from || t < until
}

// BlockedCrewShare is the share of crew calls made over another crew's
// call still being said that block it (CAP 413 §2.79: the controller
// hears both garbled and says "Transmission blocked, say again", §2.80);
// estimates, by the level.
func BlockedCrewShare(l WxLevel) float64 {
	switch l {
	case WxFun:
		return 0.1
	case WxSimulation:
		return 0.5
	}
	return 0.25
}

// BlockedControllerShare is the share of controllers' clearances blocked
// for the crew they are for by another station (§2.81: the crew says
// "Transmission blocked, <station> say again"); estimates, by the level.
func BlockedControllerShare(l WxLevel) float64 {
	switch l {
	case WxFun:
		return 0.002
	case WxSimulation:
		return 0.01
	}
	return 0.005
}

// LongerRunwayShare is the share of departures with a reason to (a heavy
// type, a wet or contaminated runway, a tight take-off run) whose crew asks
// for a longer runway when one is there (CAP 493 S2 Ch1 §23A.4 (4): a pilot
// "may refuse that runway and request permission to use another");
// estimates, by the level.
func LongerRunwayShare(l WxLevel) float64 {
	switch l {
	case WxFun:
		return 0.2
	case WxSimulation:
		return 0.8
	}
	return 0.5
}

// Longer runway: another end is longer by LongerRunwayMinGainM at least
// (its take-off run available), and the own one tight when its run
// available is less than LongerRunwayTightFactor of the type's take-off
// run (estimates).
const (
	LongerRunwayMinGainM    = 400.0
	LongerRunwayTightFactor = 1.4
)

// LongerRunwayRoll reports whether the crew of cs asks for a longer runway
// (share LongerRunwayShare or the host's), the same for the same seed.
func LongerRunwayRoll(seed uint64, cs string, share float64) bool {
	return realismRand(seed, "longer "+cs, 0) < share
}

// realismRand is a number in [0, 1) from the seed, a key and n.
func realismRand(seed uint64, key string, n int) float64 {
	h := fnv.New64a()
	var b [16]byte
	binary.LittleEndian.PutUint64(b[:8], seed)
	binary.LittleEndian.PutUint64(b[8:], uint64(n))
	h.Write(b[:])
	h.Write([]byte(key))
	x := h.Sum64()
	x ^= x >> 33
	x *= 0xff51afd7ed558ccd
	x ^= x >> 33
	return float64(x>>11) / float64(1<<53)
}

// Longer-runway reasons (RequestLongerRunway).
const (
	LongerRunwayPerformance = "performance"
	LongerRunwayWet         = "wet"
	LongerRunwayHeavy       = "heavy"
)

// RequestLongerRunway is a crew asking at its taxi request to depart from
// a longer runway: "CSA1, request taxi, request runway 06 for departure,
// due to performance" (the request as CAP 413 Ch4's taxi example after
// §4.12, "G-CD, request runway 14", and CAP 493 S2 Ch1 §23A.4 (4); "due to performance" is an
// estimate: no source read words the reason; reason, LongerRunway*, is
// kept in ParamReason, not said). Ground answers as any runway
// request: given, or "unable".
func RequestLongerRunway(cs, runway, reason string) Transmission {
	return pilotTx(PosGround, cs, IntentRequestTaxi, map[string]string{ParamRunway: runway, ParamReason: reason},
		cs+", request taxi, request runway "+runway+" for departure, due to performance")
}

// Blocked transmissions (CAP 413 §2.79–2.81).
const (
	// IntentTransmissionBlocked: the controller, two stations heard at once
	// (§2.80).
	IntentTransmissionBlocked Intent = "transmission_blocked"
	// IntentPilotTransmissionBlocked: a crew whose clearance was blocked by
	// another station (§2.81).
	IntentPilotTransmissionBlocked Intent = "pilot_transmission_blocked"
)

// TransmissionBlocked is the controller at pos when two stations
// transmitted at once (CAP 413 §2.80, "Transmission Blocked, (callsign if
// known) say again"): "Transmission blocked, say again", or with cs known
// "Transmission blocked, CSA1 say again".
func TransmissionBlocked(pos Position, cs string) Transmission {
	text := "Transmission blocked, say again"
	if cs != "" {
		text = "Transmission blocked, " + cs + " say again"
	}
	return Transmission{Position: pos, Callsign: cs, Intent: IntentTransmissionBlocked, Text: text, Params: map[string]string{ParamNoReadback: "1"}}
}

// PilotTransmissionBlocked is a crew whose controller's transmission another
// station blocked (CAP 413 §2.81, "Transmission Blocked, Wrayton say again,
// BIGJET 345"): "Transmission blocked, Ruzyne Tower say again, CSA1"; no
// station known, "Transmission blocked, say again, CSA1".
func PilotTransmissionBlocked(pos Position, station, cs string) Transmission {
	text := "Transmission blocked, say again, " + cs
	if station != "" {
		text = "Transmission blocked, " + station + " say again, " + cs
	}
	return pilotTx(pos, cs, IntentPilotTransmissionBlocked, nil, text)
}

// RunwayEndTight reports a take-off of model from end e of r tight: its
// run available (airport.RunwayEnd.TORA) less than LongerRunwayTightFactor
// of the type's take-off run there (RunwayEndLongEnough's run; estimate).
// An empty model, or a runway of no known length: false.
func RunwayEndTight(model string, r airport.Runway, e airport.RunwayEnd, elevationFt float64) bool {
	return model != "" && r.Length > 0 && e.TORA(r.Length) < LongerRunwayTightFactor*takeoffRunFor(model, elevationFt)
}
