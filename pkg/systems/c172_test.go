//go:build windows

package systems

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/mrlm-net/simconnect/pkg/types"
)

// ex1Client is a fakeControlClient that also sends key events with five
// data, recorded as "EVENT d0 d1 d2 d3 d4".
type ex1Client struct {
	fakeControlClient
	ex []string
}

func (f *ex1Client) TransmitClientEventEx1(_ uint32, id uint32, _ uint32, _ types.SIMCONNECT_EVENT_FLAG, d [5]uint32) error {
	f.ex = append(f.ex, fmt.Sprintf("%s %d %d %d %d %d", f.mapped[id], d[0], d[1], d[2], d[3], d[4]))
	return nil
}

var c172 = Aircraft{Title: "C172SP G1000 Passengers"}

// TestC172Profile: the stock C172 G1000 matched by its title (the MSFS
// 2020 title too), a light aircraft with the handbook's speeds, the flap
// detents and its checklist family; a C172 without the G1000 in its title
// keeps the default.
func TestC172Profile(t *testing.T) {
	for _, a := range []Aircraft{c172, {Title: "Cessna Skyhawk G1000 Asobo"}} {
		if p := For(a); p.Name != "Cessna 172S G1000" {
			t.Errorf("%s: profile %q", a.Title, p.Name)
		}
	}
	if p := For(Aircraft{Title: "Cessna 172", ATCType: "C172"}); p.Name != "default" {
		t.Errorf("a plain C172: profile %q", p.Name)
	}
	p := For(c172)
	s := resolveState(p, map[varUnit]float64{{"FLAPS HANDLE INDEX", "number"}: 3})
	v := s.VSpeeds
	if s.Class != ClassGA || s.ChecklistFamily != "Cessna 172S G1000" || s.FlapsSaid != "full" {
		t.Errorf("class %q, family %q, flaps %q", s.Class, s.ChecklistFamily, s.FlapsSaid)
	}
	if v.VR != 55 || v.VX != 62 || v.VY != 74 || v.BestGlide != 68 || v.VNO != 129 || v.VNE != 163 ||
		v.VFE["10"] != 110 || v.VFE["full"] != 85 || v.ApproachFlapsFullMin != 60 || v.Source == "" {
		t.Errorf("speeds %+v", v)
	}
	if d := resolveState(Default(), nil); d.VSpeeds.VR != 0 {
		t.Errorf("default: speeds %+v", d.VSpeeds)
	}
}

// TestC172BusVoltages: the C172 reads its buses as ELECTRICAL BUS
// VOLTAGE:n (ELECTRICAL MAIN BUS VOLTAGE reads 0 V on a powered C172,
// live 2026-12-31): the main bus (index 1, to confirm live) for volts and
// powered, bus 7 for avionics bus 2; the default keeps ELECTRICAL MAIN BUS
// VOLTAGE.
func TestC172BusVoltages(t *testing.T) {
	p := For(c172)
	for k, want := range map[string]string{Volts: "ELECTRICAL BUS VOLTAGE:1", Powered: "ELECTRICAL BUS VOLTAGE:1", AvionicsBus2: "ELECTRICAL BUS VOLTAGE:7", InstrumentPrefix + "busVolts": "ELECTRICAL BUS VOLTAGE:1"} {
		if got := p.Values[k].Vars; !slices.Equal(got, []string{want}) {
			t.Errorf("%s: %v, want %s", k, got, want)
		}
	}
	s := resolveState(p, map[varUnit]float64{
		{"ELECTRICAL BUS VOLTAGE:1", "volts"}: 28, {"ELECTRICAL BUS VOLTAGE:7", "volts"}: 27.5,
		{"ELECTRICAL MAIN BUS VOLTAGE", "volts"}: 0,
	})
	if s.Values[Volts] != 28 || s.Values[Powered] == 0 || s.Values[AvionicsBus2] == 0 {
		t.Errorf("powered C172: volts %v, powered %v, bus 2 %v", s.Values[Volts], s.Values[Powered], s.Values[AvionicsBus2])
	}
	if dark := resolveState(p, map[varUnit]float64{{"ELECTRICAL BUS VOLTAGE:1", "volts"}: 5}); dark.Values[Powered] != 0 || dark.Values[AvionicsBus2] != 0 {
		t.Errorf("dark C172: powered %v, bus 2 %v", dark.Values[Powered], dark.Values[AvionicsBus2])
	}
	d := Default()
	if !slices.Equal(d.Values[Volts].Vars, []string{"ELECTRICAL MAIN BUS VOLTAGE"}) || !slices.Equal(d.Values[Powered].Vars, []string{"ELECTRICAL MAIN BUS VOLTAGE"}) {
		t.Errorf("default: volts %v, powered %v", d.Values[Volts].Vars, d.Values[Powered].Vars)
	}
}

