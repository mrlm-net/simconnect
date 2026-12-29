package traffic

import "strings"

// Weather operations on the radio: low visibility procedures declared and
// cancelled, the runway's surface, and crews deviating round storm cells
// (weatherops.go, weather_cells.go). UK CAA CAP 493 says what is to be
// said (S2 Ch1 §6B: implementation and cancellation of LVP; S2 Ch7 §2:
// the runway surface; S1 Ch6 §17A: weather avoidance), not the words: it
// points to CAP 413, not read here. The wording below is the project's,
// in the style of the phrases beside it.

// The weather operations' intents.
const (
	// IntentLVP: "All stations, Ruzyne Tower, low visibility procedures in
	// operation" (ParamLVP "on"), "… cancelled" ("off").
	IntentLVP Intent = "lvp"
	// IntentRunwayCondition: "All stations, Ruzyne Tower, runway 24
	// condition code 5 5 5, wet": a significant change (CAP 493 S2 Ch7 §2.1
	// b: "via the use of an all-stations broadcast").
	IntentRunwayCondition Intent = "runway_condition"
	// IntentRequestDeviation: the crew, "CSA1, request deviation left of
	// track for weather"; a departure "CSA1, request heading 270 for
	// weather".
	IntentRequestDeviation Intent = "request_deviation"
	// IntentDeviation: the controller's answer: approved ("CSA1, deviation
	// left approved, when able proceed direct OKLUK"; "…, advise clear of
	// weather"), or the other way round for traffic (ParamUnable: "CSA1,
	// unable deviation left due traffic, turn right heading 120, advise
	// clear of weather"); a departure's heading ("CSA1, turn left heading
	// 270, advise clear of weather").
	IntentDeviation Intent = "deviation"
	// IntentClearOfWeather: the crew round the cell, "CSA1, clear of
	// weather" (CAP 493 S1 Ch6 §17A.5: "report when able to accept vectors
	// back on-track"), "…, proceeding direct OKLUK" when approved so.
	IntentClearOfWeather Intent = "clear_of_weather"
	// IntentWeatherDirect: the controller's direct once clear: "CSA1,
	// proceed direct OKLUK".
	IntentWeatherDirect Intent = "weather_direct"
)

// The weather operations' parameters.
const (
	ParamLVP    = "lvp"    // "on" or "off"
	ParamSide   = "side"   // "left" or "right" of track
	ParamUnable = "unable" // the side asked for, refused
)

// allStations opens a broadcast: "All stations, Ruzyne Tower".
func allStations(station string) string {
	if station == "" {
		return "All stations"
	}
	return "All stations, " + station
}

// LVPBroadcast is the controller at pos (station, e.g. "Ruzyne Tower")
// telling all stations of low visibility procedures put in force (on) or
// cancelled (CAP 493 S2 Ch1 §6B): "All stations, Ruzyne Tower, low
// visibility procedures in operation"; not read back.
func LVPBroadcast(pos Position, station string, on bool) Transmission {
	text, v := ", low visibility procedures in operation", "on"
	if !on {
		text, v = ", low visibility procedures cancelled", "off"
	}
	return Transmission{Position: pos, Intent: IntentLVP, Params: map[string]string{ParamLVP: v, ParamNoReadback: "1"}, Text: allStations(station) + text}
}

// RunwayConditionBroadcast is the controller at pos telling all stations of
// a significant change of the runway's surface (CAP 493 S2 Ch7 §2.1 b):
// "All stations, Ruzyne Tower, runway 24 condition code 5 5 3, wet, wet,
// slush, braking action medium"; said, from RunwayState.Said.
func RunwayConditionBroadcast(pos Position, station, runway, said string) Transmission {
	return Transmission{Position: pos, Intent: IntentRunwayCondition, Params: map[string]string{ParamRunway: runway, ParamNoReadback: "1"}, Text: allStations(station) + ", " + said}
}

// RequestDeviation is a crew asking to deviate side ("left", "right") of
// its track round weather (CAP 493 S1 Ch6 §17A.3): "CSA1, request
// deviation left of track for weather".
func RequestDeviation(pos Position, cs, side string) Transmission {
	return pilotTx(pos, cs, IntentRequestDeviation, map[string]string{ParamSide: side}, cs+", request deviation "+side+" of track for weather")
}

