package traffic

import (
	"fmt"
	"time"
)

// Holding for the weather, fuel and diversions on the radio (weather
// operations, step 2; weather_holds.go). CAP 493 gives some words: "no
// traffic delay expected", "delay not determined (number) aircraft holding
// for weather improvement" (S3 Ch1 §17.2, §17.3; S1 Ch4 §13B.1), "MINIMUM
// FUEL" and "MAYDAY, MAYDAY, MAYDAY FUEL" (S1 Ch4 §10A.2, §10A.8). The
// rest is the project's, in the style of the phrases beside it (CAP 413
// not read).

// The weather holds' intents.
const (
	// IntentRequestWeatherHold: the crew electing to hold (CAP 493 S3 Ch1
	// §17.1): "CSA1, RVR below our minima, request holding".
	IntentRequestWeatherHold Intent = "request_weather_hold"
	// IntentRequestDelay: the crew asking for the estimated delay (§10A.1):
	// "CSA1, request estimated delay, able to hold 10 more minutes".
	IntentRequestDelay Intent = "request_delay"
	// IntentDelay: ATC's estimated delay (§10A.4, §16.2, §17.3): "CSA1,
	// delay not determined, 3 aircraft holding for weather improvement",
	// "CSA1, expect 12 minutes delay", "CSA1, roger, expect 30 minutes
	// delay" (to MINIMUM FUEL).
	IntentDelay Intent = "delay"
	// IntentMinimumFuel: "CSA1, MINIMUM FUEL" (§10A.2).
	IntentMinimumFuel Intent = "minimum_fuel"
	// IntentRequestDiversion: "CSA1, request diversion to LKTB".
	IntentRequestDiversion Intent = "request_diversion"
	// IntentWeatherApproach: the crew's intention to attempt a landing, the
	// weather better (§17.2: no instruction to leave the hold before it):
	// "CSA1, request approach".
	IntentWeatherApproach Intent = "weather_approach"
	// IntentApproachTime: an expected approach time (S3 Ch1 §16, §17.4):
	// "CSA1, expected approach time 1432".
	IntentApproachTime Intent = "approach_time"
)

// The weather holds' parameters.
const (
	ParamWeather = "weather" // "1": a hold, a divert for the weather
	ParamHolding = "holding" // aircraft holding for weather improvement
	ParamMinutes = "minutes" // a delay or the fuel left, minutes
)

// RequestWeatherHold is a crew electing to hold for the weather (CAP 493
// S3 Ch1 §17.1): "CSA1, RVR below our minima, request holding"; a cell
// "CSA1, request holding for weather"; the wind "CSA1, wind outside our
// limits, request holding"; every runway closed by its surface "CSA1,
// request holding for the runway condition".
func RequestWeatherHold(pos Position, cs string, why WxHoldReason) Transmission {
	s := cs + ", request holding for weather"
	switch why {
	case WxHoldMinima:
		s = cs + ", RVR below our minima, request holding"
	case WxHoldWind:
		s = cs + ", wind outside our limits, request holding"
	case WxHoldSurface:
		s = cs + ", request holding for the runway condition"
	}
	return pilotTx(pos, cs, IntentRequestWeatherHold, map[string]string{ParamReason: string(why)}, s)
}

// WeatherHold holds an arrival now at fromFt for the weather at fix at
// altFt (ta: as HoldAt): the first at the airport "CSA1, hold at OKLUK as
// published, climb flight level 120, no traffic delay expected" (CAP 493
// S3 Ch1 §17.2; "maintain" or "descend" by fromFt), the next ones "…,
// delay not determined, 2 aircraft holding for weather improvement"
// (§17.3), holding the number already holding. No expected approach
// time: the delay is not known (§16.2, S1 Ch4 §13A).
func WeatherHold(cs, fix string, entry HoldEntry, altFt, fromFt float64, holding int, ta ...float64) Transmission {
	level := levelSaidTA(altFt, ta)
	verb := "maintain"
	switch {
	case fromFt > 0 && altFt > fromFt+300:
		verb = "climb"
	case fromFt > 0 && altFt < fromFt-300:
		verb = "descend"
	}
	s := fmt.Sprintf("%s, hold at %s as published, %s %s, ", cs, fix, verb, level)
	if holding <= 0 {
		s += "no traffic delay expected"
	} else {
		s += fmt.Sprintf("delay not determined, %d aircraft holding for weather improvement", holding)
	}
	return Transmission{Position: PosApproach, Callsign: cs, Intent: IntentHold, Text: s, Params: map[string]string{
		ParamFix: fix, ParamHoldIn: entry.String(), ParamAltitude: fmt.Sprintf("%.0f", altFt), ParamLevel: level,
		ParamWeather: "1", ParamHolding: fmt.Sprint(holding)}}
}

// RequestDelay is a holding crew asking for the estimated delay with
// leftMin of holding fuel (CAP 493 S1 Ch4 §10A.1): "CSA1, request
// estimated delay, able to hold 10 more minutes".
func RequestDelay(pos Position, cs string, leftMin float64) Transmission {
	return pilotTx(pos, cs, IntentRequestDelay, map[string]string{ParamMinutes: fmt.Sprintf("%.0f", leftMin)},
		fmt.Sprintf("%s, request estimated delay, able to hold %.0f more minutes", cs, leftMin))
}

