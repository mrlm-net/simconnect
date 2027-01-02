package traffic

import (
	"fmt"
	"strings"
)

// The pilot side of the radio (#417): requests and reports our pilots
// make, their first call on each frequency, the readbacks of clearances,
// and the check of a readback against the clearance with the correction a
// controller gives.

// Pilot intents.
const (
	IntentReadback           Intent = "readback"            // a clearance read back
	IntentUnableIntersection Intent = "unable_intersection" // the crew declines an intersection (#1030)
	IntentRequestWeather     Intent = "request_weather"     // the crew asks for the wind and QNH
	IntentEstablished        Intent = "established"         // the crew reports established on the localizer
	IntentRequestDirect      Intent = "request_direct"      // the crew asks to fly direct to a fix
	IntentRequestStandDelay  Intent = "request_stand_delay" // the crew asks to stay on the stand a while (#621)
	IntentRequestClearance   Intent = "request_clearance"   // the departure clearance, first call to delivery
	IntentRequestStartUp     Intent = "request_start_up"    // ready for start-up, first call to ground
	IntentRequestPushback    Intent = "request_pushback"    // ready for push
	IntentRequestTaxi        Intent = "request_taxi"        // ready to taxi
	IntentUnableRunway       Intent = "unable_runway"       // a runway too short for its take-off refused (#1232)
	IntentRequestDescent     Intent = "request_descent"     // ready to descend, to the centre or approach (#686)
	IntentRequestClimb       Intent = "request_climb"       // level at its cleared level, asking for its cruising level (#1096)
	IntentRequestApproach    Intent = "request_approach"    // near its clearance limit, asking for its approach (#1096)
	IntentReadyDeparture     Intent = "ready_departure"     // holding short of the runway, ready for departure
	IntentHoldingShort       Intent = "holding_short"       // stopped short of a runway to cross
	IntentCheckIn            Intent = "check_in"            // first call on a frequency
	IntentTCASRA             Intent = "tcas_ra"             // a crew flying a TCAS RA (#450)
	IntentClearOfConflict    Intent = "clear_of_conflict"   // the RA over, back to the clearance
	IntentVacated            Intent = "vacated"             // runway vacated
	IntentCorrection         Intent = "correction"          // controller: negative, the clearance again
	IntentSayAgain           Intent = "say_again"           // controller: say again
)

// Pilot parameters.
const (
	ParamInfo  = "information" // the ATIS letter on a first call
	ParamState = "report"      // a first call's report as said: "holding short runway 24"
)

// pilotTx is a transmission said by the pilot of cs to position pos.
func pilotTx(pos Position, cs string, in Intent, p map[string]string, text string) Transmission {
	return Transmission{Position: pos, Pilot: true, Callsign: cs, Intent: in, Params: p, Text: text}
}

// RequestClearance is a departure asking delivery for its clearance, its
// first call: "Ruzyne Delivery, CSA123, stand A4, information Bravo,
// request clearance to Frankfurt" (the order of CAP 413 4.9; the request
// wording itself is not in Doc 4444: docs/traffic-phraseology.md).
func RequestClearance(station, cs, stand, info, destination string) Transmission {
	p := map[string]string{ParamStation: station, ParamStand: stand, ParamInfo: info, ParamDest: destination}
	text := cs
	if station != "" {
		text = station + ", " + cs
	}
	req := "request clearance"
	if destination != "" {
		req += " to " + destination
	}
	return pilotTx(PosDelivery, cs, IntentRequestClearance, p, fmt.Sprintf("%s, stand %s%s, %s", text, standSaid(stand), withInfo(info), req))
}

// RequestPushback is a departure ready on its stand, its first call to
// ground: "Ruzyne Ground, CSA123, stand A4, information Bravo, request
// pushback" (Doc 4444 12.3.4.4 a, the order of CAP 413 4.9); station ""
// when already in contact.
func RequestPushback(station, cs, stand, info string) Transmission {
	return firstCall(IntentRequestPushback, station, cs, stand, info, "request pushback")
}

// RequestPushbackAndStartUp asks for both in one call: "Ruzyne Ground,
// CSA123, stand C22, request pushback and start up".
func RequestPushbackAndStartUp(station, cs, stand, info string) Transmission {
	t := firstCall(IntentRequestPushback, station, cs, stand, info, "request pushback and start up")
	t.Params[ParamStartUp] = "1"
	return t
}

// RequestStartUp asks for the start-up once the tug has gone: "CSA123,
// request start up" (Doc 4444 12.3.4.3 a); with station and stand as a
// first call.
func RequestStartUp(station, cs, stand, info string) Transmission {
	return firstCall(IntentRequestStartUp, station, cs, stand, info, "request start up")
}

// RequestTaxiFirst is a light aircraft's first call to ground, from where
// it is parked: "Innsbruck Ground, OKLUX, stand 14, information Alpha,
// request taxi". No start-up and no pushback to ask for (CAP 413 4.12).
func RequestTaxiFirst(station, cs, stand, info string) Transmission {
	return firstCall(IntentRequestTaxi, station, cs, stand, info, "request taxi")
}

