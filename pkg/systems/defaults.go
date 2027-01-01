//go:build windows
// +build windows

package systems

// Default is the profile of standard SimVars, for every aircraft that
// follows them (the stock ones; per-model profiles go on top).
func Default() Profile {
	ten := 10.0
	one := func(name, unit string) Value { return Value{Vars: []string{name}, Unit: unit} }
	v := map[string]Value{
		Battery:      one("ELECTRICAL MASTER BATTERY", "bool"),
		Volts:        one("ELECTRICAL MAIN BUS VOLTAGE", "volts"),
		Powered:      {Vars: []string{"ELECTRICAL MAIN BUS VOLTAGE"}, Unit: "volts", AtLeast: &ten, Note: "main bus at 10 V or more"},
		Avionics:     one("AVIONICS MASTER SWITCH", "bool"),
		ExtAvailable: one("EXTERNAL POWER AVAILABLE:1", "bool"),
		ExtOn:        one("EXTERNAL POWER ON:1", "bool"),
		COM1Power:    {Vars: []string{"COM STATUS:1"}, Unit: "enum", TrueAt: []float64{0}, Note: "COM STATUS 0: OK"},
		COM2Power:    {Vars: []string{"COM STATUS:2"}, Unit: "enum", TrueAt: []float64{0}, Note: "COM STATUS 0: OK"},
		EngineCount:  one("NUMBER OF ENGINES", "number"),
		ParkingBrake: one("BRAKE PARKING INDICATOR", "bool"),
		LightBeacon:  one("LIGHT BEACON", "bool"),
		LightNav:     one("LIGHT NAV", "bool"),
		LightStrobe:  one("LIGHT STROBE", "bool"),
		LightLanding: one("LIGHT LANDING", "bool"),
		LightTaxi:    one("LIGHT TAXI", "bool"),
		XPDRState:    one("TRANSPONDER STATE:1", "enum"),
		XPDRCode:     one("TRANSPONDER CODE:1", "Bco16"),
		FlapsPct:     one("FLAPS HANDLE PERCENT", "percent"),
		GearDown:     one("GEAR HANDLE POSITION", "bool"),
		Weight:       one("TOTAL WEIGHT", "kilograms"),
		FlapsIndex:   one("FLAPS HANDLE INDEX", "number"),
		// Design speeds and the maximum weight, for computed take-off
		// speeds (all filled live on the Fenix A319, 2026-10-07).
		DesignVS0:  one("DESIGN SPEED VS0", "knots"),
		DesignVS1:  one("DESIGN SPEED VS1", "knots"),
		DesignVR:   one("DESIGN SPEED MIN ROTATION", "knots"),
		DesignV2:   one("DESIGN TAKEOFF SPEED", "knots"),
		MaxWeight:  one("MAX GROSS WEIGHT", "kilograms"),
		EngineType: one("ENGINE TYPE", "enum"), // the class by default (class.go)
		// The fuel on board: the copilot does not take over with none
		// (pkg/pilot.Ready).
		FuelQty:     one("FUEL TOTAL QUANTITY", "gallons"),
		COM1Active:  one("COM ACTIVE FREQUENCY:1", "MHz"),
		COM1Standby: one("COM STANDBY FREQUENCY:1", "MHz"),
		COM2Active:  one("COM ACTIVE FREQUENCY:2", "MHz"),
		COM2Standby: one("COM STANDBY FREQUENCY:2", "MHz"),
		// The sim's pushback (#666).
		PushbackAttached:  one("PUSHBACK ATTACHED", "bool"),
		PushbackAvailable: one("PUSHBACK AVAILABLE", "bool"),
		PushbackWait:      one("PUSHBACK WAIT", "bool"),
		// Copilot callouts (not measured live yet).
		// Minimums as set in the aircraft: the decision altitude (baro) and
		// decision height (radio) the standard way; a model with its own
		// (the Fenix MCDU) overrides them.
		DA:            one("DECISION ALTITUDE MSL", "feet"),
		DH:            one("DECISION HEIGHT", "feet"),
		SpoilersArmed: one("SPOILERS ARMED", "bool"),
		SpoilersPct:   {Vars: []string{"SPOILERS LEFT POSITION", "SPOILERS RIGHT POSITION"}, Unit: "percent", Combine: "max"},
	}
	for n := 1; n <= 4; n++ {
		v[EngineRunning(n)] = one(fmtIndexed("GENERAL ENG COMBUSTION", n), "bool")
		v[Starter(n)] = one(fmtIndexed("GENERAL ENG STARTER", n), "bool")
		v[Reverser(n)] = one(fmtIndexed("GENERAL ENG REVERSE THRUST ENGAGED", n), "bool")
		v[ReverserPct(n)] = one(fmtIndexed("TURB ENG REVERSE NOZZLE PERCENT", n), "percent")
		v[N1(n)] = one(fmtIndexed("TURB ENG N1", n), "percent")
	}
	a := map[string]Action{
		// The standard key events (#667): the exit toggled only when it is
		// not as wanted, by its index from 1 (EXIT OPEN:n is exit n+1); the
		// parking brake toggled likewise. No chocks or GPU: a model that has
		// them gives them.
		ParkingBrake: {Event: "PARKING_BRAKES", Toggle: true},
		// Landing lights on and off (the copilot's "landing lights", #519):
		// the standard key events, each its own way.
		LightLanding: {Event: "LANDING_LIGHTS_ON", OffEvent: "LANDING_LIGHTS_OFF"},
		// Beacon (toggled only when not as wanted) and strobes (#1002, checklists).
		LightBeacon: {Event: "TOGGLE_BEACON_LIGHTS", Toggle: true},
		LightStrobe: {Event: "STROBES_ON", OffEvent: "STROBES_OFF"},
		// The sim's ground services (#666): requests, sent as asked.
		Jetway:      {Event: "TOGGLE_JETWAY"},
		Stairs:      {Event: "TOGGLE_RAMPTRUCK"},
		Baggage:     {Event: "REQUEST_LUGGAGE"},
		Catering:    {Event: "REQUEST_CATERING"},
		PowerSupply: {Event: "REQUEST_POWER_SUPPLY"},
		FuelTruck:   {Event: "REQUEST_FUEL_KEY"},
		Pushback:    {Event: "TOGGLE_PUSHBACK"},
	}
	for n := 0; n <= 3; n++ {
		v[Door(n)] = one(fmtIndexed("EXIT OPEN", n), "percent")
		exit := uint32(n + 1)
		a[Door(n)] = Action{Event: "TOGGLE_AIRCRAFT_EXIT", Toggle: true, Data: &exit}
	}
	defaultAutopilot(v, a)
	defaultRollout(v, a)
	defaultCockpit(a)
	// Power-up (Controls.PowerUp): the battery, then the avionics master,
	// each only while off (MSFS 2024 SDK key events MASTER_BATTERY_SET,
	// AVIONICS_MASTER_SET; not measured live on every stock aircraft).
	powerUp := []PowerStep{
		{Event: "MASTER_BATTERY_SET", Data: []uint32{1}, Unless: []string{Battery}},
		{Event: "AVIONICS_MASTER_SET", Data: []uint32{1}, Unless: []string{Avionics}},
	}
	return Profile{Name: "default", Values: v, Actions: a, Doors: []string{"Door 1", "Door 2", "Door 3", "Door 4"}, PowerUp: powerUp}
}

func fmtIndexed(name string, n int) string { return name + ":" + string(rune('0'+n)) }
