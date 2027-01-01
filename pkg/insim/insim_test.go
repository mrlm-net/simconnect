//go:build windows

package insim_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/insim"
	"github.com/mrlm-net/simconnect/pkg/insim/insimtest"
)

const testEvent = 0x7C00

// c172 is a "simvar" handler over the C172's buses: BUS CONNECTION ON:n is
// the link from the bus BUS LOOKUP INDEX names to bus n; other vars from a
// map. ops logs the steps run.
type c172 struct {
	mu     sync.Mutex
	lookup float64
	links  map[[2]int]bool
	vars   map[string]float64
	ops    []string
}

func newC172() *c172 { return &c172{links: map[[2]int]bool{}, vars: map[string]float64{}} }

func (f *c172) handle(req json.RawMessage) (any, error) {
	var q struct{ Steps []insim.Step }
	if err := json.Unmarshal(req, &q); err != nil {
		return nil, err
	}
	var values []float64
	for i, s := range q.Steps {
		name := strings.TrimPrefix(s.Var, "A:")
		f.mu.Lock()
		f.ops = append(f.ops, strings.TrimSpace(s.Op+" "+s.Var))
		f.mu.Unlock()
		switch s.Op {
		case insim.OpWait:
			time.Sleep(time.Duration(s.Ms) * time.Millisecond)
		case insim.OpSet:
			f.mu.Lock()
			if name == "BUS LOOKUP INDEX" {
				f.lookup = s.Value
			} else {
				f.vars[name] = s.Value
			}
			f.mu.Unlock()
		case insim.OpGet:
			f.mu.Lock()
			var n int
			v, ok := 0.0, true
			if _, err := fmt.Sscanf(name, "BUS CONNECTION ON:%d", &n); err == nil {
				if f.links[[2]int{int(f.lookup), n}] {
					v = 1
				}
			} else {
				v, ok = f.vars[name]
			}
			f.mu.Unlock()
			if !ok {
				return nil, fmt.Errorf("step %d: no var %s", i+1, s.Var)
			}
			values = append(values, v)
		}
	}
	return map[string]any{"values": values}, nil
}

func (f *c172) opsNow() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.ops...)
}

func fast() insim.Options {
	return insim.Options{Timeout: 300 * time.Millisecond, Resend: 60 * time.Millisecond, Backoff: time.Hour}
}

func newTest(t *testing.T) (*insim.Client, *insimtest.Script, *c172) {
	t.Helper()
	s := insimtest.New()
	c := insim.New(s, testEvent, fast())
	s.Attach(c, testEvent)
	f := newC172()
	s.Register(insim.SimVarHandler, insim.SimVarVersion, f.handle)
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return c, s, f
}

var link6 = []insim.Step{
	{Op: insim.OpSet, Var: "A:BUS LOOKUP INDEX", Unit: "number", Value: 1},
	{Op: insim.OpWait, Ms: 20},
	{Op: insim.OpGet, Var: "BUS CONNECTION ON:6", Unit: "bool"},
}

// TestStart: the answers' event is subscribed under the client's ID.
func TestStart(t *testing.T) {
	_, s, _ := newTest(t)
	if got := s.Subscribed(); len(got) != 1 || got[0] != fmt.Sprintf("%d %s", testEvent, insim.AnswerEvent) {
		t.Fatalf("subscribed %v", got)
	}
}

// TestCallGeneric: a handler's req and res go through as JSON; the
// handlers are learnt by ping when no hello was heard.
func TestCallGeneric(t *testing.T) {
	c, s, _ := newTest(t)
	s.Register("echo", 3, func(req json.RawMessage) (any, error) {
		var q struct{ Say string }
		_ = json.Unmarshal(req, &q)
		return map[string]string{"said": strings.ToUpper(q.Say)}, nil
	})
	if c.Handlers() != nil || c.Has("echo") {
		t.Fatal("handlers known before hello or ping")
	}
	var res struct{ Said string }
	if err := c.Call(context.Background(), "echo", map[string]string{"say": "hi"}, &res); err != nil || res.Said != "HI" {
		t.Fatalf("%v %+v", err, res)
	}
	if err := c.Need(context.Background(), "echo", 3); err != nil {
		t.Fatal(err)
	}
	h := c.Handlers()
	if h["echo"] != 3 || h[insim.SimVarHandler] != insim.SimVarVersion || h[insim.Ping] != 1 || !c.Has("echo") {
		t.Fatalf("handlers %v", h)
	}
	if !c.Present() || c.Version() != insim.ProtocolVersion {
		t.Fatalf("present %v, version %d", c.Present(), c.Version())
	}
}

