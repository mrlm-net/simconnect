//go:build windows
// +build windows

package instruments

import "fmt"

// Field names one value of a Frame: its Has bit, and its profile key
// ("inst." + Field.String()).
type Field uint8

// The fields, by group.
const (
	// Attitude.
	Pitch            Field = iota // ATTITUDE INDICATOR PITCH DEGREES
	Bank                          // ATTITUDE INDICATOR BANK DEGREES
	HeadingIndicator              // HEADING INDICATOR
	HeadingMagnetic               // PLANE HEADING DEGREES MAGNETIC
	IAS                           // AIRSPEED INDICATED
	VerticalSpeed                 // VERTICAL SPEED
	TurnRate                      // TURN INDICATOR RATE
	Ball                          // TURN COORDINATOR BALL
	RPM                           // GENERAL ENG RPM:1
	// Altimetry.
	IndicatedAltitude // INDICATED ALTITUDE
	Kohlsman          // KOHLSMAN SETTING HG:1 (BaroInHg and BaroHPa)
	TAS               // AIRSPEED TRUE
	GroundSpeed       // GROUND VELOCITY
	OAT               // AMBIENT TEMPERATURE
	WindDirection     // AMBIENT WIND DIRECTION
	WindSpeed         // AMBIENT WIND VELOCITY
	// Nav and autopilot.
	HeadingBug        // AUTOPILOT HEADING LOCK DIR
	AltitudeSel       // AUTOPILOT ALTITUDE LOCK VAR
	VSSel             // AUTOPILOT VERTICAL HOLD VAR
	NavOBS            // NAV OBS:1
	NavCDI            // NAV CDI:1
	NavToFrom         // NAV TOFROM:1
	NavGSI            // NAV GSI:1
	NavHasGS          // NAV HAS GLIDE SLOPE:1
	NavHasNav         // NAV HAS NAV:1
	NavHasDME         // NAV HAS DME:1
	NavDME            // NAV DME:1
	NavFreq           // NAV ACTIVE FREQUENCY:1
	ComFreq           // COM ACTIVE FREQUENCY:1
	Squawk            // TRANSPONDER CODE:1
	GPSDrivesNav1     // GPS DRIVES NAV1
	GPSDesiredTrack   // GPS WP DESIRED TRACK
	GPSCrossTrack     // GPS WP CROSS TRK
	GPSActiveWaypoint // GPS IS ACTIVE WAY POINT
	GPSNextID         // GPS WP NEXT ID (a string)
	GPSDistance       // GPS WP DISTANCE
	APMaster          // AUTOPILOT MASTER
	APHeading         // AUTOPILOT HEADING LOCK
	APNav             // AUTOPILOT NAV1 LOCK
	APApproach        // AUTOPILOT APPROACH HOLD
	APAltitude        // AUTOPILOT ALTITUDE LOCK
	APVS              // AUTOPILOT VERTICAL HOLD
	// Engine: the aircraft's; per engine, EngineRPM(n) and the others.
	FuelLeft         // FUEL LEFT QUANTITY
	FuelRight        // FUEL RIGHT QUANTITY
	Suction          // SUCTION PRESSURE
	BusVolts         // ELECTRICAL MAIN BUS VOLTAGE
	BatteryLoad      // ELECTRICAL BATTERY LOAD
	StallWarning     // STALL WARNING
	OverspeedWarning // OVERSPEED WARNING
	EngineCount      // NUMBER OF ENGINES

	engBase // EngineRPM(1) on: perEngine fields for each of MaxEngines
)

// MaxEngines is how many engines the Engine group reads.
const MaxEngines = 4

// The fields of each engine, in order from engBase.
const (
	engRPM = iota
	engFuelFlow
	engOilTemp
	engOilPress
	engEGT
	perEngine
)

// fieldCount is the number of fields.
const fieldCount = int(engBase) + MaxEngines*perEngine

func engineField(n, k int) Field {
	if n < 1 || n > MaxEngines {
		panic(fmt.Sprintf("instruments: engine %d (1…%d)", n, MaxEngines))
	}
	return engBase + Field((n-1)*perEngine+k)
}

// Engine n's (1…MaxEngines) fields.
func EngineRPM(n int) Field      { return engineField(n, engRPM) }
func EngineFuelFlow(n int) Field { return engineField(n, engFuelFlow) }
func EngineOilTemp(n int) Field  { return engineField(n, engOilTemp) }
func EngineOilPress(n int) Field { return engineField(n, engOilPress) }
func EngineEGT(n int) Field      { return engineField(n, engEGT) }

