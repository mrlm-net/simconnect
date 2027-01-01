//go:build windows

package systems

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/insim"
	"github.com/mrlm-net/simconnect/pkg/types"
)

// The add-on API's simvar wrapper is what Reader and Controls take.
var _ InSim = insim.SimVars{}

// fakeBridge plays the in-sim bridge: the C172's links read with BUS
// LOOKUP INDEX (BUS CONNECTION ON:n is the link from the looked-up bus to
// bus n), other vars from a map; err fails every run.
type fakeBridge struct {
	mu     sync.Mutex
	err    error
	lookup float64
	links  map[[2]int]bool
	vars   map[string]float64
	runs   [][]insim.Step
}

func newBridge() *fakeBridge {
	return &fakeBridge{links: map[[2]int]bool{}, vars: map[string]float64{}}
}

func (f *fakeBridge) Run(_ context.Context, steps []insim.Step) ([]float64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runs = append(f.runs, slices.Clone(steps))
	if f.err != nil {
		return nil, f.err
	}
	var out []float64
	for _, s := range steps {
		name := strings.TrimPrefix(s.Var, "A:")
		switch s.Op {
		case insim.OpSet:
			if name == "BUS LOOKUP INDEX" {
				f.lookup = s.Value
			} else {
				f.vars[name] = s.Value
			}
		case insim.OpGet:
			var n int
			if _, err := fmt.Sscanf(name, "BUS CONNECTION ON:%d", &n); err == nil {
				v := 0.0
				if f.links[[2]int{int(f.lookup), n}] {
					v = 1
				}
				out = append(out, v)
			} else {
				out = append(out, f.vars[name])
			}
		}
	}
	return out, nil
}

func (f *fakeBridge) link(bus int) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.links[[2]int{1, bus}]
}

// linkClient sends the C172's bus link toggles into a fakeBridge: each
// ELECTRICAL_BUS_TO_BUS_CONNECTION_TOGGLE n, 1 flips the link from bus 1
// to n, except the first lost ones.
type linkClient struct {
	ex1Client
	b    *fakeBridge
	lost int
}

func (l *linkClient) TransmitClientEventEx1(obj uint32, id uint32, g uint32, fl types.SIMCONNECT_EVENT_FLAG, d [5]uint32) error {
	_ = l.ex1Client.TransmitClientEventEx1(obj, id, g, fl, d)
	if l.mapped[id] != "ELECTRICAL_BUS_TO_BUS_CONNECTION_TOGGLE" {
		return nil
	}
	if l.lost > 0 {
		l.lost--
		return nil
	}
	l.b.mu.Lock()
	k := [2]int{int(d[1]), int(d[0])}
	l.b.links[k] = !l.b.links[k]
	l.b.mu.Unlock()
	return nil
}

func newLinkControls(t *testing.T) (*Controls, *linkClient, *fakeBridge) {
	t.Helper()
	b := newBridge()
	f := &linkClient{ex1Client: ex1Client{fakeControlClient: fakeControlClient{mapped: map[uint32]string{}, defs: map[uint32]string{}}}, b: b}
	c := NewControls(f, 0)
	c.Use(For(c172))
	c.SetInSim(b)
	c.exactGap = time.Millisecond
	return c, f, b
}

// TestC172InSimEntries: the C172's avionics bus links are declared as
// data: BUS LOOKUP INDEX 1, 150 ms, BUS CONNECTION ON:6 (and :7), in that
// order; their actions exact. The default has none.
func TestC172InSimEntries(t *testing.T) {
	p := For(c172)
	for bus, k := range map[int]string{6: AvionicsBus1, 7: AvionicsBus2} {
		want := []insim.Step{
			{Op: insim.OpSet, Var: "A:BUS LOOKUP INDEX", Unit: "number", Value: 1},
			{Op: insim.OpWait, Ms: 150},
			{Op: insim.OpGet, Var: fmt.Sprintf("BUS CONNECTION ON:%d", bus), Unit: "bool"},
		}
		if got := p.Values[k].InSim; !slices.Equal(got, want) {
			t.Errorf("%s: inSim %+v", k, got)
		}
		if !p.Actions[k].Exact {
			t.Errorf("%s: not exact", k)
		}
	}
	for k, v := range Default().Values {
		if len(v.InSim) > 0 {
			t.Errorf("default %s reads in the sim", k)
		}
	}
}

