//go:build windows
// +build windows

// Package systems reads the user aircraft's systems — power, radios,
// engines, brakes, lights, doors, transponder, flaps and gear — through a
// profile: a default set of standard SimVars, and per-model overrides as
// data (JSON) for aircraft that drive their systems with their own
// variables (the Fenix A320 family with L:vars). Local override files go on
// top: an override wins per value.
package systems

import (
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math"
	"path"
	"slices"
	"strings"

	"github.com/mrlm-net/simconnect/pkg/dict"
	"github.com/mrlm-net/simconnect/pkg/insim"
)

// The values a profile resolves. A profile gives some or all of them; the
// default profile gives every one.
const (
	Battery      = "battery"      // battery master on
	Volts        = "volts"        // bus / battery volts
	Powered      = "powered"      // buses have power
	Avionics     = "avionics"     // avionics powered
	ExtAvailable = "extAvailable" // external power available
	ExtOn        = "extOn"        // external power feeding
	COM1Power    = "com1"         // COM 1 working
	COM2Power    = "com2"         // COM 2 working
	EngineCount  = "engines"      // number of engines
	ParkingBrake = "parkingBrake"
	LightBeacon  = "lightBeacon"
	LightNav     = "lightNav"
	LightStrobe  = "lightStrobe"
	LightLanding = "lightLanding"
	LightTaxi    = "lightTaxi"
	XPDRState    = "xpdrState" // transponder state (0 off, 1 standby, 2 test, 3 on, 4 alt)
	XPDRCode     = "xpdrCode"  // the code, BCD16 (Bco16)
	FlapsPct     = "flapsPct"  // flaps handle, percent
	GearDown     = "gearDown"  // gear handle down
	// COM frequencies, MHz: active and standby of COM 1 and 2.
	COM1Active  = "com1Active"
	COM1Standby = "com1Standby"
	COM2Active  = "com2Active"
	COM2Standby = "com2Standby"
	// Ground equipment (#667): wheel chocks in place, the aircraft's own
	// ground power unit connected (a model that has them; not in the
	// default).
	Chocks = "chocks"
	GPU    = "gpu"
	// The sim's pushback for the user aircraft (Services Variables):
	// a tug attached, a pushback possible here, waiting to push (#666).
	PushbackAttached  = "pushbackAttached"
	PushbackAvailable = "pushbackAvailable"
	PushbackWait      = "pushbackWait"
	// Copilot callouts: ground spoilers armed and deployed (percent, the
	// higher side) for "spoilers" on touchdown.
	SpoilersArmed = "spoilersArmed"
	SpoilersPct   = "spoilersPct"
	// Cabin (#759): the seat belt sign on, the no smoking sign (0 off, 1
	// auto, 2 on; a two-way switch 0 or 1), external power on (feeding,
	// the switch's state).
	Seatbelts = "seatbelts"
	NoSmoking = "noSmoking"
	ExtPower  = "extPower"
	// FuelQty: the fuel on board, gallons (FUEL TOTAL QUANTITY, the
	// default's): 0 is empty, and an engine start waits forever.
	FuelQty = "fuelGal"
)

// StarterVolts: the volts of the battery that cranks the engine;
// StarterReady: enough of them to crank (atLeast, as powered). Not in the
// default: a profile without them reads as unknown (State.HasStarterVolts,
// HasStarterReady), not as false.
const (
	StarterVolts = "starterVolts"
	StarterReady = "starterReady"
)

// Light aircraft values (the stock C172 G1000's profile; not in the
// default): avionics bus 1's volts (electrical bus 6 in the stock C172
// G1000), the second avionics switch and its bus' volts (avionics bus 2,
// electrical bus 7), the autopilot's circuit powered
// (AutopilotState.Powered), engine 1's mixture lever (percent, 100 full
// rich), the fuel selector (FUEL TANK SELECTOR:1) and the electric fuel
// pump.
const (
	AvionicsBus1 = "avionicsBus1"
	Avionics2    = "avionics2"
	AvionicsBus2 = "avionicsBus2"
	APPowered    = "apPowered"
	Mixture      = "mixture1"
	FuelSelector = "fuelSelector"
	FuelPump     = "fuelPump"
)

