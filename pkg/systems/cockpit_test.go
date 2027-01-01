//go:build windows

package systems

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/mrlm-net/simconnect/pkg/types"
)

// cockpitClient is a fakeControlClient recording key events as "EVENT data",
// the data as a signed number.
type cockpitClient struct {
	fakeControlClient
	events []string
}

func (f *cockpitClient) TransmitClientEvent(_ uint32, id uint32, data uint32, _ uint32, _ types.SIMCONNECT_EVENT_FLAG) error {
	f.events = append(f.events, fmt.Sprintf("%s %d", f.mapped[id], int32(data)))
	return nil
}

func (f *cockpitClient) TransmitClientEventEx1(_ uint32, id uint32, _ uint32, _ types.SIMCONNECT_EVENT_FLAG, d [5]uint32) error {
	f.events = append(f.events, fmt.Sprintf("%s %d %d %d %d %d", f.mapped[id], d[0], d[1], d[2], d[3], d[4]))
	return nil
}

func newCockpitClient() *cockpitClient {
	return &cockpitClient{fakeControlClient: fakeControlClient{mapped: map[uint32]string{}, defs: map[uint32]string{}}}
}

// TestC172PanelActions: the C172's values that were read only can be
// operated (Can): the battery (MASTER_BATTERY_ON/OFF), the avionics bus
// links (ELECTRICAL_BUS_TO_BUS_CONNECTION_TOGGLE 6, 1 and 7, 1, toggled
// only when the bus' power differs), the fuel pump (FUELSYSTEM_PUMP_ON/OFF
// 1), the fuel selector (FUEL_SELECTOR_SET), the mixture (MIXTURE_SET
// 0…16383) and the transponder (TRANSPONDER STATE:1 written, ALT 4).
func TestC172PanelActions(t *testing.T) {
	f := newCockpitClient()
	c := NewControls(f, 0)
	c.Use(For(c172))
	for _, n := range []string{Battery, AvionicsBus1, AvionicsBus2, FuelPump, FuelSelector, Mixture, XPDRState,
		Magnetos, Alternator, StandbyBattery, PitotHeat, ElevatorTrim, ElevatorTrimUp, ElevatorTrimDown, ElevatorTrimTakeoff, Throttle, Baro,
		APHeadingSel, APAltitudeSel, APVSSel, APSpeedSel} {
		if !c.Can(n) {
			t.Errorf("C172: Can(%s) false", n)
		}
	}
	dark := State{Values: map[string]float64{}}
	lit := State{Values: map[string]float64{AvionicsBus1: 1, AvionicsBus2: 1}}
	steps := []func() error{
		func() error { return c.Set(Battery, true, dark) },
		func() error { return c.Set(Battery, false, dark) },
		func() error { return c.Set(AvionicsBus1, true, dark) },
		func() error { return c.Set(AvionicsBus2, true, dark) },
		func() error { return c.Set(AvionicsBus1, true, lit) }, // powered already: nothing sent
		func() error { return c.Set(AvionicsBus2, false, lit) },
		func() error { return c.Set(FuelPump, true, dark) },
		func() error { return c.Set(FuelPump, false, dark) },
		func() error { return c.SetValue(FuelSelector, 3, dark) },
		func() error { return c.SetValue(Mixture, 100, dark) },
		func() error { return c.SetValue(Mixture, 0, dark) },
	}
	for i, s := range steps {
		if err := s(); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
	}
	want := []string{"MASTER_BATTERY_ON 1", "MASTER_BATTERY_OFF 0",
		"ELECTRICAL_BUS_TO_BUS_CONNECTION_TOGGLE 6 1 0 0 0", "ELECTRICAL_BUS_TO_BUS_CONNECTION_TOGGLE 7 1 0 0 0",
		"ELECTRICAL_BUS_TO_BUS_CONNECTION_TOGGLE 7 1 0 0 0",
		"FUELSYSTEM_PUMP_ON 1", "FUELSYSTEM_PUMP_OFF 1", "FUEL_SELECTOR_SET 3", "MIXTURE_SET 16383", "MIXTURE_SET 0"}
	if !slices.Equal(f.events, want) {
		t.Errorf("sent %q\nwant %q", f.events, want)
	}
	if err := c.Set(XPDRState, true, dark); err != nil {
		t.Fatal(err)
	}
	if err := c.Set(XPDRState, false, dark); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.setVar, []string{"TRANSPONDER STATE:1", "TRANSPONDER STATE:1"}) || !slices.Equal(f.set, []float64{4, 1}) {
		t.Errorf("transponder: %q %v, want TRANSPONDER STATE:1 4 then 1", f.setVar, f.set)
	}
}