// TestAutopilotPower: the C172 reads its autopilot's power; with none the
// autopilot is not usable; a profile that does not read it (the default)
// always is.
func TestAutopilotPower(t *testing.T) {
	p := For(c172)
	dark := resolveState(p, map[varUnit]float64{{"AUTOPILOT MASTER", "bool"}: 1})
	if !dark.AP.PowerKnown || dark.AP.Powered || dark.AP.Usable() {
		t.Errorf("bus 2 dark: %+v", dark.AP)
	}
	lit := resolveState(p, map[varUnit]float64{{"CIRCUIT AUTOPILOT ON", "bool"}: 1})
	if !lit.AP.Usable() {
		t.Errorf("powered: %+v", lit.AP)
	}
	if d := resolveState(Default(), nil); d.AP.PowerKnown || !d.AP.Usable() {
		t.Errorf("default: %+v", d.AP)
	}
}

// TestC172PowerUp: cold and dark the battery, the avionics master and
// avionics switch 2 go on; with switch 2 on and its bus (7) still dark the
// bus connection is toggled once through TransmitClientEventEx1 (7, 1),
// not again on a state read late, not at all once the bus has power or
// while the main bus is dark.
func TestC172PowerUp(t *testing.T) {
	f := &ex1Client{fakeControlClient: fakeControlClient{mapped: map[uint32]string{}, defs: map[uint32]string{}}}
	c := NewControls(f, 0)
	c.Use(For(c172))
	sent, err := c.PowerUp(State{Values: map[string]float64{}})
	if err != nil || !slices.Equal(sent, []string{"MASTER_BATTERY_SET", "AVIONICS_MASTER_SET", "AVIONICS_MASTER_2_SET"}) {
		t.Fatalf("cold and dark: %v %v", sent, err)
	}
	if !slices.Equal(f.sent, []string{"MASTER_BATTERY_SET 1", "AVIONICS_MASTER_SET 1", "AVIONICS_MASTER_2_SET 1"}) || len(f.ex) != 0 {
		t.Errorf("sent %q, ex %q", f.sent, f.ex)
	}
	busDark := State{Values: map[string]float64{Battery: 1, Powered: 1, Avionics: 1, AvionicsBus1: 1, Avionics2: 1, AvionicsBus2: 0}}
	if sent, err := c.PowerUp(busDark); err != nil || !slices.Equal(sent, []string{"ELECTRICAL_BUS_TO_BUS_CONNECTION_TOGGLE"}) {
		t.Fatalf("bus 2 dark: %v %v", sent, err)
	}
	if !slices.Equal(f.ex, []string{"ELECTRICAL_BUS_TO_BUS_CONNECTION_TOGGLE 7 1 0 0 0"}) {
		t.Errorf("ex %q", f.ex)
	}
	if sent, _ := c.PowerUp(busDark); len(sent) != 0 {
		t.Errorf("toggled again on a late state: %v", sent)
	}
	// A fresh aircraft: the bus up, or the main bus dark, toggles nothing.
	for _, now := range []State{
		{Values: map[string]float64{Battery: 1, Powered: 1, Avionics: 1, AvionicsBus1: 1, Avionics2: 1, AvionicsBus2: 1}},
		{Values: map[string]float64{Battery: 1, Powered: 0, Avionics: 1, AvionicsBus1: 0, Avionics2: 1, AvionicsBus2: 0}},
	} {
		c.Use(For(c172))
		f.ex = nil
		if sent, _ := c.PowerUp(now); len(sent) != 0 || len(f.ex) != 0 {
			t.Errorf("%v: sent %v %q", now.Values, sent, f.ex)
		}
	}
}