// TestUnknownHandler: a handler the package lacks is "update the
// package": from the script's answer, then at once from the handlers
// known, without sending.
func TestUnknownHandler(t *testing.T) {
	c, s, _ := newTest(t)
	if err := c.Call(context.Background(), "radar", nil, nil); !errors.Is(err, insim.ErrUpdatePackage) {
		t.Fatalf("unknown handler: %v", err)
	}
	if err := c.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	n := len(s.Heard())
	t0 := time.Now()
	if err := c.Call(context.Background(), "radar", nil, nil); !errors.Is(err, insim.ErrUpdatePackage) || time.Since(t0) > 50*time.Millisecond {
		t.Fatalf("known missing: %v in %v", err, time.Since(t0))
	}
	if len(s.Heard()) != n {
		t.Fatal("asked a handler known missing")
	}
}

// TestOldPackage: an older handler, a package without the handler, an
// older core: ErrUpdatePackage, quickly, nothing run.
func TestOldPackage(t *testing.T) {
	c, s, f := newTest(t)
	s.Register(insim.SimVarHandler, insim.SimVarVersion-1, f.handle)
	s.Hello()
	waitFor(t, func() bool { return c.Handlers()[insim.SimVarHandler] == insim.SimVarVersion-1 })
	sv := insim.NewSimVars(c)
	if _, err := sv.Run(context.Background(), link6); !errors.Is(err, insim.ErrUpdatePackage) || !strings.Contains(err.Error(), "version") {
		t.Fatalf("old handler: %v", err)
	}
	s.Unregister(insim.SimVarHandler)
	s.Hello()
	waitFor(t, func() bool { return !c.Has(insim.SimVarHandler) })
	if _, err := sv.Run(context.Background(), link6); !errors.Is(err, insim.ErrUpdatePackage) {
		t.Fatalf("no handler: %v", err)
	}
	s.Register(insim.SimVarHandler, insim.SimVarVersion, f.handle)
	s.SetVersion(insim.ProtocolVersion - 1)
	s.Hello()
	waitFor(t, func() bool { return c.Version() == insim.ProtocolVersion-1 })
	if _, err := sv.Run(context.Background(), link6); !errors.Is(err, insim.ErrUpdatePackage) {
		t.Fatalf("old core: %v", err)
	}
	if len(f.opsNow()) != 0 {
		t.Fatalf("ran %v", f.opsNow())
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("not in time")
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// TestSimVarSetupOrder: the setup var set, the wait, then the read, in
// that order; the read sees the bus the setup chose.
func TestSimVarSetupOrder(t *testing.T) {
	c, _, f := newTest(t)
	f.links[[2]int{1, 6}] = true
	sv := insim.NewSimVars(c)
	v, err := sv.Run(context.Background(), link6)
	if err != nil || len(v) != 1 || v[0] != 1 {
		t.Fatalf("link 6 from bus 1: %v %v", v, err)
	}
	want := []string{"set A:BUS LOOKUP INDEX", "wait", "get BUS CONNECTION ON:6"}
	if got := f.opsNow(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("ops %q, want %q", got, want)
	}
	f.mu.Lock()
	f.lookup = 0
	f.mu.Unlock()
	if v, err := sv.Get(context.Background(), "BUS CONNECTION ON:6", "bool"); err != nil || v != 0 {
		t.Fatalf("no setup: %v %v", v, err)
	}
	if err := sv.Set(context.Background(), "L:SW", "", 2); err != nil || f.vars["L:SW"] != 2 {
		t.Fatalf("set: %v %v", err, f.vars)
	}
}

// TestAskIDs: each ask has its own id; concurrent asks get their own
// answers; an answer nobody waits for is dropped.
func TestAskIDs(t *testing.T) {
	c, s, f := newTest(t)
	f.links[[2]int{1, 6}] = true
	sv := insim.NewSimVars(c)
	if err := c.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	got := make([]float64, 8)
	errs := make([]error, 8)
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, err := sv.Run(context.Background(), []insim.Step{
				{Op: insim.OpSet, Var: "A:BUS LOOKUP INDEX", Value: 1},
				{Op: insim.OpGet, Var: fmt.Sprintf("BUS CONNECTION ON:%d", 6+i%2), Unit: "bool"},
			})
			errs[i] = err
			if len(v) == 1 {
				got[i] = v[0]
			}
		}()
	}
	wg.Wait()
	for i := range 8 {
		want := 1.0
		if i%2 == 1 {
			want = 0
		}
		if errs[i] != nil || got[i] != want {
			t.Errorf("ask %d: %v %v, want %v", i, got[i], errs[i], want)
		}
	}
	ids := map[string]bool{}
	for _, id := range s.Heard() {
		ids[id] = true
	}
	if len(ids) != 9 {
		t.Fatalf("ids %v: want 9 distinct (a ping and 8 asks)", s.Heard())
	}
	if !c.HandleData(testEvent, `{"id":"999","ok":true,"res":{}}`) {
		t.Fatal("the client's event")
	}
	if c.HandleData(testEvent+1, `{"id":"1","ok":true}`) {
		t.Fatal("another event taken")
	}
}