// TestCockpitDefault: the generic cockpit controls on any aircraft by the
// standard key events: alternator, pitot heat, elevator trim (set, up,
// down) and the altimeter setting; no magnetos, standby battery or
// take-off trim, and none of their values read, in the default.
func TestCockpitDefault(t *testing.T) {
	f := newCockpitClient()
	c := NewControls(f, 0)
	c.Use(For(Aircraft{Title: "Asobo A320neo", ATCType: "A320"}))
	off := State{Values: map[string]float64{}}
	steps := []func() error{
		func() error { return c.Set(Alternator, true, off) },
		func() error { return c.Set(Alternator, false, off) },
		func() error { return c.Set(PitotHeat, true, off) },
		func() error { return c.Set(PitotHeat, false, off) },
		func() error { return c.SetValue(ElevatorTrim, 50, off) },
		func() error { return c.SetValue(ElevatorTrim, -100, off) },
		func() error { return c.Press(ElevatorTrimUp, off) },
		func() error { return c.Press(ElevatorTrimDown, off) },
		func() error { return c.SetValue(Baro, 1013.25, off) },
	}
	for i, s := range steps {
		if err := s(); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
	}
	want := []string{"ALTERNATOR_ON 1", "ALTERNATOR_OFF 0", "PITOT_HEAT_ON 1", "PITOT_HEAT_OFF 0",
		"ELEVATOR_TRIM_SET 8192", "ELEVATOR_TRIM_SET -16383", "ELEV_TRIM_UP 1", "ELEV_TRIM_DN 1", "KOHLSMAN_SET 16212"}
	if !slices.Equal(f.events, want) {
		t.Errorf("sent %q\nwant %q", f.events, want)
	}
	for _, n := range []string{Magnetos, StandbyBattery, ElevatorTrimTakeoff} {
		if c.Can(n) {
			t.Errorf("default: Can(%s)", n)
		}
	}
	d := Default()
	for _, n := range []string{Magnetos, Alternator, StandbyBattery, PitotHeat, ElevatorTrim, Throttle, Baro} {
		if _, ok := d.Values[n]; ok {
			t.Errorf("default reads %s", n)
		}
	}
}

// TestCockpitC172: the C172's magneto switch by position (off, right,
// left, both, start; on both, off off; none beyond start), its standby
// battery toggled as battery 2 only when it differs, the take-off trim,
// the throttle and the autopilot's heading bug, altitude, vertical speed
// and speed.
func TestCockpitC172(t *testing.T) {
	f := newCockpitClient()
	c := NewControls(f, 0)
	c.Use(For(c172))
	off := State{Values: map[string]float64{}}
	for v := MagnetoOff; v <= MagnetoStart; v++ {
		if err := c.SetValue(Magnetos, float64(v), off); err != nil {
			t.Fatal(err)
		}
	}
	steps := []func() error{
		func() error { return c.Set(Magnetos, true, off) },
		func() error { return c.Set(Magnetos, false, off) },
		func() error { return c.Press(Magnetos, off) },
		func() error { return c.Set(StandbyBattery, true, off) },
		func() error { // on already: nothing sent
			return c.Set(StandbyBattery, true, State{Values: map[string]float64{StandbyBattery: 1}})
		},
		func() error { return c.Press(ElevatorTrimTakeoff, off) },
		func() error { return c.SetValue(Throttle, 100, off) },
		func() error { return c.SetValue(APHeadingSel, 270, off) },
		func() error { return c.SetValue(APAltitudeSel, 4500, off) },
		func() error { return c.SetValue(APVSSel, -500, off) },
		func() error { return c.SetValue(APSpeedSel, 90, off) },
	}
	for i, s := range steps {
		if err := s(); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
	}
	want := []string{"MAGNETO1_OFF 1", "MAGNETO1_RIGHT 1", "MAGNETO1_LEFT 1", "MAGNETO1_BOTH 1", "MAGNETO1_START 1",
		"MAGNETO1_BOTH 1", "MAGNETO1_OFF 1", "MAGNETO1_BOTH 1", "TOGGLE_MASTER_BATTERY 2", "ELEVATOR_TRIM_SET 0",
		"AXIS_THROTTLE_SET 16383", "HEADING_BUG_SET 270", "AP_ALT_VAR_SET_ENGLISH 4500", "AP_VS_VAR_SET_ENGLISH -500", "AP_SPD_VAR_SET 90"}
	if !slices.Equal(f.events, want) {
		t.Errorf("sent %q\nwant %q", f.events, want)
	}
	for _, v := range []float64{5, -1} {
		if err := c.SetValue(Magnetos, v, off); !errors.Is(err, ErrNoPosition) {
			t.Errorf("magnetos %v: %v, want ErrNoPosition", v, err)
		}
	}
}