// The captain's audio control panel: each channel's volume knob 0…1 and
// its receive key (on 1), for an add-on's own voices on that channel
// (VHF 1–3 the radios, INT the interphone, CAB the cabin, PA the
// announcements). The default profile has none: absent is full volume,
// received.
const (
	ACPVhf1Volume  = "acpVhf1Volume"
	ACPVhf1Receive = "acpVhf1Receive"
	ACPVhf2Volume  = "acpVhf2Volume"
	ACPVhf2Receive = "acpVhf2Receive"
	ACPVhf3Volume  = "acpVhf3Volume"
	ACPVhf3Receive = "acpVhf3Receive"
	ACPIntVolume   = "acpIntVolume"
	ACPIntReceive  = "acpIntReceive"
	ACPCabVolume   = "acpCabVolume"
	ACPCabReceive  = "acpCabReceive"
	ACPPaVolume    = "acpPaVolume"
	ACPPaReceive   = "acpPaReceive"
)

// InstrumentPrefix starts the keys of a profile's values that are not
// read here but by pkg/instruments: "inst.<field>" replaces an instrument
// field's SimVar (its first var, in its unit, times its scale), or marks
// the field absent when it gives no vars; "inst.<group>.<name>" adds a
// value of the model's own to that group's frames. A Reader and its State
// leave them out; the default profile has none.
const InstrumentPrefix = "inst."

// IsInstrument reports whether key is one of pkg/instruments' values
// (InstrumentPrefix).
func IsInstrument(key string) bool { return strings.HasPrefix(key, InstrumentPrefix) }

// CabinCall is the action calling the cabin crew (a press, no state;
// Controls.Press): the Fenix's CALLS ALL button (#759).
const CabinCall = "cabinCall"

// The sim's own ground services for the user aircraft, requested by name
// with Controls.Request (#666): the standard key events by default (MSFS
// 2024 SDK Key Events), a model's own way where its profile gives one.
const (
	Jetway      = "jetway"      // TOGGLE_JETWAY: a jetway at a parking spot, or sent away
	Stairs      = "stairs"      // TOGGLE_RAMPTRUCK: a boarding ramp, or sent away
	Baggage     = "baggage"     // REQUEST_LUGGAGE: the baggage loader
	Catering    = "catering"    // REQUEST_CATERING: the catering truck
	PowerSupply = "powerSupply" // REQUEST_POWER_SUPPLY: a ground power unit
	FuelTruck   = "fuelTruck"   // REQUEST_FUEL_KEY: a fuel truck (at a parking spot)
	Pushback    = "pushback"    // TOGGLE_PUSHBACK: the pushback tug
)

// Engine values: "engineRunning1"…"engineRunning4", "starter1"…"starter4";
// doors "door0"…"door3" (EXIT OPEN, open > 0).
func EngineRunning(n int) string { return fmt.Sprintf("engineRunning%d", n) }
func Starter(n int) string       { return fmt.Sprintf("starter%d", n) }
func Door(n int) string          { return fmt.Sprintf("door%d", n) }

// Per engine n (1–4), for copilot callouts: the reverser engaged and its
// nozzle deployed (percent) for "reverse green", N1 (percent) for "thrust
// set".
func Reverser(n int) string    { return fmt.Sprintf("reverser%d", n) }
func ReverserPct(n int) string { return fmt.Sprintf("reverserPct%d", n) }
func N1(n int) string          { return fmt.Sprintf("n1_%d", n) }

// Value is how one value is read: one variable, or several combined.
type Value struct {
	// Vars are the SimVars or L:vars ("L:S_OH_ELEC_BAT1"), in Unit
	// ("number" when empty). With several, Combine joins them.
	Vars []string `json:"vars"`
	Unit string   `json:"unit,omitempty"`
	// Combine: "any" (true when any is true), "max", "min"; "bits" each
	// var that is true as a bit, the first 1, the second 2, the third 4
	// (the magnetos right and left as 0–3); "" the first.
	Combine string `json:"combine,omitempty"`
	// TrueAt: a variable counts as true (1) only at these positions (a
	// three-position strobe switch true only at 2); else true when not 0.
	// AtLeast: true at this value or more (bus volts as powered).
	TrueAt  []float64 `json:"trueAt,omitempty"`
	AtLeast *float64  `json:"atLeast,omitempty"`
	// Scale multiplies the result (a frequency in kHz as MHz: 0.001); 0 is 1.
	Scale float64 `json:"scale,omitempty"`
	// InSim reads the value in the sim's JS instead (pkg/insim), when the
	// in-sim bridge answers (Reader.SetInSim, Reader.RefreshInSim): steps
	// in order (a setup var set, a wait, the read), the gets' values taken
	// as Vars' are (Combine, TrueAt, AtLeast, Scale). Without the bridge
	// the value reads Vars as before; a value with InSim alone is then
	// not in State.Values.
	InSim []insim.Step `json:"inSim,omitempty"`
	// Note says how it was found ("measured", "assumed: ...").
	Note string `json:"note,omitempty"`
}

