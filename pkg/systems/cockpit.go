//go:build windows

package systems

// Cockpit controls for a light aircraft's panel (a Stream Deck's keys),
// by generic name. The default profile operates the generic ones with the
// standard key events (MSFS SDK: Engine, Electrical, Flight Control,
// Instruments events); the stock C172 G1000's profile gives the values it
// reads and its own (magnetos, standby battery, take-off trim). None of
// them is in the default's values: a SimVar the sim rejects would cost
// every aircraft its reading, and these are not checked live.
const (
	// Alternator: the alternator (engine 1's) on or off (Set).
	Alternator = "alternator"
	// PitotHeat: the pitot heat on or off (Set).
	PitotHeat = "pitotHeat"
	// ElevatorTrim: the elevator trim −100…100 (SetValue; positive nose
	// up, assumed); ElevatorTrimUp and ElevatorTrimDown one step (Press);
	// ElevatorTrimTakeoff to the type's take-off setting (Press; a model
	// gives it).
	ElevatorTrim        = "elevatorTrim"
	ElevatorTrimUp      = "elevatorTrimUp"
	ElevatorTrimDown    = "elevatorTrimDown"
	ElevatorTrimTakeoff = "elevatorTrimTakeoff"
	// Baro: the altimeter setting in hPa (SetValue; read in millibars).
	Baro = "baro"
	// Magnetos: the magneto switch (a model gives it): SetValue 0 off, 1
	// right, 2 left, 3 both, 4 start; Set on is both, off is off. Read as
	// 0–3 from the magnetos on (right 1, left 2); start reads as both with
	// Starter(1) on.
	Magnetos = "magnetos"
	// StandbyBattery: the standby battery on (armed) or off (Set; a model
	// gives it).
	StandbyBattery = "standbyBattery"
)

// Magneto switch positions (SetValue(Magnetos, …)).
const (
	MagnetoOff   = 0
	MagnetoRight = 1
	MagnetoLeft  = 2
	MagnetoBoth  = 3
	MagnetoStart = 4
)

// defaultCockpit adds the generic cockpit controls' standard key events to
// the default profile's actions a.
func defaultCockpit(a map[string]Action) {
	trim, baro := 163.83, 16.0
	a[Alternator] = Action{Event: "ALTERNATOR_ON", OffEvent: "ALTERNATOR_OFF", Note: "live on the stock C172 (sim-remote, 2026-12-16)"}
	a[PitotHeat] = Action{Event: "PITOT_HEAT_ON", OffEvent: "PITOT_HEAT_OFF", Note: "not checked live"}
	a[ElevatorTrim] = Action{Event: "ELEVATOR_TRIM_SET", Value: true, Scale: &trim, Note: "−16383…16383 from −100…100; the sign not checked live"}
	a[ElevatorTrimUp] = Action{Event: "ELEV_TRIM_UP", Note: "not checked live"}
	a[ElevatorTrimDown] = Action{Event: "ELEV_TRIM_DN", Note: "not checked live"}
	a[Baro] = Action{Event: "KOHLSMAN_SET", Value: true, Scale: &baro, Note: "millibars × 16; not checked live"}
}
