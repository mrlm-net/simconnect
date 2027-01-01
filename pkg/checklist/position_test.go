//go:build windows

package checklist

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/mrlm-net/simconnect/pkg/systems"
)

// TestPositionValidate: a position with on, or without an action, is
// refused at load; a position alone, and an item without one, load.
func TestPositionValidate(t *testing.T) {
	bad := []string{
		`{"challenge": "TCAS", "action": "tcas", "position": "tara", "on": true}`,
		`{"challenge": "TCAS", "position": "tara"}`,
	}
	for _, it := range bad {
		if _, err := ReadSet(strings.NewReader(`{"name": "x", "lists": [{"name": "l", "items": [` + it + `]}]}`)); err == nil {
			t.Errorf("%s loaded", it)
		}
	}
	s, err := ReadSet(strings.NewReader(`{"name": "x", "lists": [{"name": "l", "items": [
		{"challenge": "TCAS", "action": "tcas", "position": "tara"},
		{"challenge": "SEAT BELTS", "action": "seatbelts", "on": false}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if it := s.Lists[0].Items[0]; it.Position != "tara" || it.On != nil {
		t.Errorf("TCAS %+v", it)
	}
}

// TestPositionValidateFor: a position the profile's control lacks is an
// ErrNoPosition naming the ones it has; a control the profile lacks is
// not checked.
func TestPositionValidateFor(t *testing.T) {
	fbw := systems.For(systems.Aircraft{Title: "Airbus A320neo FlyByWire", Package: "flybywire-aircraft-a320-neo", ATCType: "A20N"})
	s := Set{Name: "x", Lists: []List{{Name: "l", Items: []Item{{Challenge: "AUTOBRAKE", Action: systems.Autobrake, Position: "off"}}}}}
	err := s.ValidateFor(fbw)
	if !errors.Is(err, systems.ErrNoPosition) || !strings.Contains(err.Error(), "lo med max") || !strings.Contains(err.Error(), "AUTOBRAKE") {
		t.Errorf("autobrake off: %v", err)
	}
	s.Lists[0].Items[0].Position = "max"
	if err := s.ValidateFor(fbw); err != nil {
		t.Error(err)
	}
	stock := systems.For(systems.Aircraft{Title: "Airbus A320neo Asobo", ATCType: "A20N"})
	s.Lists[0].Items[0].Position = "off"
	if err := s.ValidateFor(stock); err != nil {
		t.Errorf("stock A320 (no autobrake control): %v", err)
	}
}

// fakeControls records what Do asks of it, and refuses a position its
// control lacks as Controls does.
type fakeControls struct {
	named map[string][]string
	did   []string
}

func (f *fakeControls) Set(name string, on bool, now systems.State) error {
	f.did = append(f.did, fmt.Sprintf("set %s %v", name, on))
	return nil
}

func (f *fakeControls) SetNamed(name, position string, now ...systems.State) error {
	if !slices.Contains(f.named[name], position) {
		return fmt.Errorf("%w: %s %q", systems.ErrNoPosition, name, position)
	}
	f.did = append(f.did, "named "+name+" "+position)
	return nil
}

// TestRunnerDoPosition: the runner puts a named position through
// SetNamed, an on/off item through Set as before, refuses a verify-only
// item, and passes an unknown position's ErrNoPosition back.
func TestRunnerDoPosition(t *testing.T) {
	off := false
	l := List{Name: "l", Items: []Item{
		{Challenge: "TCAS", Action: systems.TCAS, Position: "tara"},
		{Challenge: "SEAT BELTS", Action: systems.Seatbelts, On: &off},
		{Challenge: "BRIEFING"},
		{Challenge: "ENG MODE SEL", Action: systems.EngMode, Position: "ignition"},
	}}
	f := &fakeControls{named: map[string][]string{systems.TCAS: {"standby", "ta", "tara"}, systems.EngMode: {"norm", "start"}}}
	r := Run(l)
	var errs []error
	for !r.Done() {
		errs = append(errs, r.Do(f, systems.State{}))
		r.Next(systems.State{})
	}
	if want := []string{"named tcas tara", "set seatbelts false"}; !slices.Equal(f.did, want) {
		t.Errorf("did %q, want %q", f.did, want)
	}
	if errs[0] != nil || errs[1] != nil || !errors.Is(errs[2], ErrVerifyOnly) || !errors.Is(errs[3], systems.ErrNoPosition) {
		t.Errorf("errors %v", errs)
	}
	if err := (Item{Challenge: "GEAR", Action: systems.GearDown}).Do(f, systems.State{}); !errors.Is(err, ErrVerifyOnly) {
		t.Errorf("gear: %v", err)
	}
}

// TestActionAllowedAPU: the APU's actions are a checklist's, the
// autopilot's ("ap…") still are not.
func TestActionAllowedAPU(t *testing.T) {
	for _, a := range []string{systems.APUBleed, systems.APUMaster, systems.APUStart} {
		s := Set{Name: "x", Lists: []List{{Name: "l", Items: []Item{{Challenge: "APU", Action: a}}}}}
		if err := s.Validate(); err != nil {
			t.Errorf("%s refused: %v", a, err)
		}
	}
	for _, a := range []string{systems.APMaster, systems.APHeadingHold, systems.APApproach} {
		if actionAllowed(a) {
			t.Errorf("%s allowed", a)
		}
	}
}

// TestAsRequired: an as-required item loads only with an action and no
// on or position; Do asks for a position, DoAt sets the one given with
// Do's checks; ValidateFor wants positions on its control.
func TestAsRequired(t *testing.T) {
	for _, it := range []string{
		`{"challenge": "AUTOBRAKE", "asRequired": true}`,
		`{"challenge": "AUTOBRAKE", "action": "autobrake", "asRequired": true, "position": "lo"}`,
		`{"challenge": "AUTOBRAKE", "action": "autobrake", "asRequired": true, "on": true}`,
	} {
		if _, err := ReadSet(strings.NewReader(`{"name": "x", "lists": [{"name": "l", "items": [` + it + `]}]}`)); err == nil {
			t.Errorf("%s loaded", it)
		}
	}
	s, err := ReadSet(strings.NewReader(`{"name": "x", "lists": [{"name": "l", "items": [
		{"challenge": "AUTOBRAKE", "action": "autobrake", "asRequired": true}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	it := s.Lists[0].Items[0]
	f := &fakeControls{named: map[string][]string{systems.Autobrake: {"lo", "med", "max"}}}
	if err := it.Do(f, systems.State{}); !errors.Is(err, ErrNeedPosition) {
		t.Errorf("Do: %v", err)
	}
	r := Run(s.Lists[0])
	if err := r.DoAt(f, systems.State{}, "med"); err != nil {
		t.Errorf("DoAt med: %v", err)
	}
	if err := it.DoAt(f, systems.State{}, "off"); !errors.Is(err, systems.ErrNoPosition) {
		t.Errorf("DoAt off: %v", err)
	}
	if err := it.DoAt(f, systems.State{}, ""); !errors.Is(err, ErrNeedPosition) {
		t.Errorf("DoAt empty: %v", err)
	}
	if err := (Item{Challenge: "GEAR", Action: systems.GearDown}).DoAt(f, systems.State{}, "down"); !errors.Is(err, ErrVerifyOnly) {
		t.Errorf("DoAt gear: %v", err)
	}
	if want := []string{"named autobrake med"}; !slices.Equal(f.did, want) {
		t.Errorf("did %q, want %q", f.did, want)
	}
	fbw := systems.For(systems.Aircraft{Title: "Airbus A320neo FlyByWire", Package: "flybywire-aircraft-a320-neo", ATCType: "A20N"})
	if err := s.ValidateFor(fbw); err != nil {
		t.Errorf("autobrake on FBW: %v", err)
	}
	onOff := Set{Name: "x", Lists: []List{{Name: "l", Items: []Item{{Challenge: "APU BLEED", Action: systems.APUBleed, AsRequired: true}}}}}
	if err := onOff.ValidateFor(fbw); !errors.Is(err, systems.ErrNoPosition) {
		t.Errorf("as-required APU bleed (no positions): %v", err)
	}
}

// TestA320PositionsForProfiles: the A320 family's sets, the family's
// (FlyByWire's) and the Fenix's, validate against their profiles: TCAS
// set to TA/RA by position, the engine mode and autobrake as required
// (positions to choose from), the APU bleed on.
func TestA320PositionsForProfiles(t *testing.T) {
	for _, a := range []systems.Aircraft{
		{Title: "Airbus A320neo FlyByWire", Package: "flybywire-aircraft-a320-neo", ATCType: "A20N"},
		{Title: "FenixA320 IAE", Package: "fnx-aircraft-320"},
	} {
		s, ok := For(a)
		if !ok {
			t.Fatalf("%s: no set", a.Title)
		}
		p := systems.For(a)
		if err := s.ValidateFor(p); err != nil {
			t.Errorf("%s (%s): %v", a.Title, p.Name, err)
		}
		c := systems.NewControls(nil, 0)
		c.Use(p)
		for _, w := range []struct {
			list, challenge, role, action, position string
			asRequired                              bool
		}{
			{"before-takeoff", "TCAS", PM, systems.TCAS, "tara", false},
			{"before-takeoff", "ENG MODE SEL", PF, systems.EngMode, "", true},
			{"approach", "ENG MODE SEL", PF, systems.EngMode, "", true},
			{"landing", "AUTOBRAKE", PF, systems.Autobrake, "", true},
			{"parking", "APU BLEED", PF, systems.APUBleed, "", false},
		} {
			l, _ := s.List(w.list)
			i := slices.IndexFunc(l.Items, func(it Item) bool { return it.Challenge == w.challenge })
			if i < 0 {
				t.Errorf("%s: no %s %s", a.Title, w.list, w.challenge)
				continue
			}
			it := l.Items[i]
			if it.Role != w.role || it.Action != w.action || it.Position != w.position || it.AsRequired != w.asRequired || it.On != nil {
				t.Errorf("%s: %s %s %+v", a.Title, w.list, w.challenge, it)
			}
			if !c.Can(w.action) {
				t.Errorf("%s: no %s control", a.Title, w.action)
			}
			if w.position != "" && !slices.Contains(c.Positions(w.action), w.position) {
				t.Errorf("%s: %s positions %v", a.Title, w.action, c.Positions(w.action))
			}
			if w.asRequired && len(c.Positions(w.action)) < 2 {
				t.Errorf("%s: %s as required with positions %v", a.Title, w.action, c.Positions(w.action))
			}
		}
	}
}
