package traffic

// Ground disruptions on the radio (groundops.go). The words are UK CAA
// CAP 413 (edition 24) where it has them: a vehicle entering a runway for
// a surface inspection (§4.133), its runway vacated (§4.134), a bird
// report (§4.140) and the caution of birds to a crew (§4.69, its
// examples). Debris found has no phrase in CAP 413: that wording is the
// project's (estimate).

// The ground disruptions' intents.
const (
	// IntentInspectionRequest: the vehicle at the holding point, "Checker
	// 1, holding point A1 request enter runway 24 for surface inspection"
	// (CAP 413 §4.133).
	IntentInspectionRequest Intent = "inspection_request"
	// IntentInspectionEnter: the tower's answer, "Checker 1, via holding
	// point A1 enter runway 24, report vacated" (§4.133), read back "Via
	// holding point A1 enter runway 24, wilco, Checker 1".
	IntentInspectionEnter Intent = "inspection_enter"
	// IntentDebrisFound: the vehicle, "Checker 1, debris on runway 24,
	// removing" (the project's wording, estimate).
	IntentDebrisFound Intent = "debris_found"
	// IntentRunwayVacatedVehicle: the vehicle off the runway, "Checker 1,
	// runway 24 vacated", and the tower's "Checker 1" (§4.134).
	IntentRunwayVacatedVehicle Intent = "vehicle_vacated"
	// IntentDebrisReport: debris reported to the tower, "Ops 1, debris on
	// runway 24" (the project's wording, estimate).
	IntentDebrisReport Intent = "debris_report"
	// IntentBirdReport: a driver's report, "Ops 1, large flock of birds on
	// grass north of runway 24" (§4.140: "Fire 3, large flock of birds on
	// grass north of taxiway Bravo").
	IntentBirdReport Intent = "bird_report"
	// IntentBirdCaution: the tower to a crew before its take-off or
	// landing clearance, "CSA1, caution large flock of birds north of
	// runway 24" (§4.69: "... caution large flock of birds north of runway
	// 27 near centre taxiway").
	IntentBirdCaution Intent = "bird_caution"
	// IntentVehicleAck: the tower's acknowledgement of a vehicle's report,
	// "Ops 1, roger" (§4.139: "Ops 1, roger"); after a runway vacated the
	// call sign alone (§4.134).
	IntentVehicleAck Intent = "vehicle_ack"
	// IntentReturnRequest: a departure taxiing asks to return to its
	// stand, "CSA1, request return to stand, technical problem" (the
	// project's wording, estimate: no source read has one).
	IntentReturnRequest Intent = "return_request"
)

// RequestReturnToStand is a departure's crew asking pos (ground, or the
// tower working it) to return to the stand: "CSA1, request return to
// stand, technical problem" (the project's wording, estimate; the
// EUROCONTROL ATFCM Users Manual §9.2 names the case, "after having
// started taxi, the flight returned back to stand", not the words).
func RequestReturnToStand(pos Position, cs string) Transmission {
	return pilotTx(pos, cs, IntentReturnRequest, nil, cs+", request return to stand, technical problem")
}

// The vehicles' call signs, from CAP 413's examples: the inspection
// vehicle "Checker 1" (§4.133), the operations vehicle "Ops 1" (§4.131).
const (
	GroundInspector = "Checker 1"
	GroundOpsCar    = "Ops 1"
)

// viaHold is "holding point A1 " ("" none named).
func viaHold(hold string) string {
	if hold == "" {
		return ""
	}
	return "holding point " + hold + " "
}

// InspectionRequest is the inspection vehicle at holding point hold (""
// none named) asking to enter runway for a surface inspection (CAP 413
// §4.133): "Checker 1, holding point A1 request enter runway 24 for
// surface inspection".
func InspectionRequest(vehicle, hold, runway string) Transmission {
	text := vehicle + ", " + viaHold(hold) + "request enter runway " + runway + " for surface inspection"
	return pilotTx(PosTower, vehicle, IntentInspectionRequest, map[string]string{ParamRunway: runway}, text)
}

