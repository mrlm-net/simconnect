//go:build windows

package systems

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/insim"
	"github.com/mrlm-net/simconnect/pkg/insim/insimtest"
)

var (
	fenix  = Aircraft{Title: "FenixA320 IAE", Package: "fnx-aircraft-320"}
	a32nx  = Aircraft{Title: "Airbus A320neo FlyByWire", Package: "flybywire-aircraft-a320-neo", ATCType: "A20N"}
	a380x  = Aircraft{Title: "FlyByWire A380X", Package: "flybywire-aircraft-a380-842"}
	stockB = Aircraft{Title: "Airbus A320neo", ATCType: "A320"}
)

// writes are the variable writes of f as "VAR value".
func writes(f *fakeControlClient) []string {
	out := make([]string, len(f.set))
	for i := range f.set {
		out[i] = fmt.Sprintf("%s %v", f.setVar[i], f.set[i])
	}
	return out
}

// TestAirbusProfilesMatch: the FlyByWire A32NX takes its own profile on
// the A320 family's base, the A380X its own; the Fenix and a stock A320
// keep theirs.
func TestAirbusProfilesMatch(t *testing.T) {
	for a, want := range map[Aircraft]string{fenix: "Fenix A320 family", a32nx: "FlyByWire A32NX", a380x: "FlyByWire A380X",
		{Title: "Airbus A380X FlyByWire"}: "FlyByWire A380X", stockB: "A320 family"} {
		if got := For(a).Name; got != want {
			t.Errorf("%s: profile %q, want %q", a.Title, got, want)
		}
	}
	if fam := For(a32nx).ChecklistFamily; fam != "A320 family" {
		t.Errorf("A32NX checklist family %q: not on the base", fam)
	}
}

// TestAirbusKeepsExisting: names operated before keep their actions (the
// autopilot, gear, flaps, pitot heat, the base's external power); the new
// controls exist only where a model gives them.
func TestAirbusKeepsExisting(t *testing.T) {
	def, base := Default(), For(stockB)
	for _, a := range []Aircraft{fenix, a32nx} {
		p := For(a)
		for _, k := range []string{APMaster, FD, ATHR, APLoc, APApproach, APSpeedManaged, GearDown, FlapsUp, FlapsDown, SpoilersArmed, PitotHeat, LightLanding} {
			if a == fenix && k == LightLanding {
				continue // the Fenix's own, from before
			}
			if !sameAction(p.Actions[k], def.Actions[k]) {
				t.Errorf("%s: %s changed to %+v", p.Name, k, p.Actions[k])
			}
		}
	}
	if !sameAction(For(a32nx).Actions[ExtPower], base.Actions[ExtPower]) {
		t.Errorf("A32NX external power changed: %+v", For(a32nx).Actions[ExtPower])
	}
	f := newCockpitClient()
	c := NewControls(f, 0)
	c.Use(base)
	for _, k := range []string{ADIRS, EngMode, Autobrake, ECAMPage, FCUAP1, FCUKnob(KnobSpeed, KnobPush)} {
		if c.Can(k) || c.Positions(k) != nil {
			t.Errorf("stock A320: %s operable", k)
		}
	}
}

