//go:build windows
// +build windows

package insim

import (
	"context"
	"fmt"
	"time"
)

// SimVarHandler is the handler reading and writing simulator variables in
// the sim's JS; SimVarVersion the version SimVars needs.
const (
	SimVarHandler = "simvar"
	SimVarVersion = 1
)

// The step operations.
const (
	OpGet  = "get"  // read Var in Unit: its value goes into the answer's values
	OpSet  = "set"  // write Value to Var in Unit (a K: var sends the key event)
	OpWait = "wait" // wait Ms milliseconds
)

// Step is one step of a simvar ask. Var is as the sim's JS takes it:
// "A:BUS LOOKUP INDEX", "BUS CONNECTION ON:6", "L:A32NX_ELEC_BAT_1",
// "B:ELECTRICAL_Battery_1", "K:TOGGLE_MASTER_BATTERY". Unit is "number"
// when empty.
type Step struct {
	Op    string  `json:"op"`
	Var   string  `json:"var,omitempty"`
	Unit  string  `json:"unit,omitempty"`
	Value float64 `json:"value,omitempty"`
	Ms    int     `json:"ms,omitempty"`
	// Arg: in a profile (pkg/systems), this set step writes the value
	// the control is given instead of Value. The script never sees it.
	Arg bool `json:"arg,omitempty"`
}

// MaxWaitMs is the longest wait step.
const MaxWaitMs = 10000

// Validate reports a step that cannot run.
func (s Step) Validate() error {
	switch s.Op {
	case OpGet, OpSet:
		if s.Var == "" {
			return fmt.Errorf("insim: %s step without a var", s.Op)
		}
	case OpWait:
		if s.Ms < 0 || s.Ms > MaxWaitMs {
			return fmt.Errorf("insim: wait %d ms (0–%d)", s.Ms, MaxWaitMs)
		}
	default:
		return fmt.Errorf("insim: step op %q (get, set, wait)", s.Op)
	}
	return nil
}

// Validate reports the first step of steps that cannot run.
func Validate(steps []Step) error {
	for i, s := range steps {
		if err := s.Validate(); err != nil {
			return fmt.Errorf("step %d: %w", i+1, err)
		}
	}
	return nil
}

// SimVars is the typed wrapper of handler "simvar" (pkg/systems' InSim).
type SimVars struct{ c *Client }

// NewSimVars returns the simvar wrapper on c.
func NewSimVars(c *Client) SimVars { return SimVars{c} }

// Run runs steps in the sim, in order, and returns each get's value in
// order.
func (s SimVars) Run(ctx context.Context, steps []Step) ([]float64, error) {
	if len(steps) == 0 {
		return nil, nil
	}
	if err := Validate(steps); err != nil {
		return nil, err
	}
	if err := s.c.Need(ctx, SimVarHandler, SimVarVersion); err != nil {
		return nil, err
	}
	var waited time.Duration
	out := make([]Step, len(steps))
	for i, st := range steps {
		st.Arg = false
		out[i] = st
		if st.Op == OpWait {
			waited += time.Duration(st.Ms) * time.Millisecond
		}
	}
	var res struct {
		Values []float64 `json:"values"`
	}
	if err := s.c.CallExtra(ctx, SimVarHandler, struct {
		Steps []Step `json:"steps"`
	}{out}, &res, waited); err != nil {
		return nil, err
	}
	return res.Values, nil
}

// Get reads one variable.
func (s SimVars) Get(ctx context.Context, name, unit string) (float64, error) {
	v, err := s.Run(ctx, []Step{{Op: OpGet, Var: name, Unit: unit}})
	if err != nil {
		return 0, err
	}
	if len(v) != 1 {
		return 0, fmt.Errorf("%w: %d values for one get", ErrFailed, len(v))
	}
	return v[0], nil
}

// Set writes one variable.
func (s SimVars) Set(ctx context.Context, name, unit string, value float64) error {
	_, err := s.Run(ctx, []Step{{Op: OpSet, Var: name, Unit: unit, Value: value}})
	return err
}