// firstCall is "[station, ]cs[, stand (stand)][, information (info)], req".
func firstCall(in Intent, station, cs, stand, info, req string) Transmission {
	p := map[string]string{ParamStation: station, ParamStand: stand, ParamInfo: info}
	text := cs
	if station != "" {
		text = station + ", " + cs
	}
	if stand != "" {
		text += ", stand " + standSaid(stand)
	}
	return pilotTx(PosGround, cs, in, p, text+withInfo(info)+", "+req)
}

// EstablishedReport is a crew established on the localizer, as asked in
// the approach clearance: "Localizer established runway 24, CSA1" (CAP
// 413 6.27).
func EstablishedReport(cs, runway string) Transmission {
	return pilotTx(PosApproach, cs, IntentEstablished, map[string]string{ParamRunway: runway}, "Localizer established runway "+runway+", "+cs)
}

// EstablishedReportFor is EstablishedReport for an approach of kind (as
// ApproachClearance.Kind: "ILS", "RNP", "VOR"; "" or ILS the localizer):
// "Established RNP runway 25R, CSA1", as the tower check-in says it (the
// project's wording for other than the localizer). ApproachVisual: the
// final, FinalReport.
func EstablishedReportFor(cs, runway, kind string) Transmission {
	if strings.EqualFold(kind, ApproachVisual) {
		return FinalReport(cs, runway, false)
	}
	if kind == "" || strings.EqualFold(kind, "ILS") || strings.EqualFold(kind, "LOC") {
		return EstablishedReport(cs, runway)
	}
	return pilotTx(PosApproach, cs, IntentEstablished, map[string]string{ParamRunway: runway, ParamApproach: kind},
		"Established "+kind+" runway "+runway+", "+cs)
}

// ApproachVisual is the approach kind (EstablishedReportFor) of an arrival
// to a runway with no instrument approach: there is no localizer or
// approach track to be established on, only the final.
const ApproachVisual = "visual"

// FinalReport is a crew on a visual final reporting it, as asked to report
// established: "Final runway 10, WIA527" (CAP 413 4.90: "G-CD, final
// [Runway 27]"); long: "Long final runway 10", farther out than
// LongFinalNM (CAP 413 4.80 note: "Long Final" turning onto the final
// more than 4 NM from touchdown, or 8 NM out on a straight-in; "Final"
// at 4 NM).
func FinalReport(cs, runway string, long bool) Transmission {
	s := "Final runway "
	if long {
		s = "Long final runway "
	}
	return pilotTx(PosApproach, cs, IntentEstablished, map[string]string{ParamRunway: runway, ParamApproach: ApproachVisual}, s+runway+", "+cs)
}

// LongFinalNM: a visual final reported farther than this from touchdown
// is a long final (CAP 413 4.80 note: 4 NM).
const LongFinalNM = 4.0

// RequestWeather is a crew asking for the weather: "Ruzyne Tower, CSA1,
// request weather". The wording is the project's (no source read gives
// one); the answer is WeatherReport.
func RequestWeather(pos Position, cs string) Transmission {
	return pilotTx(pos, cs, IntentRequestWeather, nil, cs+", request weather")
}

// RequestDirect is a crew asking to fly direct to fix: "CSA1, request
// direct GOLOP" (the project's wording); the answer is ClearedDirectTo.
// RequestStandDelay is a crew on its stand asking to push later (#621):
// "Ruzyne Ground, CSA123, stand B9, request delay on stand, about 10
// minutes, waiting for passengers".
func RequestStandDelay(station, cs, stand string, minutes int, why string) Transmission {
	text := fmt.Sprintf("%s, stand %s, request delay on stand, about %d minutes", cs, standSaid(stand), minutes)
	if why != "" {
		text += ", " + why
	}
	if station != "" {
		text = station + ", " + text
	}
	return pilotTx(PosGround, cs, IntentRequestStandDelay, map[string]string{ParamStand: stand}, text)
}

func RequestDirect(pos Position, cs, fix string) Transmission {
	return pilotTx(pos, cs, IntentRequestDirect, map[string]string{ParamFix: fix}, cs+", request direct "+fix)
}

// RequestDescent is a crew ready to descend, to the centre or approach:
// "CSA123, request descent" (#686).
func RequestDescent(pos Position, cs string) Transmission {
	return pilotTx(pos, cs, IntentRequestDescent, nil, cs+", request descent")
}

// RequestClimb is a crew level at the level it was cleared to asking for
// its cruising level (#1096): "CSA1, request climb to flight level 360".
func RequestClimb(pos Position, cs, level string) Transmission {
	return pilotTx(pos, cs, IntentRequestClimb, nil, cs+", request climb to "+level)
}

// RequestApproachClearance is a crew nearing its clearance limit (the end
// of its STAR) without an approach clearance, asking for one before it
// holds there (#1096): "CSA1, approaching LOMKI, request approach
// clearance" (the project's wording).
func RequestApproachClearance(pos Position, cs, fix string) Transmission {
	return pilotTx(pos, cs, IntentRequestApproach, nil, cs+", approaching "+fix+", request approach clearance")
}

// UnableIntersection is a crew declining the intersection it was cleared
// to, for the full length (#1030): "Unable intersection, request full
// length, CSA1" (the project's wording).
func UnableIntersection(cs string) Transmission {
	return pilotTx(PosGround, cs, IntentUnableIntersection, nil, "Unable intersection, request full length, "+cs)
}

