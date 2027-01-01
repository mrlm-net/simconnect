//go:build windows

package systems

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// Airliner cockpit controls (an Airbus's overhead, pedestal and FCU, a
// Stream Deck's or a tablet's keys), by generic name. No default: a model's
// profile gives its own way (the Fenix A320 family's L:vars, FlyByWire's
// L:vars and custom events), so Can reports false elsewhere. A control
// with positions names them (Action.Named): Controls.SetNamed(ADIRS, "nav"),
// Controls.Positions(Autobrake). None of them is checked live.
const (
	APUMaster    = "apuMaster"    // APU master switch (Set)
	APUStart     = "apuStart"     // APU start button (Press)
	APUAvailable = "apuAvailable" // the APU available (a value)
	APUBleed     = "apuBleed"     // APU bleed (Set)
	// ADIRS: every IR's mode knob (SetNamed "off", "nav").
	ADIRS = "adirs"
	// EmerExit: the emergency exit lights (SetNamed "arm", "off"; Set on arms).
	EmerExit = "emerExit"
	// FuelPumps: every tank's pumps (Set).
	FuelPumps   = "fuelPumps"
	Pack1       = "pack1"
	Pack2       = "pack2"
	AntiIceEng  = "antiIceEng"  // every engine's anti-ice (Set)
	AntiIceWing = "antiIceWing" // wing anti-ice (Set)
	// LightNose: the nose light (SetNamed "takeoff", "taxi", "off").
	LightNose = "lightNose"
	// LightRunwayTurnoff and LightWing: the runway turn-off and wing lights (Set).
	LightRunwayTurnoff = "lightRwyTurn"
	LightWing          = "lightWing"
	// EngMode: the engine mode selector (SetNamed "start", "norm"; Set on
	// is start).
	EngMode = "engMode"
	// FlapsHandle: the flap lever at a detent (SetNamed the profile's
	// flapDetents names, where it gives it).
	FlapsHandle = "flapsHandle"
	// Autobrake: the autobrake's mode (SetNamed "lo", "med", "max"; the
	// A380 "off", "btv", "lo", "hi"); AutobrakeRTO the A380's RTO key (Press).
	Autobrake    = "autobrake"
	AutobrakeRTO = "autobrakeRto"
	// TOConfig: the T.O CONFIG test key (Press).
	TOConfig = "toConfig"
	// ECAMPage: the system display's page (SetNamed "eng", "bleed", "elec",
	// "hyd", "fuel", "apu", "door", "wheel"; those the profile gives).
	ECAMPage = "ecam"
	// TCAS: the TCAS mode (SetNamed "tara", "ta", "standby").
	TCAS = "tcas"
	// XPDRMode: the transponder's operation switch (SetNamed "standby").
	XPDRMode = "xpdrMode"
	// NDMode, NDRange: the captain's ND mode (SetNamed "ils", "vor", "nav",
	// "arc", "plan") and range ("10" … "320" NM); NDModeInc, NDModeDec,
	// NDRangeInc, NDRangeDec one step (Press), where the knob is turned
	// only.
	NDMode     = "ndMode"
	NDRange    = "ndRange"
	NDModeInc  = "ndModeInc"
	NDModeDec  = "ndModeDec"
	NDRangeInc = "ndRangeInc"
	NDRangeDec = "ndRangeDec"
)

// EngMaster is engine n's (1–4) master switch (Set).
func EngMaster(n int) string { return fmt.Sprintf("engMaster%d", n) }

// The FCU's buttons (Press, one push; Set by its lamp, a value of the same
// name, where the profile reads it): the autopilots, autothrust, LOC,
// APPR, EXPED (A320), ALT (A380), and the captain's FD and LS. They are
// the panel's keys; the autopilot's state and the pilot's commands are
// APMaster, FD, ATHR, … (autopilot.go).
const (
	FCUAP1   = "fcuAp1"
	FCUAP2   = "fcuAp2"
	FCUATHR  = "fcuAthr"
	FCULOC   = "fcuLoc"
	FCUAPPR  = "fcuAppr"
	FCUEXPED = "fcuExped"
	FCUALT   = "fcuAltButton"
	FCUFD    = "fcuFd"
	FCULS    = "fcuLs"
)

// The FCU's knobs (FCUKnob): speed, heading, altitude, vertical speed and
// the captain's baro; each turned up and down a click, pushed (managed;
// the baro: back to QNH) and pulled (selected; the baro: STD), all Press.
const (
	KnobSpeed    = "Spd"
	KnobHeading  = "Hdg"
	KnobAltitude = "Alt"
	KnobVS       = "Vs"
	KnobBaro     = "Baro"
	KnobInc      = "Inc"
	KnobDec      = "Dec"
	KnobPush     = "Push"
	KnobPull     = "Pull"
)

// FCUKnob is the control of knob (KnobSpeed …) moved by op (KnobInc,
// KnobDec, KnobPush, KnobPull): "fcuSpdInc", "fcuBaroPull".
func FCUKnob(knob, op string) string { return "fcu" + knob + op }

// SetNamed puts control name to its position called position (the
// profile's Action.Named: an ADIRS "nav", an engine mode "start", an
// autobrake "med"), as SetValue with that position's value; now is its
// state (none: an empty one), for a toggle or a counted button.
// ErrNoPosition: the control has no such position (Positions lists them).
func (c *Controls) SetNamed(name, position string, now ...State) error {
	c.mu.Lock()
	a, ok := c.actions[name]
	c.mu.Unlock()
	if !ok {
		return fmt.Errorf("%w: %s", ErrNoControl, name)
	}
	v, ok := a.Named[position]
	if !ok {
		return fmt.Errorf("%w: %s %q (%v)", ErrNoPosition, name, position, positionsOf(a))
	}
	st := State{}
	if len(now) > 0 {
		st = now[0]
	}
	return c.SetValue(name, v, st)
}

// Positions are control name's named positions in order of their values
// (ties by name); nil when it has none or the profile has no such control.
func (c *Controls) Positions(name string) []string {
	c.mu.Lock()
	a, ok := c.actions[name]
	c.mu.Unlock()
	if !ok {
		return nil
	}
	return positionsOf(a)
}

func positionsOf(a Action) []string {
	if len(a.Named) == 0 {
		return nil
	}
	out := make([]string, 0, len(a.Named))
	for k := range a.Named {
		out = append(out, k)
	}
	slices.SortFunc(out, func(x, y string) int {
		return cmp.Or(cmp.Compare(a.Named[x], a.Named[y]), strings.Compare(x, y))
	})
	return out
}