// TestLostAnswerResent: the first answer is lost; the ask goes again with
// the same id, the steps run once, the answer is repeated.
func TestLostAnswerResent(t *testing.T) {
	c, s, f := newTest(t)
	f.vars["L:SWITCH"] = 2
	if err := c.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	n := len(s.Heard())
	s.DropAnswers(1)
	v, err := insim.NewSimVars(c).Get(context.Background(), "L:SWITCH", "number")
	if err != nil || v != 2 {
		t.Fatalf("%v %v", v, err)
	}
	ids := s.Heard()[n:]
	if len(ids) < 2 || ids[0] != ids[1] {
		t.Fatalf("resent as %v: the same id twice", ids)
	}
	if len(f.opsNow()) != 1 {
		t.Fatalf("ops %v: run once", f.opsNow())
	}
}

// TestDeafListenerRelisten: the first listener hears nothing; after the
// script's re-listen the resent ask is heard and answered.
func TestDeafListenerRelisten(t *testing.T) {
	c, s, f := newTest(t)
	f.vars["L:SWITCH"] = 1
	s.SetDeaf(true)
	go func() {
		time.Sleep(130 * time.Millisecond)
		s.Listen()
	}()
	if v, err := insim.NewSimVars(c).Get(context.Background(), "L:SWITCH", ""); err != nil || v != 1 {
		t.Fatalf("%v %v", v, err)
	}
}

// TestNotInstalled: with no script an ask ends at its timeout with
// ErrNotInstalled, the next fails at once (still sent); a late script's
// hello makes the client present again.
func TestNotInstalled(t *testing.T) {
	c, s, f := newTest(t)
	s.SetInstalled(false)
	sv := insim.NewSimVars(c)
	t0 := time.Now()
	if _, err := sv.Get(context.Background(), "L:X", ""); !errors.Is(err, insim.ErrNotInstalled) {
		t.Fatalf("err %v", err)
	}
	if d := time.Since(t0); d < 250*time.Millisecond || d > 2*time.Second {
		t.Fatalf("took %v: the timeout", d)
	}
	t0 = time.Now()
	if err := c.Call(context.Background(), "anything", nil, nil); !errors.Is(err, insim.ErrNotInstalled) || time.Since(t0) > 100*time.Millisecond {
		t.Fatalf("backed off: %v in %v", err, time.Since(t0))
	}
	if c.Present() {
		t.Fatal("present without a word from it")
	}
	s.SetInstalled(true)
	f.mu.Lock()
	f.vars["L:X"] = 3
	f.mu.Unlock()
	s.Hello()
	waitFor(t, c.Present)
	if v, err := sv.Get(context.Background(), "L:X", ""); err != nil || v != 3 {
		t.Fatalf("after hello: %v %v", v, err)
	}
	c.Reset(nil)
	if c.Present() || c.Handlers() != nil {
		t.Fatal("present or handlers after Reset")
	}
}

// TestTimeoutAfterHeard: a script heard before that stops answering is a
// timeout, not "not installed".
func TestTimeoutAfterHeard(t *testing.T) {
	c, s, _ := newTest(t)
	if err := c.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	s.SetInstalled(false)
	if _, err := insim.NewSimVars(c).Get(context.Background(), "L:X", ""); !errors.Is(err, insim.ErrTimeout) {
		t.Fatalf("err %v", err)
	}
}

// TestFailedStep: the handler's error comes back with its step.
func TestFailedStep(t *testing.T) {
	c, _, _ := newTest(t)
	_, err := insim.NewSimVars(c).Run(context.Background(), []insim.Step{{Op: insim.OpWait, Ms: 1}, {Op: insim.OpGet, Var: "L:NONE"}})
	if !errors.Is(err, insim.ErrFailed) || !strings.Contains(err.Error(), "step 2") {
		t.Fatalf("err %v", err)
	}
}

// TestInvalidNotSent: a step that cannot run is refused before sending.
func TestInvalidNotSent(t *testing.T) {
	c, s, _ := newTest(t)
	for _, st := range []insim.Step{{Op: "poke", Var: "X"}, {Op: insim.OpGet}, {Op: insim.OpWait, Ms: insim.MaxWaitMs + 1}} {
		if _, err := insim.NewSimVars(c).Run(context.Background(), []insim.Step{st}); err == nil {
			t.Errorf("%+v accepted", st)
		}
	}
	if len(s.Heard()) != 0 {
		t.Fatalf("sent %v", s.Heard())
	}
}

// TestContextEnds: a cancelled context ends the wait at once.
func TestContextEnds(t *testing.T) {
	s := insimtest.New()
	defer s.Close()
	s.SetInstalled(false)
	c := insim.New(s, testEvent, insim.Options{Timeout: time.Hour})
	s.Attach(c, testEvent)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := c.Call(ctx, "x", nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err %v", err)
	}
}