// RequestTaxiIntersection is a departure ready to taxi asking to take the
// runway from an intersection: "CSA1, request taxi, intersection B"
// (Doc 4444 12.3.4.7 a, its intentions; #621).
func RequestTaxiIntersection(cs, entry string) Transmission {
	return pilotTx(PosGround, cs, IntentRequestTaxi, map[string]string{ParamEntry: entry}, cs+", request taxi, intersection "+entry)
}

// RequestTaxiIntersectionFor is RequestTaxiIntersection with the runway
// said ("" none): "CSA1, request taxi, runway 06 at B" (the
// user: the intersection alone does not say which runway).
func RequestTaxiIntersectionFor(cs, runway, entry string) Transmission {
	if runway == "" {
		return RequestTaxiIntersection(cs, entry)
	}
	return pilotTx(PosGround, cs, IntentRequestTaxi, map[string]string{ParamEntry: entry, ParamRunway: runway}, cs+", request taxi, runway "+runway+" at "+entry)
}

// RunwayTooShort is a crew on pos refusing runway, too short for its
// take-off, and asking for its own (#1232): "CSA1, unable runway 06,
// request runway 24 for departure". The request is RequestTaxiRunway's
// wording; "unable" is not quoted in docs/traffic-phraseology.md.
func RunwayTooShort(pos Position, cs, runway, own string) Transmission {
	return pilotTx(pos, cs, IntentUnableRunway, map[string]string{ParamRunway: own}, cs+", unable runway "+runway+", request runway "+own+" for departure")
}

// RequestTaxiRunway is a crew asking to depart from another runway than
// the one it was cleared for (#621): "CSA1, request taxi, request runway 30
// for departure".
func RequestTaxiRunway(cs, runway string) Transmission {
	return pilotTx(PosGround, cs, IntentRequestTaxi, map[string]string{ParamRunway: runway}, cs+", request taxi, request runway "+runway+" for departure")
}

// UnableRunway is ground's answer when the runway a crew asked for cannot be
// given: "CSA1, unable, runway 24 in use".
func UnableRunway(cs, inUse string) Transmission {
	return Transmission{Position: PosGround, Callsign: cs, Intent: IntentAcknowledge, Text: cs + ", unable, runway " + inUse + " in use"}
}

// RequestTaxi is a departure pushed back and ready to taxi.
func RequestTaxi(cs string) Transmission {
	return pilotTx(PosGround, cs, IntentRequestTaxi, nil, cs+", request taxi")
}

// RequestTaxiFrom is a departure still on its stand (no pushback) asking
// for taxi, saying where it is, as the ICAO Phraseology Reference Guide
// has it ("Metro Ground, Big Jet 345 Stand B1, request taxi"): "CSA1,
// stand B1, request taxi".
func RequestTaxiFrom(cs, stand string) Transmission {
	if stand == "" {
		return RequestTaxi(cs)
	}
	return pilotTx(PosGround, cs, IntentRequestTaxi, map[string]string{ParamStand: stand}, cs+", stand "+standSaid(stand)+", request taxi")
}

// HoldingShortReport is a crew stopped short of a runway it is to cross,
// at taxiway at ("" none): "CSA1, holding short of runway 12 at F".
func HoldingShortReport(cs, runway, at string) Transmission {
	text := fmt.Sprintf("%s, holding short of runway %s", cs, runway)
	if at != "" {
		text += " at " + at
	}
	return pilotTx(PosGround, cs, IntentHoldingShort, map[string]string{ParamRunway: runway, ParamEntry: at}, text)
}

// ReadyForDeparture is a departure holding short of its runway, at entry
// for an intersection departure ("" full length): "CSA1, holding short
// runway 24 at Z, ready for departure".
func ReadyForDeparture(cs, runway, entry string) Transmission {
	return pilotTx(PosTower, cs, IntentReadyDeparture, map[string]string{ParamRunway: runway, ParamEntry: entry},
		fmt.Sprintf("%s, %s, ready for departure", cs, HoldingShortSaid(runway, entry)))
}

// ReadyForDepartureTo is ReadyForDeparture as the first call on the
// tower's frequency, the station first: "Ruzyne Tower, CSA1, holding short
// runway 24, ready for departure" (CAP 413 Figure 6).
func ReadyForDepartureTo(station, cs, runway, entry string) Transmission {
	t := ReadyForDeparture(cs, runway, entry)
	if station != "" {
		t.Text = station + ", " + t.Text
		t.Params = cloneParams(t.Params, ParamStation, station)
	}
	return t
}

// HoldingShortSaid is where a departure holds as its crew says it:
// "holding short runway 24", "holding short runway 24 at Z" for an
// intersection.
func HoldingShortSaid(runway, entry string) string {
	s := "holding short runway " + runway
	if entry != "" {
		s += " at " + entry
	}
	return s
}

// TaxiingToSaid is a departure on its way to the runway as its crew says
// it on first calling tower: "taxiing to runway 24", "taxiing to runway 24
// at Z" for an intersection.
func TaxiingToSaid(runway, entry string) string {
	s := "taxiing to runway " + runway
	if entry != "" {
		s += " at " + entry
	}
	return s
}