// String is f's key, as in a profile ("inst." + key): "pitch",
// "navDme", "eng2Rpm".
func (f Field) String() string {
	if int(f) < fieldCount {
		return fields[f].key
	}
	return fmt.Sprintf("Field(%d)", int(f))
}

// Fields is a set of fields (Frame.Avail).
type Fields [2]uint64

// Has reports whether f is in s.
func (s Fields) Has(f Field) bool { return s[f/64]&(1<<(f%64)) != 0 }

func (s *Fields) set(f Field)   { s[f/64] |= 1 << (f % 64) }
func (s *Fields) clear(f Field) { s[f/64] &^= 1 << (f % 64) }

// noGate: a field always there unless its profile marks it absent.
const noGate Field = 255

// fieldDef is how a field is read by default and where it goes in a Frame.
type fieldDef struct {
	key        string
	group      Group
	name, unit string
	// gate: the field is there only while this field (of its group)
	// reads not 0; engine: only for engines 1…NUMBER OF ENGINES.
	gate   Field
	engine int
	str    bool // a string (put by puts)
	put    func(fr *Frame, v float64)
	puts   func(fr *Frame, s string)
}

func b(v float64) bool { return v != 0 }

// fields are every field's definition, by Field.
var fields = func() [fieldCount]fieldDef {
	var fs [fieldCount]fieldDef
	def := func(f Field, key string, g Group, name, unit string, put func(*Frame, float64)) {
		fs[f] = fieldDef{key: key, group: g, name: name, unit: unit, gate: noGate, put: put}
	}
	gated := func(f, gate Field) { fs[f].gate = gate }

	def(Pitch, "pitch", Attitude, "ATTITUDE INDICATOR PITCH DEGREES", "degrees", func(fr *Frame, v float64) { fr.Attitude.Pitch = v })
	def(Bank, "bank", Attitude, "ATTITUDE INDICATOR BANK DEGREES", "degrees", func(fr *Frame, v float64) { fr.Attitude.Bank = v })
	def(HeadingIndicator, "headingIndicator", Attitude, "HEADING INDICATOR", "degrees", func(fr *Frame, v float64) { fr.Attitude.HeadingIndicator = v })
	def(HeadingMagnetic, "headingMagnetic", Attitude, "PLANE HEADING DEGREES MAGNETIC", "degrees", func(fr *Frame, v float64) { fr.Attitude.HeadingMagnetic = v })
	def(IAS, "ias", Attitude, "AIRSPEED INDICATED", "knots", func(fr *Frame, v float64) { fr.Attitude.IAS = v })
	def(VerticalSpeed, "verticalSpeed", Attitude, "VERTICAL SPEED", "feet per minute", func(fr *Frame, v float64) { fr.Attitude.VerticalSpeed = v })
	def(TurnRate, "turnRate", Attitude, "TURN INDICATOR RATE", "degrees per second", func(fr *Frame, v float64) { fr.Attitude.TurnRate = v })
	def(Ball, "ball", Attitude, "TURN COORDINATOR BALL", "position 128", func(fr *Frame, v float64) { fr.Attitude.Ball = v })
	def(RPM, "rpm", Attitude, "GENERAL ENG RPM:1", "rpm", func(fr *Frame, v float64) { fr.Attitude.RPM = v })

	def(IndicatedAltitude, "indicatedAltitude", Altimetry, "INDICATED ALTITUDE", "feet", func(fr *Frame, v float64) { fr.Altimetry.AltitudeFt = v })
	def(Kohlsman, "kohlsman", Altimetry, "KOHLSMAN SETTING HG:1", "inHg", func(fr *Frame, v float64) {
		fr.Altimetry.BaroInHg, fr.Altimetry.BaroHPa = v, v*HPaPerInHg
	})
	def(TAS, "tas", Altimetry, "AIRSPEED TRUE", "knots", func(fr *Frame, v float64) { fr.Altimetry.TAS = v })
	def(GroundSpeed, "groundSpeed", Altimetry, "GROUND VELOCITY", "knots", func(fr *Frame, v float64) { fr.Altimetry.GroundSpeed = v })
	def(OAT, "oat", Altimetry, "AMBIENT TEMPERATURE", "celsius", func(fr *Frame, v float64) { fr.Altimetry.OATC = v })
	def(WindDirection, "windDirection", Altimetry, "AMBIENT WIND DIRECTION", "degrees", func(fr *Frame, v float64) { fr.Altimetry.WindDirection = v })
	def(WindSpeed, "windSpeed", Altimetry, "AMBIENT WIND VELOCITY", "knots", func(fr *Frame, v float64) { fr.Altimetry.WindKt = v })

	def(HeadingBug, "headingBug", Nav, "AUTOPILOT HEADING LOCK DIR", "degrees", func(fr *Frame, v float64) { fr.Nav.HeadingBug = v })
	def(AltitudeSel, "altitudeSel", Nav, "AUTOPILOT ALTITUDE LOCK VAR", "feet", func(fr *Frame, v float64) { fr.Nav.AltitudeSel = v })
	def(VSSel, "vsSel", Nav, "AUTOPILOT VERTICAL HOLD VAR", "feet per minute", func(fr *Frame, v float64) { fr.Nav.VSSel = v })
	def(NavOBS, "navObs", Nav, "NAV OBS:1", "degrees", func(fr *Frame, v float64) { fr.Nav.OBS = v })
	def(NavCDI, "navCdi", Nav, "NAV CDI:1", "number", func(fr *Frame, v float64) { fr.Nav.CDI = v })
	def(NavToFrom, "navToFrom", Nav, "NAV TOFROM:1", "enum", func(fr *Frame, v float64) { fr.Nav.ToFrom = int(v) })
	def(NavGSI, "navGsi", Nav, "NAV GSI:1", "number", func(fr *Frame, v float64) { fr.Nav.GSI = v })
	def(NavHasGS, "navHasGs", Nav, "NAV HAS GLIDE SLOPE:1", "bool", func(fr *Frame, v float64) { fr.Nav.HasGS = b(v) })
	def(NavHasNav, "navHasNav", Nav, "NAV HAS NAV:1", "bool", func(fr *Frame, v float64) { fr.Nav.HasNav = b(v) })
	def(NavHasDME, "navHasDme", Nav, "NAV HAS DME:1", "bool", func(fr *Frame, v float64) { fr.Nav.HasDME = b(v) })
	def(NavDME, "navDme", Nav, "NAV DME:1", "nautical miles", func(fr *Frame, v float64) { fr.Nav.DME = v })
	def(NavFreq, "navFreq", Nav, "NAV ACTIVE FREQUENCY:1", "MHz", func(fr *Frame, v float64) { fr.Nav.NavFreq = v })
	def(ComFreq, "comFreq", Nav, "COM ACTIVE FREQUENCY:1", "MHz", func(fr *Frame, v float64) { fr.Nav.ComFreq = v })
	def(Squawk, "squawk", Nav, "TRANSPONDER CODE:1", "Bco16", func(fr *Frame, v float64) { fr.Nav.Squawk = squawkOf(uint32(v)) })
	def(GPSDrivesNav1, "gpsDrivesNav1", Nav, "GPS DRIVES NAV1", "bool", func(fr *Frame, v float64) { fr.Nav.GPSDrivesNav1 = b(v) })
	def(GPSDesiredTrack, "gpsDesiredTrack", Nav, "GPS WP DESIRED TRACK", "degrees", func(fr *Frame, v float64) { fr.Nav.DesiredTrack = v })
	def(GPSCrossTrack, "gpsCrossTrack", Nav, "GPS WP CROSS TRK", "nautical miles", func(fr *Frame, v float64) { fr.Nav.CrossTrack = v })
	def(GPSActiveWaypoint, "gpsActiveWaypoint", Nav, "GPS IS ACTIVE WAY POINT", "bool", func(fr *Frame, v float64) { fr.Nav.ActiveWaypoint = b(v) })
	def(GPSNextID, "gpsNextId", Nav, "GPS WP NEXT ID", "", nil)
	fs[GPSNextID].str, fs[GPSNextID].puts = true, func(fr *Frame, s string) { fr.Nav.NextWaypoint = s }
	def(GPSDistance, "gpsDistance", Nav, "GPS WP DISTANCE", "nautical miles", func(fr *Frame, v float64) { fr.Nav.WaypointDistance = v })
	def(APMaster, "apMaster", Nav, "AUTOPILOT MASTER", "bool", func(fr *Frame, v float64) { fr.Nav.APMaster = b(v) })
	def(APHeading, "apHeading", Nav, "AUTOPILOT HEADING LOCK", "bool", func(fr *Frame, v float64) { fr.Nav.APHeading = b(v) })
	def(APNav, "apNav", Nav, "AUTOPILOT NAV1 LOCK", "bool", func(fr *Frame, v float64) { fr.Nav.APNav = b(v) })
	def(APApproach, "apApproach", Nav, "AUTOPILOT APPROACH HOLD", "bool", func(fr *Frame, v float64) { fr.Nav.APApproach = b(v) })
	def(APAltitude, "apAltitude", Nav, "AUTOPILOT ALTITUDE LOCK", "bool", func(fr *Frame, v float64) { fr.Nav.APAltitude = b(v) })
	def(APVS, "apVs", Nav, "AUTOPILOT VERTICAL HOLD", "bool", func(fr *Frame, v float64) { fr.Nav.APVS = b(v) })
	gated(NavCDI, NavHasNav)
	gated(NavToFrom, NavHasNav)
	gated(NavGSI, NavHasGS)
	gated(NavDME, NavHasDME)
	for _, f := range []Field{GPSDesiredTrack, GPSCrossTrack, GPSNextID, GPSDistance} {
		gated(f, GPSActiveWaypoint)
	}

	def(FuelLeft, "fuelLeft", Engine, "FUEL LEFT QUANTITY", "gallons", func(fr *Frame, v float64) { fr.Engine.FuelLeftGal = v })
	def(FuelRight, "fuelRight", Engine, "FUEL RIGHT QUANTITY", "gallons", func(fr *Frame, v float64) { fr.Engine.FuelRightGal = v })
	def(Suction, "suction", Engine, "SUCTION PRESSURE", "inHg", func(fr *Frame, v float64) { fr.Engine.SuctionInHg = v })
	def(BusVolts, "busVolts", Engine, "ELECTRICAL MAIN BUS VOLTAGE", "volts", func(fr *Frame, v float64) { fr.Engine.BusVolts = v })
	def(BatteryLoad, "batteryLoad", Engine, "ELECTRICAL BATTERY LOAD", "amperes", func(fr *Frame, v float64) { fr.Engine.BatteryAmps = v })
	def(StallWarning, "stallWarning", Engine, "STALL WARNING", "bool", func(fr *Frame, v float64) { fr.Engine.StallWarning = b(v) })
	def(OverspeedWarning, "overspeedWarning", Engine, "OVERSPEED WARNING", "bool", func(fr *Frame, v float64) { fr.Engine.OverspeedWarning = b(v) })
	def(EngineCount, "engineCount", Engine, "NUMBER OF ENGINES", "number", func(fr *Frame, v float64) { fr.Engine.Count = int(v) })
	for n := 1; n <= MaxEngines; n++ {
		i := n - 1
		eng := func(k int, key, name, unit string, put func(e *EngineGauges, v float64)) {
			f := engineField(n, k)
			def(f, fmt.Sprintf("eng%d%s", n, key), Engine, fmt.Sprintf("%s:%d", name, n), unit,
				func(fr *Frame, v float64) { put(&fr.Engine.Engines[i], v) })
			fs[f].engine = n
		}
		eng(engRPM, "Rpm", "GENERAL ENG RPM", "rpm", func(e *EngineGauges, v float64) { e.RPM = v })
		eng(engFuelFlow, "FuelFlow", "ENG FUEL FLOW GPH", "gallons per hour", func(e *EngineGauges, v float64) { e.FuelFlowGPH = v })
		eng(engOilTemp, "OilTemp", "GENERAL ENG OIL TEMPERATURE", "fahrenheit", func(e *EngineGauges, v float64) { e.OilTempF = v })
		eng(engOilPress, "OilPress", "GENERAL ENG OIL PRESSURE", "psi", func(e *EngineGauges, v float64) { e.OilPressPSI = v })
		eng(engEGT, "Egt", "GENERAL ENG EXHAUST GAS TEMPERATURE", "fahrenheit", func(e *EngineGauges, v float64) { e.EGTF = v })
	}
	return fs
}()

// HPaPerInHg converts an altimeter setting in inches of mercury to hPa.
const HPaPerInHg = 33.8639

// squawkOf is a BCD16 transponder code as its four digits read as a
// number (0x7000 is 7000).
func squawkOf(bcd uint32) int {
	return int(bcd>>12&15)*1000 + int(bcd>>8&15)*100 + int(bcd>>4&15)*10 + int(bcd&15)
}