// Match picks the aircraft a profile is for: any of its rules matching
// (all empty: none — only the default matches everything).
type Match struct {
	PackagePrefix []string `json:"packagePrefix,omitempty"` // addons.Package folder, e.g. "fnx-aircraft"
	TitleContains []string `json:"titleContains,omitempty"` // the aircraft title (TITLE), any case
	ATCType       []string `json:"atcType,omitempty"`       // ATC TYPE, e.g. "A320"
}

// Profile is a set of values for some aircraft.
type Profile struct {
	Name     string           `json:"name"`
	Match    Match            `json:"match"`
	Measured string           `json:"measured,omitempty"` // how and where it was measured
	Values   map[string]Value `json:"values"`
	// Actions are how a model is operated where the standard key events
	// do not do it (pkg/avionics), by name: "com1Swap", "com2Swap".
	Actions map[string]Action `json:"actions,omitempty"`
	// EFB is the aircraft's tablet when it serves one over HTTP (the Fenix
	// EFB on port 8083); nil none (#667).
	EFB *EFB `json:"efb,omitempty"`
	// Doors are the aircraft's exits by name, in the order of EXIT OPEN
	// and TOGGLE_AIRCRAFT_EXIT (Door(0) is exit 1); their number is how many
	// it has. The default: "Door 1"…"Door 4"; the Fenix: its 8 (#700). A
	// door without its own value and action reads EXIT OPEN:n and toggles
	// TOGGLE_AIRCRAFT_EXIT n+1. In JSON, "doors" is these names, or
	// objects {"name": "L2", "exit": 4} naming each door's exit (Exits),
	// with "efb" when the door is moved through the tablet (DoorEFB).
	Doors []string `json:"doors,omitempty"`
	// Exits are the doors' exits (TOGGLE_AIRCRAFT_EXIT k toggles EXIT
	// OPEN:k-1), by door; none, or 0: door n is exit n+1. With exits, the
	// doors' values and actions are those exits' (the Fenix A319: L1 1, L2
	// 4, R1 5, R2 8).
	Exits []int `json:"exits,omitempty"`
	// DoorEFB are the doors' tablet data refs, by door: "" the exit's
	// event; the Fenix's cargo doors ("doors.cargo.forward", #759).
	DoorEFB []string `json:"doorEFB,omitempty"`
	// Base: a profile for an aircraft type (the A320 family on the
	// standard SimVars), used when no model's profile matches; Extends: a
	// model's profile goes on top of that base (#759).
	Base    bool   `json:"base,omitempty"`
	Extends string `json:"extends,omitempty"`
	// SpeedCheckKt is the speed of the take-off roll's speed check: 80 by
	// Boeing-style procedures, 100 by Airbus. TakeoffSpeeds is the type's
	// table of V-speeds, for aircraft whose FMS gives none (V1, VR, V2 not
	// read); an empty one gives none.
	SpeedCheckKt  int         `json:"speedCheckKt,omitempty"`
	TakeoffSpeeds *SpeedTable `json:"takeoffSpeeds,omitempty"`
	// FlapDetents are the flap lever's positions as said, by FLAPS HANDLE
	// INDEX: an A320 "zero", "one", "two", "three", "full"; a 737 "up", "1",
	// "2", "5" … (the copilot's "flaps one", "flaps 5"); none: not known.
	FlapDetents []string `json:"flapDetents,omitempty"`
	// Class, TakeoffComputer, ReducedThrust and ChecklistFamily are
	// State's (class.go): a type's base gives them, a model or a local
	// override can change them; no class: the sim's data decides.
	Class           string `json:"class,omitempty"`
	TakeoffComputer string `json:"takeoffComputer,omitempty"`
	ReducedThrust   string `json:"reducedThrust,omitempty"`
	ChecklistFamily string `json:"checklistFamily,omitempty"`
	// PowerUp is how the aircraft is powered up (Controls.PowerUp): key
	// events in order, each only in the state it says. The default: the
	// battery and the avionics master; a model's replaces it whole.
	PowerUp []PowerStep `json:"powerUp,omitempty"`
	// VSpeeds are the type's operating speeds from its handbook (State.VSpeeds);
	// nil none.
	VSpeeds *VSpeeds `json:"vSpeeds,omitempty"`
}