// Vacated reports the runway vacated: "CSA123, runway vacated" (Doc 4444
// 12.3.4.7 z).
func Vacated(cs, runway string) Transmission {
	return pilotTx(PosGround, cs, IntentVacated, map[string]string{ParamRunway: runway}, cs+", runway vacated")
}

// VacatedAt is Vacated as the first call on ground's frequency, with the
// runway and the taxiway it left by ("" none; station "" none): "Ruzyne
// Ground, CSA1, runway 24 vacated via D" (the project's wording, as its
// own arrivals call ground).
func VacatedAt(station, cs, runway, via string) Transmission {
	text := cs + ", runway " + runway + " vacated"
	if runway == "" {
		text = cs + ", runway vacated"
	}
	if via != "" {
		text += " via " + via
	}
	if station != "" {
		text = station + ", " + text
	}
	return pilotTx(PosGround, cs, IntentVacated, map[string]string{ParamRunway: runway, ParamStation: station, ParamTaxiways: via}, text)
}

// CheckIn is the first call on a new frequency: "Ruzyne Tower, CSA123,
// established ILS runway 24" (report: what it is doing; info: the ATIS
// letter, on the first call of all).
func CheckIn(pos Position, station, cs, report, info string) Transmission {
	text := station + ", " + cs
	if report != "" {
		text += ", " + report
	}
	return pilotTx(pos, cs, IntentCheckIn, map[string]string{ParamStation: station, ParamState: report, ParamInfo: info}, text+withInfo(info))
}

// VFRForLanding is a VFR arrival's first call to the tower (Doc 4444
// 12.3.4.13 a, d): "Ruzyne Tower, OKABC, Cessna 172, 5 miles north, 2000
// feet, information Alpha, for landing" (typ, position and level as said;
// info "" when no ATIS).
func VFRForLanding(station, cs, typ, position, level, info string) Transmission {
	text := station + ", " + cs
	for _, s := range []string{typ, position, level} {
		if s != "" {
			text += ", " + s
		}
	}
	return pilotTx(PosTower, cs, IntentVFRForLanding, map[string]string{ParamStation: station, ParamType: typ, ParamCircuit: position, ParamLevel: level, ParamInfo: info},
		text+withInfo(info)+", for landing")
}

// CircuitReport is a report of the position in the circuit (12.3.4.14 a):
// "OKABC, downwind".
func CircuitReport(cs, position string) Transmission {
	return pilotTx(PosTower, cs, IntentCircuitReport, map[string]string{ParamCircuit: position}, cs+", "+position)
}

func withInfo(info string) string {
	if info == "" {
		return ""
	}
	return ", information " + info
}

