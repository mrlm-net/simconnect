package traffic

import (
	"fmt"
	"math"
)

// The special flights' words (special.go).
const (
	// IntentSpecialDelay: a delay a VIP movement causes, its reason said
	// (CAP 413 §4.11 "negative. Expect one minute delay due …", §7.17).
	IntentSpecialDelay Intent = "special_delay"
	// IntentFormationCall: a formation leader's first call, the number of
	// aircraft in it (CAP 493 S1 Ch4 §15A.2); IntentFormationAck the
	// controller's answer, the number said back (§15A.5 (1)).
	IntentFormationCall Intent = "formation_call"
	IntentFormationAck  Intent = "formation_ack"
	// IntentFormationLanding: an element of a formation cleared to land
	// in turn (CAP 413 §10.54).
	IntentFormationLanding Intent = "formation_landing"
	// ParamElement: the element's number; ParamAircraft the formation's
	// number of aircraft.
	ParamElement  = "element"
	ParamAircraft = "aircraft"
)

func minutesSaid(m int) string {
	if m <= 1 {
		return "one minute"
	}
	return fmt.Sprintf("%d minutes", m)
}

// SpecialHeld holds a departure's push or start-up for a VIP movement
// (CAP 413 §4.11, the reason ours): "CSA1, negative. Expect 4 minutes
// delay due special flight"; minutes at least 1.
func SpecialHeld(cs string, minutes int, reason string) Transmission {
	return Transmission{Position: PosGround, Callsign: cs, Intent: IntentSpecialDelay,
		Params: map[string]string{ParamDelay: fmt.Sprint(max(minutes, 1))},
		Text:   cs + ", negative. Expect " + minutesSaid(minutes) + " delay due " + reason}
}

// SpecialDelay tells an arrival the delay a VIP movement gives it (CAP 413
// §7.17: the reason given where not self-evident; the words §4.11's):
// "CSA1, expect 3 minutes delay due special flight".
func SpecialDelay(pos Position, cs string, minutes int, reason string) Transmission {
	return Transmission{Position: pos, Callsign: cs, Intent: IntentSpecialDelay,
		Params: map[string]string{ParamDelay: fmt.Sprint(max(minutes, 1))},
		Text:   cs + ", expect " + minutesSaid(minutes) + " delay due " + reason}
}

// FormationSaid is a formation's call sign as said (CAP 493 S1 Ch4
// §15C.4: the suffix "flight" where the call could be taken for a single
// aircraft; CAP 413 §2.42 "WARLORD 11 Flight"); one aircraft: cs.
func FormationSaid(cs string, n int) string {
	if n > 1 {
		return cs + " flight"
	}
	return cs
}

// FormationCall is a formation leader's first call to station, the number
// of aircraft in it (CAP 493 S1 Ch4 §15A.2): "Prague Approach, CEF21
// flight, formation of 4 aircraft" (the order of the words ours).
func FormationCall(pos Position, station, cs string, n int) Transmission {
	return Transmission{Position: pos, Pilot: true, Callsign: cs, Intent: IntentFormationCall,
		Params: map[string]string{ParamAircraft: fmt.Sprint(n)},
		Text:   station + ", " + FormationSaid(cs, n) + ", formation of " + fmt.Sprint(n) + " aircraft"}
}

// FormationAck is the controller's answer, the number of aircraft said
// back (CAP 493 S1 Ch4 §15A.2, §15A.5 (1)): "CEF21 flight, roger,
// formation of 4 aircraft".
func FormationAck(pos Position, cs string, n int) Transmission {
	return Transmission{Position: pos, Callsign: cs, Intent: IntentFormationAck,
		Params: map[string]string{ParamAircraft: fmt.Sprint(n)},
		Text:   FormationSaid(cs, n) + ", roger, formation of " + fmt.Sprint(n) + " aircraft"}
}

// FormationElementLanding clears element (2, 3 …) of formation cs to land
// behind the one ahead (CAP 413 §10.54 "(Callsign) two, cleared to land in
// turn"): "CEF21 2, cleared to land in turn".
func FormationElementLanding(cs string, element int) Transmission {
	return Transmission{Position: PosTower, Callsign: cs, Intent: IntentFormationLanding,
		Params: map[string]string{ParamElement: fmt.Sprint(element)},
		Text:   fmt.Sprintf("%s %d, cleared to land in turn", cs, element)}
}

// FastJetTraffic is traffic information on a military fast jet (or a
// formation of n) to cs at pos (CAP 413 §5.22–§5.25: o'clock, distance,
// relative movement, "fast moving"; CAP 493 S1 Ch6 §16.2: traffic
// separated from it told "(number) thousand feet above/below", not its
// level; §15A.5 (1) the number of aircraft in a formation; CAP 413's
// "fast jet reported"): "CSA1, traffic, 2 o'clock, 8 miles, crossing left
// to right, formation of 2 fast jets, 2 thousand feet above, fast moving".
func FastJetTraffic(pos Position, cs string, clock int, nm float64, dir string, n int, aboveFt float64) Transmission {
	typ := "fast jet"
	if n > 1 {
		typ = fmt.Sprintf("formation of %d fast jets", n)
	}
	th := int(math.Round(math.Abs(aboveFt) / 1000))
	level := "same level"
	switch {
	case th >= 1 && aboveFt > 0:
		level = fmt.Sprintf("%d thousand feet above", th)
	case th >= 1:
		level = fmt.Sprintf("%d thousand feet below", th)
	}
	t := TrafficInformation(pos, cs, clock, nm, dir, typ, level+", fast moving")
	return t
}