// TestCockpitC172Values: the C172 reads the magneto switch as 0–3 (right
// 1, left 2), the alternator, standby battery, pitot heat, elevator trim,
// throttle and altimeter setting in State.Values; the autopilot's selected
// values come from the default.
func TestCockpitC172Values(t *testing.T) {
	p := For(c172)
	for _, m := range []struct{ right, left, want float64 }{{0, 0, 0}, {1, 0, 1}, {0, 1, 2}, {1, 1, 3}} {
		s := resolveState(p, map[varUnit]float64{{"RECIP ENG RIGHT MAGNETO:1", "bool"}: m.right, {"RECIP ENG LEFT MAGNETO:1", "bool"}: m.left})
		if s.Values[Magnetos] != m.want {
			t.Errorf("magnetos right %v left %v: %v, want %v", m.right, m.left, s.Values[Magnetos], m.want)
		}
	}
	s := resolveState(p, map[varUnit]float64{
		{"GENERAL ENG MASTER ALTERNATOR:1", "bool"}: 1, {"ELECTRICAL MASTER BATTERY:2", "bool"}: 1, {"PITOT HEAT", "bool"}: 1,
		{"ELEVATOR TRIM PCT", "percent"}: -12.5, {"GENERAL ENG THROTTLE LEVER POSITION:1", "percent"}: 80,
		{"KOHLSMAN SETTING MB:1", "millibars"}: 1009, {"AUTOPILOT HEADING LOCK DIR", "degrees"}: 270,
		{"AUTOPILOT ALTITUDE LOCK VAR", "feet"}: 4500, {"AUTOPILOT VERTICAL HOLD VAR", "feet per minute"}: -500,
		{"AUTOPILOT AIRSPEED HOLD VAR", "knots"}: 90,
	})
	for k, want := range map[string]float64{Alternator: 1, StandbyBattery: 1, PitotHeat: 1, ElevatorTrim: -12.5, Throttle: 80, Baro: 1009,
		APHeadingSel: 270, APAltitudeSel: 4500, APVSSel: -500, APSpeedSel: 90} {
		if got, ok := s.Values[k]; !ok || got != want {
			t.Errorf("%s: %v (%v), want %v", k, got, ok, want)
		}
	}
}

// TestThrottleAxisRange: the throttle axis events run −16383 (idle) to
// +16383 (full), measured live on the stock C172 (0 sent put the lever at
// 50 %): 0 % sends −16383, 50 % 0, 100 % +16383, for all engines and per
// engine, and a value beyond 0…100 is clamped.
func TestThrottleAxisRange(t *testing.T) {
	for _, a := range []Aircraft{c172, {Title: "Asobo A320neo", ATCType: "A320"}} {
		f := newCockpitClient()
		c := NewControls(f, 0)
		c.Use(For(a))
		var none State
		for _, v := range []float64{0, 50, 100, 150, -20} {
			if err := c.SetValue(Throttle, v, none); err != nil {
				t.Fatal(err)
			}
		}
		if err := c.SetValue(ThrottleN(1), 0, none); err != nil {
			t.Fatal(err)
		}
		want := []string{"AXIS_THROTTLE_SET -16383", "AXIS_THROTTLE_SET 0", "AXIS_THROTTLE_SET 16383",
			"AXIS_THROTTLE_SET 16383", "AXIS_THROTTLE_SET -16383", "AXIS_THROTTLE1_SET -16383"}
		if !slices.Equal(f.events, want) {
			t.Errorf("%s: sent %q\nwant %q", a.Title, f.events, want)
		}
	}
}