// UnmarshalJSON reads a profile whose "doors" are names or {name, exit}
// objects. Read onto a profile (a local override onto a copy of the
// shipped one, pkg/dict), the fields it gives replace those of p, values
// and actions one by one; doors replace p's doors with their exits.
func (p *Profile) UnmarshalJSON(b []byte) error {
	type plain Profile
	var raw struct {
		plain
		Doors json.RawMessage `json:"doors"`
	}
	raw.plain = plain(*p)
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	*p = Profile(raw.plain)
	if len(raw.Doors) == 0 || string(raw.Doors) == "null" {
		return nil
	}
	var names []string
	if json.Unmarshal(raw.Doors, &names) == nil {
		p.Doors = names
		// The exits of the doors before, unless given with these.
		var given struct {
			Exits   json.RawMessage `json:"exits"`
			DoorEFB json.RawMessage `json:"doorEFB"`
		}
		_ = json.Unmarshal(b, &given)
		if given.Exits == nil {
			p.Exits = nil
		}
		if given.DoorEFB == nil {
			p.DoorEFB = nil
		}
		return nil
	}
	var doors []struct {
		Name string `json:"name"`
		Exit int    `json:"exit"`
		EFB  string `json:"efb"`
	}
	if err := json.Unmarshal(raw.Doors, &doors); err != nil {
		return fmt.Errorf("doors: names, or {name, exit} objects: %w", err)
	}
	p.Doors, p.Exits, p.DoorEFB = nil, nil, nil
	for _, d := range doors {
		if d.Exit < 0 {
			return fmt.Errorf("door %q: exit %d", d.Name, d.Exit)
		}
		p.Doors, p.Exits, p.DoorEFB = append(p.Doors, d.Name), append(p.Exits, d.Exit), append(p.DoorEFB, d.EFB)
	}
	return nil
}

// exit is door n's exit (1-based, TOGGLE_AIRCRAFT_EXIT).
func (p Profile) exit(n int) int {
	if n < len(p.Exits) && p.Exits[n] > 0 {
		return p.Exits[n]
	}
	return n + 1
}

// EFB is where an aircraft's tablet is served: http://<sim host>:Port+Path.
type EFB struct {
	Port int    `json:"port"`
	Path string `json:"path,omitempty"` // "" is "/"
}

// Aircraft is what a profile is matched against.
type Aircraft struct {
	Package string // the package folder (addons.AircraftPackage), "" unknown
	Title   string
	ATCType string
}

// Matches reports whether p is for a.
func (p Profile) Matches(a Aircraft) bool {
	m := p.Match
	for _, pre := range m.PackagePrefix {
		if a.Package != "" && strings.HasPrefix(strings.ToLower(a.Package), strings.ToLower(pre)) {
			return true
		}
	}
	for _, s := range m.TitleContains {
		if a.Title != "" && strings.Contains(strings.ToLower(a.Title), strings.ToLower(s)) {
			return true
		}
	}
	for _, t := range m.ATCType {
		if strings.EqualFold(a.ATCType, t) {
			return true
		}
	}
	return false
}