// TestFenixNamedPositions: the Fenix's knobs by name: every IR to NAV,
// the engine mode to START, the autobrake's and the ECAM keys' buttons
// pressed; numbers still set through SetValue; names it lacks refused.
func TestFenixNamedPositions(t *testing.T) {
	f := newCockpitClient()
	c := NewControls(f, 0)
	c.Use(For(fenix))
	if got := c.Positions(ADIRS); !slices.Equal(got, []string{"off", "nav"}) {
		t.Errorf("adirs positions %q", got)
	}
	if got := c.Positions(Autobrake); !slices.Equal(got, []string{"lo", "med", "max"}) {
		t.Errorf("autobrake positions %q", got)
	}
	if got := c.Positions(LightNose); !slices.Equal(got, []string{"off", "taxi", "takeoff"}) {
		t.Errorf("nose light positions %q", got)
	}
	steps := []func() error{
		func() error { return c.SetNamed(ADIRS, "nav") },
		func() error { return c.SetNamed(EngMode, "start") },
		func() error { return c.SetNamed(Autobrake, "med") },
		func() error { return c.SetNamed(ECAMPage, "hyd") },
		func() error { return c.SetNamed(TCAS, "tara") },
		func() error { return c.SetValue(ADIRS, 0, State{}) },
	}
	for i, s := range steps {
		if err := s(); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
	}
	want := []string{"L:S_OH_NAV_IR1_MODE 1", "L:S_OH_NAV_IR2_MODE 1", "L:S_OH_NAV_IR3_MODE 1", "L:S_ENG_MODE 2",
		"L:S_MIP_AUTOBRAKE_MED 1", "L:S_MIP_AUTOBRAKE_MED 0", "L:S_ECAM_HYD 1", "L:S_ECAM_HYD 0", "L:S_XPDR_MODE 2",
		"L:S_OH_NAV_IR1_MODE 0", "L:S_OH_NAV_IR2_MODE 0", "L:S_OH_NAV_IR3_MODE 0"}
	if got := writes(&f.fakeControlClient); !slices.Equal(got, want) {
		t.Errorf("wrote %q\nwant %q", got, want)
	}
	if len(f.events) != 0 {
		t.Errorf("events sent %q", f.events)
	}
	if err := c.SetNamed(ADIRS, "att"); !errors.Is(err, ErrNoPosition) || !strings.Contains(err.Error(), "off nav") {
		t.Errorf("adirs att: %v", err)
	}
	if err := c.SetNamed(ECAMPage, "eng"); !errors.Is(err, ErrNoPosition) {
		t.Errorf("Fenix ECAM eng (counted, not mapped): %v", err)
	}
	if err := c.SetNamed("noSuch", "on"); !errors.Is(err, ErrNoControl) {
		t.Errorf("no control: %v", err)
	}
	if c.Positions(Battery) != nil || c.Positions("noSuch") != nil {
		t.Error("positions of a control without names")
	}
}

// TestFenixFCUKeys: the knobs pushed (−1) and pulled (+1), each released
// to 0; turned a click up and down from their count; the AP 1 button
// counted from its count, and only when its lamp differs for Set.
func TestFenixFCUKeys(t *testing.T) {
	f := newCockpitClient()
	c := NewControls(f, 0)
	c.Use(For(fenix))
	now := State{Values: map[string]float64{
		FCUKnob(KnobSpeed, KnobDec) + "Encoder": 10, FCUKnob(KnobBaro, KnobInc) + "Encoder": 3, FCUAP1 + "Counter": 4,
	}}
	for _, k := range []string{FCUKnob(KnobSpeed, KnobPush), FCUKnob(KnobHeading, KnobPull), FCUKnob(KnobSpeed, KnobDec),
		FCUKnob(KnobBaro, KnobInc), FCUKnob(KnobBaro, KnobPull), FCUAP1} {
		if err := c.Press(k, now); err != nil {
			t.Fatalf("%s: %v", k, err)
		}
	}
	lit := State{Values: map[string]float64{FCUAP1: 1, FCUAP1 + "Counter": 6}}
	if err := c.Set(FCUAP1, true, lit); err != nil { // engaged already: nothing
		t.Fatal(err)
	}
	if err := c.Set(FCUAP1, false, lit); err != nil {
		t.Fatal(err)
	}
	want := []string{"L:S_FCU_SPEED -1", "L:S_FCU_SPEED 0", "L:S_FCU_HEADING 1", "L:S_FCU_HEADING 0", "L:E_FCU_SPEED 9",
		"L:E_FCU_EFIS1_BARO 4", "L:S_FCU_EFIS1_BARO_STD 1", "L:S_FCU_EFIS1_BARO_STD 0", "L:S_FCU_AP1 5", "L:S_FCU_AP1 6",
		"L:S_FCU_AP1 7", "L:S_FCU_AP1 8"}
	if got := writes(&f.fakeControlClient); !slices.Equal(got, want) {
		t.Errorf("wrote %q\nwant %q", got, want)
	}
	if p := For(fenix); p.Values[FCUKnob(KnobSpeed, KnobDec)+"Encoder"].Vars[0] != "L:E_FCU_SPEED" || p.Values[FCUAP1+"Counter"].Vars[0] != "L:S_FCU_AP1" {
		t.Error("encoder or counter not read")
	}
}