// RequestWeatherHeading is a departure's crew asking for a heading round
// weather on its departure: "CSA1, request heading 270 for weather"
// (heading as said, HeadingSaid).
func RequestWeatherHeading(pos Position, cs, heading string) Transmission {
	return pilotTx(pos, cs, IntentRequestDeviation, map[string]string{ParamHeading: heading}, cs+", request heading "+heading+" for weather")
}

// DeviationApproved approves a deviation side of track: with fix, "CSA1,
// deviation left approved, when able proceed direct OKLUK"; without, "CSA1,
// deviation left approved, advise clear of weather".
func DeviationApproved(pos Position, cs, side, fix string) Transmission {
	s := cs + ", deviation " + side + " approved, "
	if fix != "" {
		s += "when able proceed direct " + fix
	} else {
		s += "advise clear of weather"
	}
	return Transmission{Position: pos, Callsign: cs, Intent: IntentDeviation, Params: map[string]string{ParamSide: side, ParamFix: fix}, Text: s}
}

// DeviationUnable refuses the side asked for, for traffic, and offers the
// other way round (CAP 493 S1 Ch6 §17A.3: "offer an alternative weather
// avoidance clearance"): "CSA1, unable deviation left due traffic, turn
// right heading 120, advise clear of weather".
func DeviationUnable(pos Position, cs, asked, turn, heading string) Transmission {
	s := cs + ", unable deviation " + asked + " due traffic, turn " + turn + " heading " + heading + ", advise clear of weather"
	return Transmission{Position: pos, Callsign: cs, Intent: IntentDeviation, Params: map[string]string{ParamUnable: asked, ParamTurn: turn, ParamHeading: heading}, Text: s}
}

// WeatherHeading gives a departure the heading round weather it asked for:
// "CSA1, turn left heading 270, advise clear of weather".
func WeatherHeading(pos Position, cs, turn, heading string) Transmission {
	s := cs + ", turn " + turn + " heading " + heading + ", advise clear of weather"
	return Transmission{Position: pos, Callsign: cs, Intent: IntentDeviation, Params: map[string]string{ParamTurn: turn, ParamHeading: heading}, Text: s}
}

// ClearOfWeather is the crew round the cell: "CSA1, clear of weather";
// with fix (approved "when able proceed direct"), "CSA1, clear of weather,
// proceeding direct OKLUK".
func ClearOfWeather(pos Position, cs, fix string) Transmission {
	s := cs + ", clear of weather"
	if fix != "" {
		s += ", proceeding direct " + fix
	}
	return pilotTx(pos, cs, IntentClearOfWeather, map[string]string{ParamFix: fix}, s)
}

// WeatherDirect sends the crew clear of weather on to fix: "CSA1, proceed
// direct OKLUK".
func WeatherDirect(pos Position, cs, fix string) Transmission {
	return Transmission{Position: pos, Callsign: cs, Intent: IntentWeatherDirect, Params: map[string]string{ParamFix: fix}, Text: cs + ", proceed direct " + fix}
}

// weatherReadback is the crew's readback of a weather operations
// instruction (Readback); ok false for none.
func weatherReadback(t Transmission) (string, bool) {
	p := t.Params
	switch t.Intent {
	case IntentDeviation:
		switch {
		case p[ParamUnable] != "" || p[ParamSide] == "" && p[ParamHeading] != "":
			return "Turn " + p[ParamTurn] + " heading " + p[ParamHeading] + ", wilco", true
		case p[ParamFix] != "":
			return "Deviating " + p[ParamSide] + ", when able direct " + p[ParamFix], true
		}
		return "Deviating " + p[ParamSide] + ", wilco", true
	case IntentWeatherDirect:
		return "Direct " + p[ParamFix], true
	case IntentApproachTime:
		return "Expected approach time " + p[ParamExpect], true
	}
	return "", false
}

// sideTurn is the turn to a side of track: "left" or "right".
func sideTurn(side string) string {
	if strings.EqualFold(side, "left") {
		return TurnLeft
	}
	return TurnRight
}

// OtherSide is the other side of track.
func OtherSide(side string) string {
	if sideTurn(side) == TurnLeft {
		return "right"
	}
	return "left"
}