// Merge is base with over's values on top: over wins per value; its name,
// match and note when it gives them.
func Merge(base, over Profile) Profile {
	out := base
	out.Values = map[string]Value{}
	for k, v := range base.Values {
		out.Values[k] = v
	}
	for k, v := range over.Values {
		out.Values[k] = v
	}
	out.Actions = map[string]Action{}
	for k, a := range base.Actions {
		out.Actions[k] = a
	}
	for k, a := range over.Actions {
		out.Actions[k] = a
	}
	if over.Name != "" {
		out.Name = over.Name
	}
	if over.Measured != "" {
		out.Measured = over.Measured
	}
	if over.EFB != nil {
		out.EFB = over.EFB
	}
	if over.SpeedCheckKt != 0 {
		out.SpeedCheckKt = over.SpeedCheckKt
	}
	if len(over.FlapDetents) > 0 {
		out.FlapDetents = over.FlapDetents
	}
	for _, f := range [][2]*string{{&out.Class, &over.Class}, {&out.TakeoffComputer, &over.TakeoffComputer},
		{&out.ReducedThrust, &over.ReducedThrust}, {&out.ChecklistFamily, &over.ChecklistFamily}} {
		if *f[1] != "" {
			*f[0] = *f[1]
		}
	}
	if over.TakeoffSpeeds != nil {
		out.TakeoffSpeeds = over.TakeoffSpeeds
	}
	if len(over.PowerUp) > 0 {
		out.PowerUp = over.PowerUp
	}
	if over.VSpeeds != nil {
		out.VSpeeds = over.VSpeeds
	}
	if len(over.Doors) > 0 {
		out.Doors, out.Exits, out.DoorEFB = over.Doors, over.Exits, over.DoorEFB
	}
	if len(over.Match.PackagePrefix)+len(over.Match.TitleContains)+len(over.Match.ATCType) > 0 {
		out.Match = over.Match
	}
	return out
}

//go:embed profiles/*.json
var shipped embed.FS

// Profiles are the per-model and type profiles in use: the shipped ones,
// with a host's merged over them by name (pkg/dict "systems.profiles",
// #768).
func Profiles() []Profile {
	return slices.Clone(profilesNow.Load())
}

var profilesNow dict.Value[[]Profile]

func init() {
	dict.Register(dict.Keyed("systems.profiles", "name", "", "", shippedProfiles,
		func(p Profile) string { return p.Name }, func(items []Profile) { profilesNow.Store(items) }))
	_ = dict.Reset("systems.profiles")
}

// shippedProfiles are the embedded profiles.
func shippedProfiles() []Profile {
	var out []Profile
	ents, _ := shipped.ReadDir("profiles")
	for _, e := range ents {
		f, err := shipped.Open(path.Join("profiles", e.Name()))
		if err != nil {
			continue
		}
		if p, err := ReadProfile(f); err == nil {
			out = append(out, p)
		}
		f.Close()
	}
	return out
}

// ReadProfile reads a profile from JSON (a shipped one, or a local
// override file).
func ReadProfile(r io.Reader) (Profile, error) {
	var p Profile
	if err := json.NewDecoder(r).Decode(&p); err != nil {
		return Profile{}, fmt.Errorf("systems: reading profile: %w", err)
	}
	for k, v := range p.Values {
		if len(v.Vars) == 0 && len(v.InSim) == 0 && !IsInstrument(k) {
			return Profile{}, fmt.Errorf("systems: profile %q value %s: no vars", p.Name, k)
		}
		if err := checkInSim(v.InSim, true); err != nil {
			return Profile{}, fmt.Errorf("systems: profile %q value %s: inSim: %w", p.Name, k, err)
		}
		switch v.Combine {
		case "", "any", "max", "min", "bits":
		default:
			return Profile{}, fmt.Errorf("systems: profile %q value %s: combine %q (any, max, min, bits)", p.Name, k, v.Combine)
		}
	}
	for k, a := range p.Actions {
		if err := checkInSim(a.InSim, false); err != nil {
			return Profile{}, fmt.Errorf("systems: profile %q action %s: inSim: %w", p.Name, k, err)
		}
		if err := checkNamed(a); err != nil {
			return Profile{}, fmt.Errorf("systems: profile %q action %s: named: %w", p.Name, k, err)
		}
	}
	return p, nil
}

// checkNamed reports a named position that cannot be set: a name without
// a number, or on a switch of positions one it does not have.
func checkNamed(a Action) error {
	for name, v := range a.Named {
		if name == "" || math.IsNaN(v) || math.IsInf(v, 0) {
			return fmt.Errorf("position %q: %v", name, v)
		}
		if len(a.Positions) > 0 {
			i := int(math.Round(v))
			if i < 0 || i >= len(a.Positions) || a.Positions[i] == "" {
				return fmt.Errorf("position %q: %v is no switch position (0–%d)", name, v, len(a.Positions)-1)
			}
		}
	}
	return nil
}