// TestA32NXControls: the A32NX's custom events and L:vars: the engine
// mode on both engines' events, an engine master closed, the autobrake's
// button, the ECAM's page number, the FCU's keys.
func TestA32NXControls(t *testing.T) {
	f := newCockpitClient()
	c := NewControls(f, 0)
	c.Use(For(a32nx))
	steps := []func() error{
		func() error { return c.SetNamed(EngMode, "start") },
		func() error { return c.Set(EngMode, false, State{}) },
		func() error { return c.Set(EngMaster(2), false, State{}) },
		func() error { return c.SetNamed(Autobrake, "max") },
		func() error { return c.Press(FCUKnob(KnobSpeed, KnobPull), State{}) },
		func() error { return c.Press(FCUKnob(KnobBaro, KnobDec), State{}) },
		func() error { return c.Press(FCUAP1, State{}) },
		func() error { return c.Set(FCUAP2, true, State{Values: map[string]float64{FCUAP2: 1}}) }, // lit: nothing
		func() error { return c.SetNamed(ECAMPage, "hyd") },
		func() error { return c.SetNamed(EmerExit, "off") },
		func() error { return c.SetNamed(LightNose, "takeoff") },
	}
	for i, s := range steps {
		if err := s(); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
	}
	want := []string{"TURBINE_IGNITION_SWITCH_SET1 2", "TURBINE_IGNITION_SWITCH_SET2 2", "TURBINE_IGNITION_SWITCH_SET1 1",
		"TURBINE_IGNITION_SWITCH_SET2 1", "FUELSYSTEM_VALVE_CLOSE 2", "A32NX.AUTOBRAKE_BUTTON_MAX 1", "A32NX.FCU_SPD_PULL 1",
		"A32NX.FCU_EFIS_L_BARO_DEC 1", "A32NX.FCU_AP_1_PUSH 1"}
	if !slices.Equal(f.events, want) {
		t.Errorf("sent %q\nwant %q", f.events, want)
	}
	wantW := []string{"L:A32NX_ECAM_SD_CURRENT_PAGE_INDEX 4", "L:XMLVAR_SWITCH_OVHD_INTLT_EMEREXIT_POSITION 2", "L:LIGHTING_LANDING_1 0"}
	if got := writes(&f.fakeControlClient); !slices.Equal(got, wantW) {
		t.Errorf("wrote %q\nwant %q", got, wantW)
	}
}

// TestA380XControls: the A380X's own page numbers, four engines' events,
// its autobrake modes.
func TestA380XControls(t *testing.T) {
	f := newCockpitClient()
	c := NewControls(f, 0)
	c.Use(For(a380x))
	if got := c.Positions(Autobrake); !slices.Equal(got, []string{"off", "btv", "lo", "hi"}) {
		t.Errorf("autobrake positions %q", got)
	}
	if got := c.Positions(ECAMPage); !slices.Equal(got, []string{"eng", "apu", "bleed", "door", "elec", "fuel", "wheel", "hyd"}) {
		t.Errorf("ecam positions %q", got)
	}
	steps := []func() error{
		func() error { return c.SetNamed(ECAMPage, "hyd") },
		func() error { return c.SetNamed(Autobrake, "hi") },
		func() error { return c.Set(AntiIceEng, true, State{}) },
		func() error { return c.Set(EngMaster(4), true, State{}) },
		func() error { return c.Press(FCUALT, State{}) },
	}
	for i, s := range steps {
		if err := s(); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
	}
	want := []string{"ANTI_ICE_SET_ENG1 1", "ANTI_ICE_SET_ENG2 1", "ANTI_ICE_SET_ENG3 1", "ANTI_ICE_SET_ENG4 1",
		"FUELSYSTEM_VALVE_OPEN 4", "A32NX.FCU_ALT_PUSH 1"}
	if !slices.Equal(f.events, want) {
		t.Errorf("sent %q\nwant %q", f.events, want)
	}
	wantW := []string{"L:A32NX_ECAM_SD_CURRENT_PAGE_INDEX 10", "L:A32NX_AUTOBRAKES_SELECTED_MODE 5"}
	if got := writes(&f.fakeControlClient); !slices.Equal(got, wantW) {
		t.Errorf("wrote %q\nwant %q", got, wantW)
	}
	if c.Can(TCAS) || c.Can(FCUEXPED) {
		t.Error("A380X: TCAS or EXPED operable")
	}
}