// InspectionEnter is the tower letting the vehicle onto the runway (CAP
// 413 §4.133): "Checker 1, via holding point A1 enter runway 24, report
// vacated"; its readback is InspectionEnterReadback.
func InspectionEnter(vehicle, hold, runway string) Transmission {
	via := ""
	if hold != "" {
		via = "via holding point " + hold + " "
	}
	return Transmission{Position: PosTower, Callsign: vehicle, Intent: IntentInspectionEnter,
		Params: map[string]string{ParamRunway: runway, ParamNoReadback: "1"}, Text: vehicle + ", " + via + "enter runway " + runway + ", report vacated"}
}

// InspectionEnterReadback is the vehicle's readback (CAP 413 §4.133): "Via
// holding point A1 enter runway 24, wilco, Checker 1".
func InspectionEnterReadback(vehicle, hold, runway string) Transmission {
	text := "Enter runway " + runway + ", wilco, " + vehicle
	if hold != "" {
		text = "Via holding point " + hold + " enter runway " + runway + ", wilco, " + vehicle
	}
	return pilotTx(PosTower, vehicle, IntentReadback, map[string]string{ParamIntent: string(IntentInspectionEnter), ParamRunway: runway}, text)
}

// DebrisFound is the inspection vehicle finding debris on the runway and
// removing it: "Checker 1, debris on runway 24, removing" (the project's
// wording, estimate: CAP 413 has none).
func DebrisFound(vehicle, runway string) Transmission {
	return pilotTx(PosTower, vehicle, IntentDebrisFound, map[string]string{ParamRunway: runway}, vehicle+", debris on runway "+runway+", removing")
}

// DebrisReport is debris reported on the runway to the tower: "Ops 1,
// debris on runway 24" (the project's wording, estimate).
func DebrisReport(vehicle, runway string) Transmission {
	return pilotTx(PosTower, vehicle, IntentDebrisReport, map[string]string{ParamRunway: runway}, vehicle+", debris on runway "+runway)
}

// VehicleRunwayVacated is a vehicle off the runway (CAP 413 §4.134: "Works
// 21, runway 27 vacated"): "Checker 1, runway 24 vacated".
func VehicleRunwayVacated(vehicle, runway string) Transmission {
	return pilotTx(PosTower, vehicle, IntentRunwayVacatedVehicle, map[string]string{ParamRunway: runway}, vehicle+", runway "+runway+" vacated")
}

// VehicleAck is the tower's acknowledgement of a vehicle's report: "Ops 1,
// roger" (CAP 413 §4.139); bare, the call sign alone, "Checker 1", as
// after a runway vacated (§4.134).
func VehicleAck(vehicle string, bare bool) Transmission {
	text := vehicle + ", roger"
	if bare {
		text = vehicle
	}
	return Transmission{Position: PosTower, Callsign: vehicle, Intent: IntentVehicleAck, Params: map[string]string{ParamNoReadback: "1"}, Text: text}
}

// birdsWhere is "north of runway 24" (side "" the runway alone).
func birdsWhere(side, runway string) string {
	if side == "" {
		return "near runway " + runway
	}
	return side + " of runway " + runway
}

// BirdReport is a driver reporting a flock (CAP 413 §4.140: "Fire 3, large
// flock of birds on grass north of taxiway Bravo"): "Ops 1, large flock of
// birds on grass north of runway 24".
func BirdReport(vehicle, side, runway string) Transmission {
	where := "on grass " + birdsWhere(side, runway)
	if side == "" {
		where = birdsWhere(side, runway)
	}
	return pilotTx(PosTower, vehicle, IntentBirdReport, map[string]string{ParamRunway: runway, ParamSide: side}, vehicle+", large flock of birds "+where)
}

// BirdCaution is the tower's caution to a crew before its take-off or
// landing clearance (CAP 413 §4.69's example, "... caution large flock of
// birds north of runway 27 near centre taxiway"; CAP 493 S2 Ch1,
// "Essential Aerodrome Information" item (8)): "CSA1, caution large flock
// of birds north of runway 24". dispersal: the dispersal action is on
// (item (8): "the extent of any bird dispersal action being carried
// out"), ", bird dispersal in progress" (the project's wording,
// estimate). Not read back.
func BirdCaution(pos Position, cs, side, runway string, dispersal bool) Transmission {
	text := cs + ", caution large flock of birds " + birdsWhere(side, runway)
	if dispersal {
		text += ", bird dispersal in progress"
	}
	return Transmission{Position: pos, Callsign: cs, Intent: IntentBirdCaution, Params: map[string]string{ParamRunway: runway, ParamSide: side, ParamNoReadback: "1"}, Text: text}
}