// checkInSim reports in-sim steps that cannot run; a value's must read
// something (a get), and only an action's set steps take the arg.
func checkInSim(steps []insim.Step, value bool) error {
	if len(steps) == 0 {
		return nil
	}
	if err := insim.Validate(steps); err != nil {
		return err
	}
	gets := 0
	for i, s := range steps {
		if s.Op == insim.OpGet {
			gets++
		}
		if s.Arg && (value || s.Op != insim.OpSet) {
			return fmt.Errorf("step %d: arg on a %s step of a %s", i+1, s.Op, map[bool]string{true: "value", false: "action"}[value])
		}
	}
	if value && gets == 0 {
		return fmt.Errorf("no get step")
	}
	return nil
}

// For is the profile to read a with: the default, the first matching
// shipped or given profile on top, then each matching override (local
// files, in order) on top of that.
func For(a Aircraft, overrides ...Profile) Profile {
	p := Default()
	// The model's profile on its type's base (#759); with no model's, the
	// type's base alone.
	var model, base *Profile
	all := Profiles()
	for i := range all {
		s := &all[i]
		if !s.Matches(a) {
			continue
		}
		if s.Base && base == nil {
			base = s
		} else if !s.Base && model == nil {
			model = s
		}
	}
	if model != nil && model.Extends != "" {
		for i := range all {
			if all[i].Name == model.Extends {
				base = &all[i]
			}
		}
	}
	if base != nil {
		p = Merge(p, *base)
	}
	if model != nil {
		p = Merge(p, *model)
	}
	for _, o := range overrides {
		if o.Matches(a) || len(o.Match.PackagePrefix)+len(o.Match.TitleContains)+len(o.Match.ATCType) == 0 && o.Name == p.Name {
			p = Merge(p, o)
		}
	}
	return withDoors(withSpeeds(p, a))
}

// withDoors gives every door of p.Doors its value and action (the
// standard EXIT OPEN:n and TOGGLE_AIRCRAFT_EXIT n+1) where p has none, and
// drops the default's doors beyond its number.
func withDoors(p Profile) Profile {
	if len(p.Doors) == 0 {
		return withCounters(p)
	}
	values, actions := map[string]Value{}, map[string]Action{}
	for k, v := range p.Values {
		values[k] = v
	}
	for k, a := range p.Actions {
		actions[k] = a
	}
	// With exits mapped, the default's doors (EXIT OPEN:n, exit n+1) give
	// way to the exits'; a value or action a profile gives itself stays
	// (E12).
	mapped := len(p.Exits) > 0
	def := Default()
	for n := 0; n < max(10, len(p.Doors)); n++ {
		if n >= len(p.Doors) {
			delete(values, Door(n))
			delete(actions, Door(n))
			continue
		}
		k := p.exit(n)
		if v, ok := values[Door(n)]; !ok || mapped && sameValue(v, def.Values[Door(n)]) {
			values[Door(n)] = Value{Vars: []string{fmt.Sprintf("EXIT OPEN:%d", k-1)}, Unit: "percent"}
		}
		if a, ok := actions[Door(n)]; !ok || mapped && sameAction(a, def.Actions[Door(n)]) {
			exit := uint32(k)
			actions[Door(n)] = Action{Event: "TOGGLE_AIRCRAFT_EXIT", Toggle: true, Data: &exit}
			if n < len(p.DoorEFB) && p.DoorEFB[n] != "" {
				actions[Door(n)] = Action{EFB: p.DoorEFB[n]}
			}
		}
	}
	p.Values, p.Actions = values, actions
	return withCounters(p)
}

// sameValue reports whether a and b read the same way.
func sameValue(a, b Value) bool {
	sameAtLeast := a.AtLeast == nil && b.AtLeast == nil || a.AtLeast != nil && b.AtLeast != nil && *a.AtLeast == *b.AtLeast
	return slices.Equal(a.Vars, b.Vars) && a.unit() == b.unit() && a.Combine == b.Combine &&
		slices.Equal(a.TrueAt, b.TrueAt) && sameAtLeast && a.Scale == b.Scale && slices.Equal(a.InSim, b.InSim)
}

// sameAction reports whether a and b operate a control the same way.
func sameAction(a, b Action) bool {
	sameData := a.Data == nil && b.Data == nil || a.Data != nil && b.Data != nil && *a.Data == *b.Data
	return a.Press == b.Press && a.Set == b.Set && slices.Equal(a.Also, b.Also) && a.Event == b.Event && a.Toggle == b.Toggle &&
		sameData && a.EFB == b.EFB && a.Counter == b.Counter && slices.Equal(a.Positions, b.Positions) && slices.Equal(a.Args, b.Args) &&
		a.Exact == b.Exact && slices.Equal(a.InSim, b.InSim) && maps.Equal(a.Named, b.Named)
}