// TestNamedChecked: ReadProfile refuses a named position a switch of
// positions does not have.
func TestNamedChecked(t *testing.T) {
	bad := `{"name": "x", "values": {}, "actions": {"sw": {"positions": ["", "EV_A"], "named": {"a": 1, "b": 2}}}}`
	if _, err := ReadProfile(strings.NewReader(bad)); err == nil || !strings.Contains(err.Error(), `"b"`) {
		t.Errorf("bad named position: %v", err)
	}
	ok := `{"name": "x", "values": {}, "actions": {"sw": {"positions": ["", "EV_A"], "named": {"a": 1}}}}`
	if _, err := ReadProfile(strings.NewReader(ok)); err != nil {
		t.Error(err)
	}
}

// TestControlIDsSet: past ControlIDs, ErrNoIDs; SetIDs gives more.
func TestControlIDsSet(t *testing.T) {
	for _, n := range []uint32{0, 100} {
		f := newCockpitClient()
		c := NewControls(f, 0)
		c.SetIDs(n)
		acts := map[string]Action{}
		for i := 0; i < 80; i++ {
			acts[fmt.Sprint("k", i)] = Action{Event: fmt.Sprint("EV_", i)}
		}
		c.Use(Profile{Actions: acts})
		var err error
		for i := 0; i < 80 && err == nil; i++ {
			err = c.Press(fmt.Sprint("k", i), State{})
		}
		if n == 0 && !errors.Is(err, ErrNoIDs) || n == 100 && err != nil {
			t.Errorf("SetIDs(%d): %v after %d events", n, err, len(f.events))
		}
	}
}

// simvarLog is a "simvar" handler recording the set steps as "VAR value".
type simvarLog struct {
	mu   sync.Mutex
	sets []string
}

func (s *simvarLog) handle(req json.RawMessage) (any, error) {
	var q struct{ Steps []insim.Step }
	if err := json.Unmarshal(req, &q); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, st := range q.Steps {
		if st.Op == insim.OpSet {
			s.sets = append(s.sets, fmt.Sprintf("%s %v", st.Var, st.Value))
		}
	}
	return map[string]any{"values": []float64{}}, nil
}

// TestSetNamedInSim: a named position of an in-sim action is written in
// the sim (the script played by insimtest): the position's value as the
// arg; without the package, the action's own way.
func TestSetNamedInSim(t *testing.T) {
	const ev = 0x7C40
	s := insimtest.New()
	ic := insim.New(s, ev, insim.Options{Timeout: 300 * time.Millisecond, Resend: 60 * time.Millisecond, Backoff: time.Hour})
	s.Attach(ic, ev)
	log := &simvarLog{}
	s.Register(insim.SimVarHandler, insim.SimVarVersion, log.handle)
	if err := ic.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	f := newCockpitClient()
	c := NewControls(f, 0)
	c.Use(Profile{Actions: map[string]Action{
		ADIRS: {Set: "L:MY_IR_KNOB", Named: map[string]float64{"off": 0, "nav": 1, "att": 2},
			InSim: []insim.Step{{Op: insim.OpSet, Var: "L:MY_IR_KNOB", Arg: true}}},
	}})
	c.SetInSim(insim.NewSimVars(ic))
	if err := c.SetNamed(ADIRS, "att"); err != nil {
		t.Fatal(err)
	}
	log.mu.Lock()
	got := slices.Clone(log.sets)
	log.mu.Unlock()
	if !slices.Equal(got, []string{"L:MY_IR_KNOB 2"}) || len(f.set) != 0 {
		t.Errorf("in the sim %q, over SimConnect %v", got, f.set)
	}
	s.SetInstalled(false)
	ic.Reset(nil) // heard before: a silent script would be a timeout, not "not installed"
	if err := c.SetNamed(ADIRS, "nav"); err != nil {
		t.Fatal(err)
	}
	if got := writes(&f.fakeControlClient); !slices.Equal(got, []string{"L:MY_IR_KNOB 1"}) {
		t.Errorf("without the package wrote %q", got)
	}
}