// TestReaderInSim: with the bridge, a value with InSim reads the sim's
// answer (the link), not its SimConnect reading (the bus volts); without
// it, or once the answer is stale, the SimConnect reading again.
func TestReaderInSim(t *testing.T) {
	f := &fakeReaderClient{}
	r := NewReader(f, 10, 11)
	p := For(c172)
	r.Use(p)
	if err := r.Request(types.SIMCONNECT_PERIOD_SECOND); err != nil {
		t.Fatal(err)
	}
	msg := func() State {
		vals := make([]float64, len(r.vars))
		for i, v := range r.vars {
			if strings.HasPrefix(v.name, "ELECTRICAL BUS VOLTAGE") {
				vals[i] = 28 // every bus powered
			}
		}
		s, ok := r.Handle(data(11, 10, vals...))
		if !ok {
			t.Fatal("not read")
		}
		return s
	}
	if s := msg(); s.Values[AvionicsBus1] != 1 || s.Values[AvionicsBus2] != 1 {
		t.Fatalf("no bridge: %v %v", s.Values[AvionicsBus1], s.Values[AvionicsBus2])
	}
	if err := r.RefreshInSim(context.Background()); err != nil {
		t.Fatalf("no bridge: %v", err)
	}
	b := newBridge()
	b.links[[2]int{1, 7}] = true // bus 6's link off, bus 7's on
	r.SetInSim(b)
	if err := r.RefreshInSim(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s := msg(); s.Values[AvionicsBus1] != 0 || s.Values[AvionicsBus2] != 1 {
		t.Fatalf("bridge: %v %v", s.Values[AvionicsBus1], s.Values[AvionicsBus2])
	}
	if len(b.runs) != 2 || b.runs[0][0].Var != "A:BUS LOOKUP INDEX" {
		t.Fatalf("runs %+v", b.runs)
	}
	r.mu.Lock()
	for k, x := range r.inSimAt {
		x.at = time.Now().Add(-InSimFresh - time.Second)
		r.inSimAt[k] = x
	}
	r.mu.Unlock()
	if s := msg(); s.Values[AvionicsBus1] != 1 {
		t.Fatalf("stale in-sim value still used: %v", s.Values[AvionicsBus1])
	}
	// Not installed: nothing stored, the error said, the first value only.
	nb := newBridge()
	nb.err = insim.ErrNotInstalled
	r.SetInSim(nb)
	if err := r.RefreshInSim(context.Background()); !errors.Is(err, insim.ErrNotInstalled) || len(nb.runs) != 1 {
		t.Fatalf("not installed: %v, %d runs", err, len(nb.runs))
	}
	if s := msg(); s.Values[AvionicsBus1] != 1 {
		t.Fatalf("not installed: %v", s.Values[AvionicsBus1])
	}
	// A refresh for the profile before Use is dropped.
	r.SetInSim(b)
	r.Use(p)
	if len(r.freshInSim()) != 0 {
		t.Fatal("in-sim values kept across Use")
	}
}

// TestInSimOnlyValue: a value read only in the sim is left out of the
// state without the bridge, read with it.
func TestInSimOnlyValue(t *testing.T) {
	v := Value{InSim: []insim.Step{{Op: insim.OpGet, Var: "L:ONLY"}}}
	p := Profile{Name: "p", Values: map[string]Value{Battery: {Vars: []string{"B"}}, "only": v}}
	if _, ok := resolveState(p, nil).Values["only"]; ok {
		t.Fatal("read without the bridge")
	}
	if s := resolveStateWith(p, nil, map[string]float64{"only": 4}); s.Values["only"] != 4 {
		t.Fatalf("with the bridge: %v", s.Values["only"])
	}
}

// TestExactSet: an exact control is read in the sim, toggled while wrong
// and read again: not at all when right, again after a lost toggle, at
// most ExactTries times, then ErrNotExact.
func TestExactSet(t *testing.T) {
	c, f, b := newLinkControls(t)
	// The SimConnect state says "off" but the link is on: nothing sent.
	b.links[[2]int{1, 6}] = true
	if err := c.Set(AvionicsBus1, true, State{Values: map[string]float64{AvionicsBus1: 0}}); err != nil || len(f.ex) != 0 {
		t.Fatalf("right already: %v, sent %v", err, f.ex)
	}
	// Off, the first toggle lost: toggled twice, right at the end.
	b.links[[2]int{1, 7}] = false
	f.lost = 1
	if err := c.Set(AvionicsBus2, true, State{Values: map[string]float64{AvionicsBus2: 1}}); err != nil {
		t.Fatal(err)
	}
	if len(f.ex) != 2 || !b.link(7) {
		t.Fatalf("lost toggle: sent %v, link %v", f.ex, b.link(7))
	}
	if f.ex[0] != "ELECTRICAL_BUS_TO_BUS_CONNECTION_TOGGLE 7 1 0 0 0" {
		t.Fatalf("sent %v", f.ex)
	}
	// Every toggle lost: three tries, then ErrNotExact.
	f.ex, f.lost = nil, 99
	if err := c.Set(AvionicsBus1, false, State{}); !errors.Is(err, ErrNotExact) || len(f.ex) != ExactTries {
		t.Fatalf("stuck: %v, sent %v", err, f.ex)
	}
	// The run order per read: setup, wait, read.
	for _, run := range b.runs {
		if len(run) != 3 || run[0].Op != insim.OpSet || run[1].Op != insim.OpWait || run[2].Op != insim.OpGet {
			t.Fatalf("run %+v", run)
		}
	}
}

// TestExactWithoutBridge: without the package, or with no bridge, an
// exact control works as before: toggled by the state given.
func TestExactWithoutBridge(t *testing.T) {
	c, f, b := newLinkControls(t)
	b.err = insim.ErrNotInstalled
	if err := c.Set(AvionicsBus1, true, State{Values: map[string]float64{AvionicsBus1: 0}}); err != nil || len(f.ex) != 1 {
		t.Fatalf("not installed: %v, sent %v", err, f.ex)
	}
	if err := c.Set(AvionicsBus1, true, State{Values: map[string]float64{AvionicsBus1: 1}}); err != nil || len(f.ex) != 1 {
		t.Fatalf("not installed, right already: %v, sent %v", err, f.ex)
	}
	c.SetInSim(nil)
	if err := c.Set(AvionicsBus1, false, State{Values: map[string]float64{AvionicsBus1: 1}}); err != nil || len(f.ex) != 2 {
		t.Fatalf("no bridge: %v, sent %v", err, f.ex)
	}
	// A timeout is an error, not a blind toggle.
	c.SetInSim(b)
	b.err = insim.ErrTimeout
	if err := c.Set(AvionicsBus1, true, State{}); !errors.Is(err, insim.ErrTimeout) || len(f.ex) != 2 {
		t.Fatalf("timeout: %v, sent %v", err, f.ex)
	}
}

// TestInSimAction: an L:var switch written in the sim, its arg step
// taking the value wanted (Set, SetValue scaled, Press); without the
// bridge its SimConnect way, or insim.ErrNotInstalled when it has none.
func TestInSimAction(t *testing.T) {
	on, off, scale := 2.0, 1.0, 10.0
	p := Profile{Name: "lvar", Values: map[string]Value{"sw": {Vars: []string{"L:SW"}}}, Actions: map[string]Action{
		"sw":   {Set: "L:SW", On: &on, Off: &off, InSim: []insim.Step{{Op: insim.OpSet, Var: "L:SW", Arg: true}, {Op: insim.OpSet, Var: "L:SW_GUARD", Value: 1}}},
		"knob": {InSim: []insim.Step{{Op: insim.OpSet, Var: "L:KNOB", Arg: true}}, Scale: &scale},
	}}
	f := &fakeControlClient{mapped: map[uint32]string{}, defs: map[uint32]string{}}
	c := NewControls(f, 0)
	c.Use(p)
	b := newBridge()
	c.SetInSim(b)
	if err := c.Set("sw", true, State{}); err != nil || b.vars["L:SW"] != 2 || b.vars["L:SW_GUARD"] != 1 {
		t.Fatalf("set on: %v %v", err, b.vars)
	}
	if err := c.Set("sw", false, State{}); err != nil || b.vars["L:SW"] != 1 {
		t.Fatalf("set off: %v %v", err, b.vars)
	}
	if err := c.SetValue("knob", 3, State{}); err != nil || b.vars["L:KNOB"] != 30 {
		t.Fatalf("set value: %v %v", err, b.vars)
	}
	if err := c.Press("sw", State{}); err != nil || b.vars["L:SW"] != 2 {
		t.Fatalf("press: %v %v", err, b.vars)
	}
	if len(f.set) != 0 {
		t.Fatalf("written over SimConnect too: %v", f.set)
	}
	b.err = insim.ErrNotInstalled
	if err := c.Set("sw", true, State{}); err != nil || len(f.set) != 1 || f.set[0] != 2 {
		t.Fatalf("not installed: %v, set %v", err, f.set)
	}
	if err := c.SetValue("knob", 3, State{}); !errors.Is(err, insim.ErrNotInstalled) {
		t.Fatalf("in-sim only, not installed: %v", err)
	}
	c.SetInSim(nil)
	if err := c.SetValue("knob", 3, State{}); !errors.Is(err, insim.ErrNotInstalled) {
		t.Fatalf("in-sim only, no bridge: %v", err)
	}
}

// TestReadProfileInSim: in-sim entries are checked when a profile is
// read: a value must get something, steps must be valid, arg only on an
// action's set steps; a value read only in the sim is accepted.
func TestReadProfileInSim(t *testing.T) {
	for _, bad := range []string{
		`{"name":"x","values":{"a":{"inSim":[{"op":"set","var":"L:A"}]}}}`,
		`{"name":"x","values":{"a":{"inSim":[{"op":"poke","var":"L:A"}]}}}`,
		`{"name":"x","values":{"a":{"inSim":[{"op":"get"}]}}}`,
		`{"name":"x","values":{"a":{"inSim":[{"op":"get","var":"L:A","arg":true}]}}}`,
		`{"name":"x","values":{},"actions":{"a":{"inSim":[{"op":"get","var":"L:A","arg":true}]}}}`,
		`{"name":"x","values":{},"actions":{"a":{"inSim":[{"op":"wait","ms":-1}]}}}`,
	} {
		if _, err := ReadProfile(strings.NewReader(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	p, err := ReadProfile(strings.NewReader(`{"name":"x","values":{"a":{"inSim":[{"op":"get","var":"L:A"}]}},"actions":{"a":{"exact":true,"set":"L:A","inSim":[{"op":"set","var":"L:A","arg":true}]}}}`))
	if err != nil || len(p.Values["a"].InSim) != 1 || !p.Actions["a"].Exact {
		t.Fatalf("%v %+v", err, p)
	}
}