// TestC172AvionicsBus1: avionics bus 1 (electrical bus 6, read as
// ELECTRICAL BUS VOLTAGE:6) dark with its switch on is connected to bus 1
// by the toggle (6, 1), once; with its switch off, or the bus lit, not.
func TestC172AvionicsBus1(t *testing.T) {
	if got := For(c172).Values[AvionicsBus1].Vars; !slices.Equal(got, []string{"ELECTRICAL BUS VOLTAGE:6"}) {
		t.Errorf("avionicsBus1: %v", got)
	}
	f := &ex1Client{fakeControlClient: fakeControlClient{mapped: map[uint32]string{}, defs: map[uint32]string{}}}
	c := NewControls(f, 0)
	c.Use(For(c172))
	dark := State{Values: map[string]float64{Battery: 1, Powered: 1, Avionics: 1, AvionicsBus1: 0, Avionics2: 1, AvionicsBus2: 1}}
	if sent, err := c.PowerUp(dark); err != nil || !slices.Equal(sent, []string{"ELECTRICAL_BUS_TO_BUS_CONNECTION_TOGGLE"}) {
		t.Fatalf("bus 6 dark: %v %v", sent, err)
	}
	if !slices.Equal(f.ex, []string{"ELECTRICAL_BUS_TO_BUS_CONNECTION_TOGGLE 6 1 0 0 0"}) {
		t.Errorf("ex %q", f.ex)
	}
	if sent, _ := c.PowerUp(dark); len(sent) != 0 {
		t.Errorf("toggled again on a late state: %v", sent)
	}
	for _, now := range []State{
		{Values: map[string]float64{Battery: 1, Powered: 1, Avionics: 0, AvionicsBus1: 0, Avionics2: 1, AvionicsBus2: 1}},
		{Values: map[string]float64{Battery: 1, Powered: 1, Avionics: 1, AvionicsBus1: 1, Avionics2: 1, AvionicsBus2: 1}},
	} {
		c.Use(For(c172))
		f.ex = nil
		sent, _ := c.PowerUp(now)
		if len(f.ex) != 0 {
			t.Errorf("%v: sent %v %q", now.Values, sent, f.ex)
		}
	}
}

// TestPowerUpDefault: the default powers the battery and the avionics
// master only, each while off; a client without TransmitClientEventEx1
// cannot toggle the C172's bus (ErrNoEx1); a profile without a power-up
// has no such control.
func TestPowerUpDefault(t *testing.T) {
	f := &fakeControlClient{mapped: map[uint32]string{}, defs: map[uint32]string{}}
	c := NewControls(f, 0)
	c.Use(For(Aircraft{Title: "Asobo A320neo", ATCType: "A320"}))
	if sent, err := c.PowerUp(State{Values: map[string]float64{Battery: 1}}); err != nil || !slices.Equal(sent, []string{"AVIONICS_MASTER_SET"}) {
		t.Errorf("default: %v %v", sent, err)
	}
	c.Use(For(c172))
	_, err := c.PowerUp(State{Values: map[string]float64{Battery: 1, Powered: 1, Avionics: 1, Avionics2: 1}})
	if !errors.Is(err, ErrNoEx1) {
		t.Errorf("no Ex1: %v", err)
	}
	c.Use(Profile{})
	if _, err := c.PowerUp(State{}); !errors.Is(err, ErrNoControl) {
		t.Errorf("no power-up: %v", err)
	}
}

// TestC172GroundServices: the C172 profile says which of the sim's ground
// services it has: a fuel truck, but no jetway, stairs, baggage loader,
// catering, ground power unit or pushback tug (an empty action, {}, is not
// fitted). Stock airliners keep them all.
func TestC172GroundServices(t *testing.T) {
	f := &fakeControlClient{mapped: map[uint32]string{}, defs: map[uint32]string{}}
	c := NewControls(f, 0)
	c.Use(For(c172))
	if !c.Can(FuelTruck) {
		t.Error("C172: no fuel truck")
	}
	for _, s := range []string{Jetway, Stairs, Baggage, Catering, PowerSupply, Pushback} {
		if c.Can(s) {
			t.Errorf("C172: Can(%s) true", s)
		}
		if err := c.Set(s, true, State{}); !errors.Is(err, ErrNoControl) {
			t.Errorf("C172: Set(%s) %v, want ErrNoControl", s, err)
		}
	}
	c.Use(For(Aircraft{Title: "Airbus A320 Neo Asobo"}))
	for _, s := range []string{Jetway, Stairs, Baggage, Catering, PowerSupply, FuelTruck, Pushback} {
		if !c.Can(s) {
			t.Errorf("A320: Can(%s) false", s)
		}
	}
}
