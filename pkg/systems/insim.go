//go:build windows
// +build windows

package systems

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/mrlm-net/simconnect/pkg/insim"
)

// InSim is the in-sim bridge as a profile's InSim entries use it
// (insim.NewSimVars(client), the in-sim add-on API's "simvar" handler):
// steps run in the sim's JS, each get's value in order.
type InSim interface {
	Run(ctx context.Context, steps []insim.Step) ([]float64, error)
}

// InSimFresh is how long a value read in the sim stands in for its
// SimConnect reading: older, the value reads Vars again (the bridge gone).
const InSimFresh = 10 * time.Second

type inSimRead struct {
	v  float64
	at time.Time
}

// SetInSim gives the Reader the in-sim bridge (nil: none). Values with
// InSim entries are then read through it by RefreshInSim.
func (r *Reader) SetInSim(b InSim) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.bridge, r.inSimAt = b, nil
}

// RefreshInSim reads every value of the profile that has InSim entries
// through the bridge, one ask each; the next Handle's state takes them in
// place of their SimConnect readings. Call it off the message loop (the
// bridge's answers come through it), e.g. every second. With no bridge,
// or no such value, it does nothing; insim.ErrNotInstalled ends it at
// the first value; another error is returned after the rest are read.
func (r *Reader) RefreshInSim(ctx context.Context) error {
	r.mu.Lock()
	b, p, gen := r.bridge, r.profile, r.gen
	r.mu.Unlock()
	if b == nil {
		return nil
	}
	var names []string
	for k, v := range p.Values {
		if len(v.InSim) > 0 && !IsInstrument(k) {
			names = append(names, k)
		}
	}
	slices.Sort(names)
	var first error
	for _, k := range names {
		v := p.Values[k]
		vals, err := b.Run(ctx, v.InSim)
		if err != nil {
			if errors.Is(err, insim.ErrNotInstalled) || ctx.Err() != nil {
				return err
			}
			if first == nil {
				first = fmt.Errorf("systems: in-sim %s: %w", k, err)
			}
			continue
		}
		r.mu.Lock()
		if r.gen == gen && r.bridge == b {
			if r.inSimAt == nil {
				r.inSimAt = map[string]inSimRead{}
			}
			r.inSimAt[k] = inSimRead{v.combine(vals), time.Now()}
		}
		r.mu.Unlock()
	}
	return first
}

// freshInSim are the values read in the sim within InSimFresh; r.mu held.
func (r *Reader) freshInSim() map[string]float64 {
	if len(r.inSimAt) == 0 {
		return nil
	}
	out := map[string]float64{}
	for k, x := range r.inSimAt {
		if time.Since(x.at) <= InSimFresh {
			out[k] = x.v
		}
	}
	return out
}

// ExactTries is how many times an exact control (Action.Exact) is
// operated at most while it reads wrong; ExactGap the wait after each
// before it is read again.
const (
	ExactTries = 3
	ExactGap   = 700 * time.Millisecond
)

// ErrNotExact: an exact control still reads wrong in the sim after
// ExactTries.
var ErrNotExact = errors.New("systems: control still wrong in the sim")

// SetInSim gives Controls the in-sim bridge (nil: none): exact controls
// (Action.Exact) and in-sim actions (Action.InSim) use it.
func (c *Controls) SetInSim(b InSim) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.bridge = b
}

// inSimOf is the bridge and value name's in-sim reading, for an exact
// control; ok false when Set works as before.
func (c *Controls) inSimOf(name string, a Action) (InSim, Value, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.values[name]
	if !a.Exact || c.bridge == nil || !ok || len(v.InSim) == 0 {
		return nil, Value{}, false
	}
	return c.bridge, v, true
}

// exact sets exact control name to on: read in the sim, operated while
// wrong, read again. done false: the bridge is not installed, Set works as
// before.
func (c *Controls) exact(b InSim, name string, a Action, v Value, on bool) (done bool, err error) {
	ctx := context.Background()
	right := func() (bool, error) {
		vals, err := b.Run(ctx, v.InSim)
		if err != nil {
			return false, err
		}
		return (v.combine(vals) != 0) == on, nil
	}
	ok, err := right()
	if errors.Is(err, insim.ErrNotInstalled) {
		return false, nil
	}
	if err != nil {
		return true, fmt.Errorf("systems: reading %s in the sim: %w", name, err)
	}
	// The state given the action is the wrong one: a toggle is sent.
	wrong := 0.0
	if !on {
		wrong = 1
	}
	for i := 0; !ok && i < ExactTries; i++ {
		if err := c.set(name, a, on, State{Values: map[string]float64{name: wrong}}); err != nil {
			return true, err
		}
		c.mu.Lock()
		gap := c.exactGap
		c.mu.Unlock()
		time.Sleep(gap)
		if ok, err = right(); err != nil {
			return true, fmt.Errorf("systems: reading %s in the sim: %w", name, err)
		}
	}
	if !ok {
		return true, fmt.Errorf("%w: %s after %d tries", ErrNotExact, name, ExactTries)
	}
	return true, nil
}

// inSimWrite operates action a through the bridge with arg as the value
// of its arg steps. done false: no bridge, or it is not installed and the
// action has another way.
func (c *Controls) inSimWrite(a Action, arg float64) (done bool, err error) {
	c.mu.Lock()
	b := c.bridge
	c.mu.Unlock()
	if len(a.InSim) == 0 {
		return false, nil
	}
	other := a.Press != "" || a.Set != "" || a.Event != "" || a.EFB != "" || a.Counter != "" || len(a.Positions) > 0 || a.Encoder != ""
	if b == nil {
		if other {
			return false, nil
		}
		return true, insim.ErrNotInstalled
	}
	steps := make([]insim.Step, len(a.InSim))
	for i, s := range a.InSim {
		if s.Arg {
			s.Value = arg
		}
		steps[i] = s
	}
	_, err = b.Run(context.Background(), steps)
	if errors.Is(err, insim.ErrNotInstalled) && other {
		return false, nil
	}
	return true, err
}