// DelayEstimate is ATC's estimated delay: delayMin below 0 not determined,
// "CSA1, delay not determined, 3 aircraft holding for weather improvement"
// (§17.3); 0 "CSA1, no delay expected"; else "CSA1, expect 12 minutes
// delay", with an expected approach time from WxEATFrom (S3 Ch1 §16.2):
// "CSA1, expect 25 minutes delay, expected approach time 1432".
func DelayEstimate(cs string, delayMin float64, holding int, eat time.Time) Transmission {
	p := map[string]string{ParamHolding: fmt.Sprint(holding)}
	var s string
	switch {
	case delayMin < 0:
		s = fmt.Sprintf("%s, delay not determined, %d aircraft holding for weather improvement", cs, holding)
	case delayMin < 1:
		s = cs + ", no delay expected"
		p[ParamMinutes] = "0"
	default:
		s = fmt.Sprintf("%s, expect %.0f minutes delay", cs, delayMin)
		p[ParamMinutes] = fmt.Sprintf("%.0f", delayMin)
		if !eat.IsZero() && time.Duration(delayMin*float64(time.Minute)) >= WxEATFrom {
			p[ParamExpect] = eat.UTC().Format("1504")
			s += ", expected approach time " + p[ParamExpect]
		}
	}
	return Transmission{Position: PosApproach, Callsign: cs, Intent: IntentDelay, Params: p, Text: s}
}

// MinimumFuel is the crew's "CSA1, MINIMUM FUEL" (CAP 493 S1 Ch4 §10A.2:
// committed to land here, no diversion left).
func MinimumFuel(pos Position, cs string) Transmission {
	return pilotTx(pos, cs, IntentMinimumFuel, nil, cs+", MINIMUM FUEL")
}

// MinimumFuelAck is ATC's answer to MINIMUM FUEL: the estimated delay in
// minutes or no delay (§10A.4): "CSA1, roger, expect 30 minutes delay",
// "CSA1, roger, no delay expected".
func MinimumFuelAck(cs string, delayMin float64) Transmission {
	p := map[string]string{ParamMinutes: fmt.Sprintf("%.0f", max(0, delayMin))}
	s := fmt.Sprintf("%s, roger, expect %.0f minutes delay", cs, delayMin)
	if delayMin < 1 {
		s = cs + ", roger, no delay expected"
	}
	return Transmission{Position: PosApproach, Callsign: cs, Intent: IntentDelay, Params: p, Text: s}
}

// MaydayFuel is a crew's fuel emergency (CAP 493 S1 Ch4 §10A.8: "MAYDAY,
// MAYDAY, MAYDAY FUEL"): "MAYDAY MAYDAY MAYDAY FUEL, Ruzyne Approach,
// CSA1, request priority landing runway 24". ATC's answer is
// AcknowledgeEmergency: priority category A.
func MaydayFuel(pos Position, station, cs, runway string) Transmission {
	text := "MAYDAY MAYDAY MAYDAY FUEL, "
	if station != "" {
		text += station + ", "
	}
	text += cs + ", request priority landing"
	if runway != "" {
		text += " runway " + runway
	}
	return pilotTx(pos, cs, IntentEmergency, map[string]string{ParamLevel: LevelMayday, ParamRunway: runway, ParamStation: station, ParamReason: string(EmergencyFuel)}, text)
}

// RequestDiversion is a crew at the end of its holding fuel: "CSA1,
// request diversion to LKTB".
func RequestDiversion(pos Position, cs, alternate string) Transmission {
	return pilotTx(pos, cs, IntentRequestDiversion, map[string]string{ParamAlternate: alternate}, cs+", request diversion to "+alternate)
}

// WeatherDivert clears an arrival to its alternate for the weather (CAP 493
// S3 Ch1 §18.2 (4), (5): the diversion and, when known, the alternate's
// weather): "CSA1, cleared to LKTB, proceed direct, LKTB RVR 1500 metres"
// (altWx "" unknown: none said).
func WeatherDivert(cs, icao, alternate, altWx string) Transmission {
	s := cs + ", cleared to " + alternate + ", proceed direct"
	if altWx != "" {
		s += ", " + alternate + " " + altWx
	}
	return Transmission{Position: PosApproach, Callsign: cs, Intent: IntentDivert, Text: s,
		Params: map[string]string{ParamAirport: icao, ParamAlternate: alternate, ParamWeather: "1"}}
}

// WeatherApproach is a holding crew's intention to attempt a landing, the
// weather better (CAP 493 S3 Ch1 §17.2): "CSA1, request approach".
func WeatherApproach(pos Position, cs string) Transmission {
	return pilotTx(pos, cs, IntentWeatherApproach, nil, cs+", request approach")
}

// ApproachTime gives a holding arrival its expected approach time (CAP 493
// S3 Ch1 §16.2, §17.4; said in UTC): "CSA1, expected approach time 1432".
func ApproachTime(cs string, eat time.Time) Transmission {
	t := eat.UTC().Format("1504")
	return Transmission{Position: PosApproach, Callsign: cs, Intent: IntentApproachTime, Params: map[string]string{ParamExpect: t}, Text: cs + ", expected approach time " + t}
}

// DivertingInSaid is a diverting arrival's report on its first call to
// approach (CAP 493 S3 Ch1 §19): "diverting to LKPR due weather at LKMT".
func DivertingInSaid(to, from string) string {
	return "diverting to " + to + " due weather at " + from
}