// Readback is the pilot's readback of controller transmission t, the ICAO
// way: what must be read back (runway, holding point, limits, levels,
// headings, speeds, frequencies), then the call sign. ok is false for
// transmissions not read back.
func Readback(t Transmission) (Transmission, bool) {
	p := t.Params
	cs := t.Callsign
	if p[ParamNoReadback] != "" {
		return Transmission{}, false
	}
	// An instruction joined to the call (Joined): the call's own readback,
	// if it has one, then the joined one's ("identified" alone has none:
	// live in MyCrew, identified + cleared ILS approach read back nothing).
	if also := p[ParamAlsoReadback]; also != "" {
		own := t
		own.Params = map[string]string{}
		for k, v := range p {
			if k != ParamAlsoSaid && k != ParamAlsoReadback {
				own.Params[k] = v
			}
		}
		s := capital(also)
		if rb, ok := Readback(own); ok {
			s = strings.TrimSuffix(rb.Text, ", "+cs) + ", " + also
		}
		return pilotTx(t.Position, cs, IntentReadback, cloneParams(p, ParamIntent, string(t.Intent)), s+", "+cs), true
	}
	var s string
	// The readbacks as docs/traffic-phraseology.md quotes them (Doc 4444
	// 4.5.7.5, CAP 413 examples): the clearance's items, then the call sign.
	if t.Phraseology == PhraseologyFAA {
		// The FAA's: the clearance as given, without the call sign (AIM
		// 4-4-7), for those worded the FAA's way.
		if said, ok := phraseFAA(cs, t.Intent, p); ok && t.Intent != IntentIdentified {
			s = capital(strings.TrimPrefix(said, cs+", "))
			rb := pilotTx(t.Position, cs, IntentReadback, cloneParams(p, ParamIntent, string(t.Intent)), s+", "+cs)
			rb.Phraseology = PhraseologyFAA
			return rb, true
		}
	}
	switch t.Intent {
	case IntentTrafficInfo:
		s = "Looking out" // traffic information is acknowledged, not read back
	case IntentWeather:
		s = "QNH " + p[ParamQNH] // the pressure setting is read back (4.5.7.5.1)
		if p[ParamQNH] == "" {
			return Transmission{}, false
		}
	case IntentDirectTo:
		s = "Cleared direct to " + p[ParamFix]
	case IntentSquawk:
		s = "Squawk " + p[ParamSquawk] // an SSR code is read back (Doc 4444 4.5.7.5.1)
	case IntentSquawkIdent:
		s = "Squawk ident"
	case IntentPresentHeading:
		s = "Continue present heading"
	case IntentVector:
		switch {
		case p[ParamFix] != "":
			s = "Resume own navigation direct " + p[ParamFix]
		case p[ParamTurn] != "":
			s = "Turn " + p[ParamTurn] + " heading " + p[ParamHeading]
		default:
			s = "Fly heading " + p[ParamHeading]
		}
	case IntentIdentified:
		if p[ParamLevel] == "" {
			return Transmission{}, false // identification alone needs no readback
		}
		s = "Climb to " + p[ParamLevel]
	case IntentDepartureClearance:
		s = capital(departureClearance(p)) // CAP 413 2.68
	case IntentRevisedDeparture:
		s = readbackRevised(t) // CAP 413 4.38: "Holding, …"
	case IntentArrivalClearance:
		s = capital(arrivalClearance(p))
	case IntentApproachClearance:
		s = capital(approachClearance(p))
	case IntentStartUp:
		s = "Start up approved"
	case IntentPushback:
		s = "Pushback approved"
		if p[ParamStartUp] != "" {
			s = "Pushback and start up approved"
		}
		if p[ParamFacing] != "" {
			s += ", facing " + p[ParamFacing]
		}
		if p[ParamReport] != "" {
			s += ", wilco" // a request to report: will comply
		}
	case IntentTaxi:
		if p[ParamStand] != "" {
			s = "Taxi to stand " + standSaid(p[ParamStand])
		} else {
			s = fmt.Sprintf("Taxi to and hold short of runway %s%s", p[ParamRunway], strings.Replace(entryOf(p), " ", " at ", 1))
		}
		if p[ParamTaxiways] != "" {
			s += " via " + p[ParamTaxiways]
		}
		s += holdShortSaid(p) // read back (Doc 4444 4.5.7.5.1 b)
	case IntentGiveWay:
		s = "Giving way to the " + p[ParamGiveWay]
	case IntentFollowTaxi:
		s = "Follow the " + p[ParamGiveWay]
	case IntentRunwayChange:
		s = capital(strings.TrimPrefix(runwayChange(p), "runway change, "))
	case IntentTaxiLimit:
		if p[ParamLimit] == "" {
			s = "Holding at the marked point"
		} else {
			s = "Holding short of " + p[ParamLimit] // 12.3.4.8 note
		}
	case IntentReportAt, IntentReportLeavingZone:
		s = "Wilco" // a request to report: will comply
	case IntentFrequencyChange:
		s = "Frequency change approved"
		if p[ParamSquawk] != "" {
			s += ", squawk " + p[ParamSquawk]
		}
	case IntentJoinCircuit:
		s = fmt.Sprintf("Join %s runway %s", p[ParamCircuit], p[ParamRunway])
		if p[ParamQNH] != "" {
			s += ", QNH " + p[ParamQNH] // the pressure setting is read back (4.5.7.5.1)
		}
	case IntentStraightIn:
		s = "Straight-in approach runway " + p[ParamRunway]
		if p[ParamQNH] != "" {
			s += ", QNH " + p[ParamQNH]
		}
	case IntentFollow:
		s = "Number " + p[ParamNumber]
	case IntentCircuitInstr, IntentCircuitDelay:
		// "extend downwind, I'll call your base" is read back "extend
		// downwind": the base call is the controller's part.
		instr, _, _ := strings.Cut(p[ParamInstr], ", I'll call")
		s = capital(instr)
	case IntentTouchAndGo:
		s = "Cleared touch and go"
		if p[ParamInstr] != "" {
			s = "Cleared " + p[ParamInstr]
		}
	case IntentFullStop:
		s = "Make full stop"
	case IntentCross:
		s = "Cross runway " + p[ParamRunway]
		if p[ParamBehind] != "" {
			s = fmt.Sprintf("Behind the landing %s, cross runway %s, behind", p[ParamBehind], p[ParamRunway])
		}
	case IntentLineUp:
		s = capital(runwayAt(p)) + ", line up and wait"
		if p[ParamBacktrack] != "" {
			s = "Enter " + runwayAt(p) + " and backtrack, line up and wait"
		}
		if p[ParamBehind] != "" {
			s = fmt.Sprintf("Behind the %s %s, line up and wait runway %s, behind", behindHow(p), p[ParamBehind], p[ParamRunway])
		}
	case IntentTakeoff:
		s = capital(runwayAt(p)) + ", cleared for take-off" // CAP 413: runway first
		if p[ParamRush] != "" {
			s = capital(runwayAt(p)) + ", cleared for immediate take-off"
		}
		if p[ParamNoDelay] != "" {
			s += ", no delay"
		}
	case IntentLanding:
		s = fmt.Sprintf("Runway %s, cleared to land", p[ParamRunway])
	case IntentHoldPosition:
		s = "Hold position" // read back as given (the project's choice over Doc 4444 12.3.4.8 note's "Holding")
	case IntentContinueTaxi:
		s = "Continue taxi"
	case IntentHoldShort:
		s = "Holding short of " + p[ParamLimit] // 12.3.4.8 note
	case IntentDepartureOrder:
		s = "Wilco" // CAP 413 4.20
		if queueSaid(p[ParamNumber]) {
			s = "Holding short of runway " + p[ParamRunway] // 12.3.4.8 note
		}
	case IntentCancelTakeoff:
		s = "Holding" // 12.3.4.8 note, 12.3.4.11 c
	case IntentStop:
		s = "Stopping"
	case IntentAfterDeparture:
		s = "After departure climb to " + p[ParamAltitude] + " feet"
	case IntentAfterDepartureTurn:
		s = "After departure turn " + p[ParamTurn] + " heading " + p[ParamHeading]
	case IntentEmergencyCancelAck:
		if p[ParamSquawk] == "" {
			return Transmission{}, false // nothing to read back
		}
		s = "Squawk " + p[ParamSquawk]
	case IntentEmergencyAck:
		s = "Squawk " + p[ParamSquawk] + ", number one"
		if p[ParamRunway] != "" {
			s += ", runway " + p[ParamRunway]
		}
	case IntentExpectDelay:
		s = "Expect delay"
		if p[ParamDelay] != "" {
			s = "Expect " + p[ParamDelay] + " minutes delay"
		}
	case IntentGoAround:
		s = "Going around" + goAroundInstr(p)
	case IntentSequence:
		var parts []string
		if p[ParamNumber] != "" {
			parts = append(parts, "number "+p[ParamNumber])
		}
		if p[ParamSpeed] != "" {
			parts = append(parts, "reduce speed to "+p[ParamSpeed]+" knots")
		}
		if p[ParamFinalSpeed] != "" {
			parts = append(parts, "reduce to final approach speed")
		}
		s = strings.Join(parts, ", ")
		if s != "" {
			s = strings.ToUpper(s[:1]) + s[1:]
		}
	case IntentDirect:
		s = "Direct to final"
	case IntentHold:
		s = fmt.Sprintf("Hold at %s as published, maintain %s", p[ParamFix], p[ParamLevel])
	case IntentAirportClosed:
		s = "Expect holding"
	case IntentDivert:
		s = "Cleared to " + p[ParamAlternate] + ", proceed direct"
	case IntentLeaveHold:
		s = "Leaving " + p[ParamFix]
	case IntentHoldLevel:
		s = "Descend to " + p[ParamLevel]
	case IntentSpeed:
		verb := "Increase"
		if p[ParamSlower] == "true" {
			verb = "Reduce"
		}
		s = verb + " speed to " + spokenSpeed(p[ParamSpeed])
		if p[ParamRush] != "" {
			s += ", expedite"
		}
		if p[ParamResume] == "true" {
			s = "Resume normal speed"
		}
	case IntentLevel:
		s = capital(p[ParamClimb]) + " to " + p[ParamLevel]
		if p[ParamRush] != "" {
			s = capital(levelExpedited(p))
		}
		switch p[ParamClimb] {
		case "stop":
			s = "Stop descent at " + p[ParamLevel]
		case "stop climb":
			s = "Stop climb at " + p[ParamLevel]
		case "maintain":
			s = "Maintain " + p[ParamLevel]
		case "continue climb", "continue descent":
			s = capital(levelVerb(p[ParamClimb])) + " to " + p[ParamLevel]
		}
	case IntentDescendVia:
		s = capital(descendVia(p))
	case IntentVisual:
		s = "Cleared visual approach runway " + p[ParamRunway]
	case IntentCrossLevel:
		s = "Cross " + p[ParamFix] + " at or " + p[ParamClimb] + " " + p[ParamLevel]
	case IntentHeading:
		s = "Turn " + p[ParamTurn] + " heading " + p[ParamHeading]
	case IntentContact:
		s = strings.TrimSpace(p[ParamStation] + " " + p[ParamFreq])
		if p[ParamWhen] != "" {
			s = capital(p[ParamWhen]) + " " + s // CAP 413 4.68
		}
		if p[ParamVacate] != "" {
			s = "Vacate " + p[ParamVacate] + ", " + strings.ToLower(s[:1]) + s[1:]
		}
	default:
		if v, ok := violationReadback(t); ok { // violations.go
			s = v
			break
		}
		if v, ok := zoneTransitReadback(t); ok { // zone_transit.go
			s = v
			break
		}
		w, ok := weatherReadback(t) // radio_weather.go
		if !ok {
			return Transmission{}, false
		}
		s = w
	}
	return pilotTx(t.Position, cs, IntentReadback, cloneParams(p, ParamIntent, string(t.Intent)), s+", "+cs), true
}