// withCounters reads each counted button's counter (Action.Counter) as
// the value "<action>Counter": Controls presses it from where it stands.
func withCounters(p Profile) Profile {
	for name, a := range p.Actions {
		if a.Counter != "" {
			if p.Values == nil {
				p.Values = map[string]Value{}
			}
			p.Values[name+"Counter"] = Value{Vars: []string{a.Counter}}
		}
	}
	return p
}

// vars are the distinct variables p reads, with their units, in a stable
// order.
func (p Profile) vars() []varUnit {
	seen := map[varUnit]bool{}
	var out []varUnit
	keys := make([]string, 0, len(p.Values))
	for k := range p.Values {
		if !IsInstrument(k) {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	for _, k := range keys {
		v := p.Values[k]
		for _, name := range v.Vars {
			vu := varUnit{name, v.unit()}
			if !seen[vu] {
				seen[vu] = true
				out = append(out, vu)
			}
		}
	}
	return out
}

type varUnit struct{ name, unit string }

func (v Value) unit() string {
	if v.Unit == "" {
		return "number"
	}
	return v.Unit
}

// resolve is v from the variables read (by var and unit).
func (v Value) resolve(read map[varUnit]float64) float64 {
	if len(v.Vars) == 0 {
		return 0 // nothing to read (a profile not through ReadProfile)
	}
	vals := make([]float64, 0, len(v.Vars))
	for _, name := range v.Vars {
		vals = append(vals, read[varUnit{name, v.unit()}])
	}
	return v.combine(vals)
}

// combine is v from its variables' values, in order (Vars read, or its
// InSim gets): TrueAt, Combine, Scale and AtLeast applied.
func (v Value) combine(raw []float64) float64 {
	if len(raw) == 0 {
		return 0
	}
	vals := make([]float64, 0, len(raw))
	for _, x := range raw {
		if len(v.TrueAt) > 0 {
			if slices.Contains(v.TrueAt, x) {
				x = 1
			} else {
				x = 0
			}
		}
		vals = append(vals, x)
	}
	var out float64
	switch v.Combine {
	case "any":
		for _, x := range vals {
			if x != 0 {
				out = 1
			}
		}
	case "max":
		out = math.Inf(-1)
		for _, x := range vals {
			out = math.Max(out, x)
		}
	case "min":
		out = math.Inf(1)
		for _, x := range vals {
			out = math.Min(out, x)
		}
	case "bits":
		for i, x := range vals {
			if x != 0 {
				out += math.Ldexp(1, i)
			}
		}
	default:
		out = vals[0]
	}
	if v.Scale != 0 {
		out *= v.Scale
	}
	if v.AtLeast != nil {
		if out >= *v.AtLeast {
			return 1
		}
		return 0
	}
	return out
}

// Action is one way of operating a control, one of:
//   - Press: a button variable clicked (set to 1, then back to 0);
//   - Set: a variable set to the state wanted (1 on or open, 0 off or
//     closed), e.g. the Fenix's L:B_CONFIG_CHOCKS;
//   - Event: a key event; with Toggle it is sent only when the state
//     differs from the one wanted (TOGGLE_AIRCRAFT_EXIT), else with the
//     state as its data (PARKING_BRAKE_SET 1 or 0); Data is sent instead
//     when given (the exit's index);
//   - EFB: a boolean data ref written through the aircraft's tablet API
//     (Profile.EFB, GraphQL writeBool): the Fenix's chocks and GPU, which
//     take no L:var write (measured).
type Action struct {
	Press string `json:"press,omitempty"` // e.g. "L:S_PED_RMP1_XFER"
	Set   string `json:"set,omitempty"`
	// Also: further variables Set writes the same value to (the Fenix's
	// thrust levers, one variable each); on an Event action, further key
	// events sent after Event with the same data (one per engine), not
	// with OffEvent.
	Also   []string `json:"also,omitempty"`
	Event  string   `json:"event,omitempty"`
	Toggle bool     `json:"toggle,omitempty"`
	Data   *uint32  `json:"data,omitempty"`
	EFB    string   `json:"efb,omitempty"` // e.g. "fenix.efb.chocks"
	// Counter: a push button counted up (the Fenix's EXT PWR, CALLS ALL):
	// pressed from an even count to +1, released to +2 (as FSUIPC's
	// presets), #759.
	Counter string `json:"counter,omitempty"`
	// On and Off: what Set writes for on and off (nil: 1 and 0), for a
	// switch of more positions (the Fenix's landing lights: retract 0, off
	// 1, on 2).
	On  *float64 `json:"on,omitempty"`
	Off *float64 `json:"off,omitempty"`
	// Events: Set sends Event for on and OffEvent for off instead of a
	// toggle ("LANDING_LIGHTS_ON" / "LANDING_LIGHTS_OFF").
	OffEvent string `json:"offEvent,omitempty"`
	// Value: Event carries the value SetValue is given (a heading, an
	// axis), times Scale (nil: 1), rounded; a negative one as its two's
	// complement (#962). SetValue on a Set writes the value times Scale
	// plus Offset too (throttle 0…100 to a lever 2…5: scale 0.03, offset 2).
	Value bool     `json:"value,omitempty"`
	Scale *float64 `json:"scale,omitempty"`
	// Offset is added after Scale (an axis from −16383 for 0, the brakes).
	Offset *float64 `json:"offset,omitempty"`
	// Min and Max: SetValue clamps the value it is given to them before
	// Scale and Offset (nil: no bound); the throttles 0…100.
	Min *float64 `json:"min,omitempty"`
	Max *float64 `json:"max,omitempty"`
	// Encoder: SetValue turns a relative knob, a counter variable
	// ("L:E_FCU_SPEED") a click per Step of the value shown (Display, a
	// value of the profile: "N_FCU_SPEED" read), from its count now (the
	// value name+"Encoder", read). Wake: a display reading 0 is dashed
	// (the Fenix's managed heading): one click shows it, and SetValue
	// returns ErrEncoderWoken to be called again with a fresh state.
	// Press turns it On clicks (nil: 1; −1 down) from its count now: an
	// FCU knob's up and down keys.
	Encoder string  `json:"encoder,omitempty"`
	Display string  `json:"display,omitempty"`
	Step    float64 `json:"step,omitempty"`
	Wake    bool    `json:"wake,omitempty"`
	// Positions: a rotary switch with a key event per position (the
	// magnetos: MAGNETO1_OFF … MAGNETO1_START), each sent with Data (nil:
	// 1). SetValue v sends position v; Set sends position On for on (nil:
	// 1) and Off for off (nil: 0); Press sends position On. An entry
	// "L:<var>" is a button of its own for that position, pressed (1, then
	// 0): the Fenix's autobrake LO, MED and MAX.
	Positions []string `json:"positions,omitempty"`
	// Named: the control's positions by name, each the value SetValue is
	// given (Controls.SetNamed, Controls.Positions): an ADIRS knob's
	// {"off": 0, "nav": 1}, a Positions switch's indexes. Numbers keep
	// working through SetValue.
	Named map[string]float64 `json:"named,omitempty"`
	// Args: Event's data, two to five (the C172's avionics bus link
	// ELECTRICAL_BUS_TO_BUS_CONNECTION_TOGGLE 6, 1), sent as
	// TransmitClientEventEx1 for on and off alike (a toggle: with Toggle,
	// only when the state differs); the client needs ControlClientEx1.
	Args []uint32 `json:"args,omitempty"`
	// Exact: with the in-sim bridge, Set reads the control's state in the
	// sim (the value of the same name's InSim steps), operates the control
	// while it is wrong (at most ExactTries times, ExactGap apart) and
	// reads it again; ErrNotExact when it stays wrong. Without the bridge,
	// or with a value without InSim, Set works as before.
	Exact bool `json:"exact,omitempty"`
	// InSim operates the control in the sim's JS (pkg/insim) when the
	// bridge answers: steps in order, a set step with "arg" writing the
	// value wanted (Set: On or 1 / Off or 0; SetValue: the value after
	// Min, Max, Scale and Offset; Press: On or 1). Without the bridge the
	// action's other way is used; with none, the error is
	// insim.ErrNotInstalled.
	InSim []insim.Step `json:"inSim,omitempty"`
	Note  string       `json:"note,omitempty"`
}

// The actions a profile may give: the radios' swap (pkg/avionics), and
// the ground controls Controls operates by the value they change: Door(n),
// Chocks, GPU, ParkingBrake (#667).
const (
	COM1Swap = "com1Swap"
	COM2Swap = "com2Swap"
)