// capital is s with its first letter a capital.
func capital(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// ParamIntent on a readback: the intent of the clearance read back.
const ParamIntent = "of"

func cloneParams(p map[string]string, k, v string) map[string]string {
	out := map[string]string{k: v}
	for a, b := range p {
		out[a] = b
	}
	return out
}

// readbackKeys are what must be read back right, by clearance.
var readbackKeys = map[Intent][]string{
	IntentDepartureClearance: {ParamSID, ParamRunway, ParamSquawk},
	IntentRevisedDeparture:   {ParamSID},
	IntentTaxi:               {ParamRunway, ParamStand},
	IntentTaxiLimit:          {ParamLimit},
	IntentCross:              {ParamRunway},
	IntentLineUp:             {ParamRunway},
	IntentTakeoff:            {ParamRunway},
	IntentLanding:            {ParamRunway},
	IntentHold:               {ParamFix, ParamAltitude},
	IntentHoldLevel:          {ParamAltitude},
	IntentSpeed:              {ParamSpeed},
	IntentLevel:              {ParamLevel},
	IntentDescendVia:         {ParamLevel},
	IntentVisual:             {ParamRunway},
	IntentHeading:            {ParamHeading},
	IntentSquawk:             {ParamSquawk},
	IntentContact:            {ParamFreq},
	IntentZoneTransit:        {ParamLevel, ParamQNH, ParamSquawk},
}

// CheckReadback compares what a pilot read back (heard: parameters as
// recognised, e.g. a voice recogniser's tags) with clearance t. A wrong or
// missing item gets the controller's correction: "CSA123, negative, hold
// short of A". ok is true when the readback is right.
func CheckReadback(t Transmission, heard map[string]string) (Transmission, bool) {
	for _, k := range readbackKeys[t.Intent] {
		want := t.Params[k]
		if want == "" {
			continue
		}
		if !sameSaid(heard[k], want) {
			c := t
			c.Pilot = false
			c.Intent = IntentCorrection
			c.Params = cloneParams(t.Params, ParamIntent, string(t.Intent))
			c.Text = strings.Replace(t.Text, t.Callsign+", ", t.Callsign+", negative, ", 1)
			return c, false
		}
	}
	return Transmission{}, true
}

// sameSaid compares two values as said: case, spaces and leading zeros
// ("06" and "6", "FL210" and "flight level 210") aside.
func sameSaid(a, b string) bool {
	norm := func(s string) string {
		s = strings.ToLower(strings.TrimSpace(s))
		s = strings.NewReplacer("flight level ", "fl", " ", "", "feet", "", "ft", "", "altitude", "").Replace(s)
		return strings.TrimLeft(s, "0")
	}
	return norm(a) == norm(b)
}

// IntentATIS is an ATIS broadcast (#418).
const IntentATIS Intent = "atis"

// ATISInformation is an airport's ATIS broadcast of information letter
// (phonetic, "Bravo"), text as broadcast: said on the ATIS frequency when a
// new information is out (a voice loops the latest).
func ATISInformation(letter, text string) Transmission {
	return Transmission{Position: PosATIS, Intent: IntentATIS, Params: map[string]string{ParamInfo: letter}, Text: text}
}

// IntentReadbackCorrect: the controller confirms a readback.
const IntentReadbackCorrect Intent = "readback_correct"

// ReadbackCorrect is the controller at pos confirming a readback: "CSA123,
// readback correct" (CAP 413 2.68 shows "BIGJET 347, correct").
func ReadbackCorrect(pos Position, cs string) Transmission {
	return Transmission{Position: pos, Callsign: cs, Intent: IntentReadbackCorrect, Text: cs + ", readback correct"}
}

// SayAgain is the controller asking cs (or whoever called, cs "") to say
// again.
func SayAgain(pos Position, cs string) Transmission {
	text := "Station calling, say again your call sign"
	if cs != "" {
		text = cs + ", say again"
	}
	return Transmission{Position: pos, Callsign: cs, Intent: IntentSayAgain, Text: text}
}

// GoingAround is a crew going around on its own (#621): no landing
// clearance by its decision point, or an approach not stable: "CSA1, going
// around".
func GoingAround(cs string) Transmission {
	return GoingAroundFor(cs, "")
}

// GoingAroundFor is GoingAround with why, if any: "CSA1, going around, no
// landing clearance".
func GoingAroundFor(cs, why string) Transmission {
	text := cs + ", going around"
	if why != "" {
		text += ", " + why
	}
	return pilotTx(PosTower, cs, IntentPilotGoAround, nil, text)
}

// RejectingTakeoff is a crew rejecting its take-off on its own (#621):
// "CSA1, stopping".
func RejectingTakeoff(cs string) Transmission {
	return pilotTx(PosTower, cs, IntentPilotReject, nil, cs+", stopping")
}

// StopBarLit is a crew stopped at a lit stop bar it was cleared past
// (#1765), told to pos (the position switching the bar), at the taxiway
// at ("" none): "CSA1, holding at the stop bar at Z, the stop bar is lit".
// The wording is the engine's: no published phrase is quoted.
func StopBarLit(pos Position, cs, at string) Transmission {
	where := "the stop bar"
	if at != "" {
		where += " at " + at
	}
	return pilotTx(pos, cs, IntentPilotStopBar, map[string]string{ParamEntry: at},
		fmt.Sprintf("%s, holding at %s, the stop bar is lit", cs, where))
}

// RunwayUnlit is a departure's crew declining a take-off from a runway
// whose lights are off at night (#1765): "CSA1, unable, runway 24 lights
// are off". The engine's wording, no published phrase quoted.
func RunwayUnlit(cs, runway string) Transmission {
	return pilotTx(PosTower, cs, IntentPilotRunwayUnlit, map[string]string{ParamRunway: runway},
		fmt.Sprintf("%s, unable, runway %s lights are off", cs, runway))
}

// Acknowledge is a controller's "roger" to a crew's report: "CSA1, roger".
func Acknowledge(pos Position, cs string) Transmission {
	return Transmission{Position: pos, Callsign: cs, Intent: IntentAcknowledge, Text: cs + ", roger"}
}

// IntentStandby: the controller has the crew wait for an answer
// ("CSA1, standby"), #739.
const IntentStandby Intent = "standby"

// Service vehicles on the radio (#752): a vehicle's request to proceed
// via taxiways or cross a runway, and ground's "proceed via".
const (
	IntentVehicleRequest Intent = "vehicle_request"
	IntentVehicleProceed Intent = "vehicle_proceed"
	ParamVia                    = "via" // taxiways as said: "A, B"
)

// Visual approach (#766).
const (
	IntentRequestVisual Intent = "request_visual"
	IntentVisual        Intent = "visual_approach"
)

// RequestVisual is a crew asking for a visual approach: ICAO "CSA1,
// request visual approach" (Doc 4444 12.3.3.1 n). FAA crews report the
// airport in sight instead (JO 7110.65 7-4-3); not worded here.
func RequestVisual(pos Position, cs string) Transmission {
	return pilotTx(pos, cs, IntentRequestVisual, nil, cs+", request visual approach")
}

// ClearedVisual clears a visual approach: "CSA1, cleared visual approach
// runway 24" (Doc 4444 12.3.3.1 o; JO 7110.65 7-4-3).
func ClearedVisual(pos Position, cs, runway string) Transmission {
	return Say(Transmission{Position: pos, Callsign: cs, Intent: IntentVisual, Params: map[string]string{ParamRunway: runway}})
}

// TCASRAReport is a crew's report that it is flying a TCAS resolution
// advisory, to station on pos (FAA JO 7110.65 2-1-28, example: "New
// York Center, United 321, TCAS RA").
func TCASRAReport(pos Position, station, cs string) Transmission {
	text := cs + ", TCAS RA"
	if station != "" {
		text = station + ", " + text
	}
	return pilotTx(pos, cs, IntentTCASRA, map[string]string{ParamStation: station}, text)
}

// ClearOfConflict is a crew's report that the RA is over and it returns
// to its clearance (FAA JO 7110.65 2-1-28, example: "New York Center,
// United 321, clear of conflict, returning to assigned altitude").
func ClearOfConflict(pos Position, station, cs string) Transmission {
	return ClearOfConflictTo(pos, station, cs, "")
}

// ClearOfConflictTo is ClearOfConflict naming the clearance it returns to
// (AssignedClearance), the ICAO way: "CSA1, clear of conflict, returning
// to flight level 100" (Doc 4444 12.3.1.2 t; CAP 413 5.33). clearance ""
// is the FAA's "assigned altitude".
func ClearOfConflictTo(pos Position, station, cs, clearance string) Transmission {
	if clearance == "" {
		clearance = "assigned altitude"
	}
	text := cs + ", clear of conflict, returning to " + clearance
	if station != "" {
		text = station + ", " + text
	}
	return pilotTx(pos, cs, IntentClearOfConflict, map[string]string{ParamStation: station}, text)
}

// AssignedClearance is what ATC transmission t assigns, as a crew names it
// returning to it after an RA (ClearOfConflictTo): the level ("flight level
// 100", "5000 feet"), the approach ("ILS approach runway 24"), or the
// circuit ("right downwind runway 24"); false: t assigns none of these.
func AssignedClearance(t Transmission) (string, bool) {
	if t.Pilot {
		return "", false
	}
	p := t.Params
	switch t.Intent {
	case IntentApproachClearance:
		if p[ParamApproach] != "" {
			return p[ParamApproach] + " approach runway " + p[ParamRunway], true
		}
		return "approach runway " + p[ParamRunway], true
	case IntentVisual:
		return "visual approach runway " + p[ParamRunway], true
	case IntentJoinCircuit:
		return p[ParamCircuit] + " runway " + p[ParamRunway], true
	case IntentLevel, IntentDescendVia, IntentIdentified, IntentArrivalClearance, IntentDepartureClearance, IntentHold, IntentHoldLevel:
		if p[ParamLevel] != "" {
			return p[ParamLevel], true
		}
	}
	return "", false
}

// IntentStandDelayApproved: ground agrees to a stand delay (#621).
const IntentStandDelayApproved Intent = "stand_delay_approved"

// StandDelayApproved is ground's answer to RequestStandDelay: "CSA1, roger,
// call when ready for pushback" ("for start-up" when it taxis out under its
// own power).
func StandDelayApproved(cs string, startUp bool) Transmission {
	what := "pushback"
	if startUp {
		what = "start-up"
	}
	return Transmission{Position: PosGround, Callsign: cs, Intent: IntentStandDelayApproved, Text: cs + ", roger, call when ready for " + what}
}

// ReadbackCorrectAndHandoff is handoff h with the readback acknowledged
// first, one call: "CSA1, readback correct, contact Ruzyne Ground 121.9"
// (#1425: the controller does not key twice for one thought; CAP 413
// 2.68). Read back as the handoff.
func ReadbackCorrectAndHandoff(h Transmission) Transmission {
	if rest, ok := strings.CutPrefix(h.Text, h.Callsign+", "); ok {
		h.Text = h.Callsign + ", readback correct, " + rest
	}
	return h
}
