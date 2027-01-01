//go:build windows
// +build windows

package systems

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/mrlm-net/simconnect/pkg/types"
)

// ControlClient is what Controls needs of a connection: key events, and
// variables set on the user aircraft.
type ControlClient interface {
	MapClientEventToSimEvent(eventID uint32, eventName string) error
	TransmitClientEvent(objectID uint32, eventID uint32, data uint32, groupID uint32, flags types.SIMCONNECT_EVENT_FLAG) error
	AddToDataDefinition(definitionID uint32, datumName string, unitsName string, datumType types.SIMCONNECT_DATATYPE, epsilon float32, datumID uint32) error
	SetDataOnSimObject(definitionID uint32, objectID uint32, flags types.SIMCONNECT_DATA_SET_FLAG, arrayCount uint32, cbUnitSize uint32, data unsafe.Pointer) error
}

// ErrNoControl: the aircraft's profile gives no way to operate it (a model
// without chocks, say): the app leaves the button out (Controls.Can).
var ErrNoControl = errors.New("systems: no such control for this aircraft")

// DefaultControlBase is the first client event ID and data definition ID
// Controls uses (a block of 64 from there, apart from pkg/avionics' 0x7A00).
const DefaultControlBase uint32 = 0x7B00

// Controls operates the user aircraft's ground controls by name — Door(n),
// Chocks, GPU, ParkingBrake — the same way for every aircraft: the
// profile's actions say how (the standard key events by default, a model's
// own variables where it has them; #667). The app never asks which
// aircraft it is.
type Controls struct {
	client ControlClient
	base   uint32

	mu      sync.Mutex
	actions map[string]Action
	efb     *EFB              // the aircraft's tablet (Profile.EFB)
	efbHost string            // where the sim runs: "127.0.0.1" unless SetEFBHost
	events  map[string]uint32 // event name → mapped client event ID
	defs    map[string]uint32 // variable → data definition ID
	next    uint32
	ids     uint32 // SetIDs; 0 ControlIDs
	// powerUp: the profile's power-up steps (PowerUp); onceSent the Once
	// steps sent since Use or Reset, by index.
	powerUp  []PowerStep
	onceSent map[int]bool
	// The in-sim bridge (SetInSim), the profile's values (an exact
	// control's in-sim reading) and the wait between an exact control's
	// tries (ExactGap).
	bridge   InSim
	values   map[string]Value
	exactGap time.Duration
}

// NewControls returns Controls on client, its IDs from base
// (DefaultControlBase when 0).
func NewControls(client ControlClient, base uint32) *Controls {
	if base == 0 {
		base = DefaultControlBase
	}
	return &Controls{client: client, base: base, events: map[string]uint32{}, defs: map[string]uint32{}, efbHost: "127.0.0.1", exactGap: ExactGap}
}

// SetEFBHost sets the host the sim (and the aircraft's tablet) runs on,
// for an app on another machine; "127.0.0.1" by default.
func (c *Controls) SetEFBHost(host string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.efbHost = host
}

// Reset forgets the mapped events and defined variables (a new
// connection): they are mapped and defined again on first use, on client
// (nil: the same client).
func (c *Controls) Reset(client ControlClient) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if client != nil {
		c.client = client
	}
	c.events, c.defs, c.next = map[string]uint32{}, map[string]uint32{}, 0
	c.onceSent = nil
}

// ControlIDs is how many client event and data definition IDs Controls
// takes from its base.
const ControlIDs = 64

// ErrNoIDs: Controls has used all its IDs (ControlIDs, or SetIDs').
var ErrNoIDs = errors.New("systems: no control IDs left")

// SetIDs gives Controls n IDs from its base instead of ControlIDs (0:
// ControlIDs), for a cockpit operated key by key (an airliner's overhead
// and FCU take more than 64 events and variables). The host keeps base …
// base+n-1 free of its other client event and data definition IDs.
func (c *Controls) SetIDs(n uint32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ids = n
}

// nextID takes the next ID; c.mu held.
func (c *Controls) nextID() (uint32, error) {
	limit := uint32(ControlIDs)
	if c.ids > 0 {
		limit = c.ids
	}
	if c.next >= limit {
		return 0, ErrNoIDs
	}
	id := c.base + c.next
	c.next++
	return id, nil
}

// Use takes the aircraft's profile (For): its actions from now on.
func (c *Controls) Use(p Profile) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.actions, c.efb = fitted(p.Actions), p.EFB
	c.powerUp, c.onceSent = p.PowerUp, nil
	c.values = p.Values
}

// Can reports whether the aircraft's profile gives a way to operate name.
func (c *Controls) Can(name string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.actions[name]
	return ok
}

// Set puts control name on (open, set, connected) or off; now is its state
// now (a Reader's State), for a toggle sent only when it differs.
func (c *Controls) Set(name string, on bool, now State) error {
	c.mu.Lock()
	a, ok := c.actions[name]
	c.mu.Unlock()
	if !ok {
		return fmt.Errorf("%w: %s", ErrNoControl, name)
	}
	if b, v, ok := c.inSimOf(name, a); ok {
		if done, err := c.exact(b, name, a, v, on); done {
			return err
		}
	}
	return c.set(name, a, on, now)
}

// set operates action a of control name to on: through the bridge when
// it has InSim steps, else its own way.
func (c *Controls) set(name string, a Action, on bool, now State) error {
	want := 0.0
	if on {
		want = 1
		if a.On != nil {
			want = *a.On
		}
	} else if a.Off != nil {
		want = *a.Off
	}
	if done, err := c.inSimWrite(a, want); done {
		return err
	}
	switch {
	case len(a.Positions) > 0:
		pos := 0.0
		if on {
			pos = 1
			if a.On != nil {
				pos = *a.On
			}
		} else if a.Off != nil {
			pos = *a.Off
		}
		return c.position(name, a, pos)
	case a.EFB != "":
		return c.efbWrite(a.EFB, on)
	case a.Set != "":
		return c.setVars(a, want)
	case a.Counter != "":
		if now.Values[name] != 0 == on {
			return nil // as wanted already
		}
		return c.count(a.Counter, now.Values[name+"Counter"])
	case a.Press != "":
		if now.Values[name] != 0 == on {
			return nil // as wanted already
		}
		// Pressed with 1, or with On / Off where given: a knob pushed (+1)
		// for on and pulled (−1) for off on one variable (the Fenix's FCU).
		press := 1.0
		if on && a.On != nil {
			press = *a.On
		} else if !on && a.Off != nil {
			press = *a.Off
		}
		if err := c.setVar(a.Press, press); err != nil {
			return err
		}
		time.Sleep(pressHold)
		return c.setVar(a.Press, 0)
	case a.Event != "":
		data := uint32(want)
		if a.Data != nil {
			data = *a.Data
		}
		if a.Toggle && now.Values[name] != 0 == on {
			return nil // as wanted already
		}
		if len(a.Args) > 0 {
			return c.eventEx(a.Event, a.Args) // its data as given, on or off (a toggle)
		}
		if !on && a.OffEvent != "" {
			return c.event(a.OffEvent, data) // its own event for off
		}
		return c.sendAll(a, data)
	}
	return fmt.Errorf("%w: %s (an empty action)", ErrNoControl, name)
}

// sendAll sends a's Event with data, then each of Also with the same data
// (an event per engine: TURBINE_IGNITION_SWITCH_SET1, SET2).
func (c *Controls) sendAll(a Action, data uint32) error {
	for _, ev := range append([]string{a.Event}, a.Also...) {
		if err := c.event(ev, data); err != nil {
			return err
		}
	}
	return nil
}

// Request asks for ground service name (Jetway, Stairs, Baggage, Catering,
// PowerSupply, FuelTruck, Pushback): its event or variable sent once, as a
// crew's request; the toggling ones (jetway, stairs, pushback) send it away
// again when asked again (#666).
func (c *Controls) Request(name string) error {
	return c.Set(name, true, State{})
}

// pressHold is how long a pressed button is held.
const pressHold = 300 * time.Millisecond

func (c *Controls) event(name string, data uint32) error {
	id, client, err := c.mapped(name)
	if err != nil {
		return err
	}
	return client.TransmitClientEvent(types.SIMCONNECT_OBJECT_ID_USER, id, data,
		types.SIMCONNECT_GROUP_PRIORITY_HIGHEST, types.SIMCONNECT_EVENT_FLAG_GROUPID_IS_PRIORITY)
}

// mapped is event name's client event ID, mapped on first use, and the
// client.
func (c *Controls) mapped(name string) (uint32, ControlClient, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	id, ok := c.events[name]
	client := c.client
	if !ok {
		var err error
		if id, err = c.nextID(); err != nil {
			return 0, client, fmt.Errorf("systems: mapping %s: %w", name, err)
		}
		if err := client.MapClientEventToSimEvent(id, name); err != nil {
			return 0, client, fmt.Errorf("systems: mapping %s: %w", name, err)
		}
		c.events[name] = id
	}
	return id, client, nil
}

// efbWrite writes boolean data ref name through the aircraft's tablet API
// (GraphQL writeBool, as its own EFB does).
func (c *Controls) efbWrite(name string, v bool) error {
	c.mu.Lock()
	efb, host := c.efb, c.efbHost
	c.mu.Unlock()
	if efb == nil {
		return fmt.Errorf("%w: %s (no EFB in the profile)", ErrNoControl, name)
	}
	body, _ := json.Marshal(map[string]any{
		"query":     "mutation($v: Boolean!) { dataRef { writeBool(name: " + strconv.Quote(name) + ", value: $v) } }",
		"variables": map[string]any{"v": v},
	})
	cl := http.Client{Timeout: 5 * time.Second}
	resp, err := cl.Post("http://"+host+":"+strconv.Itoa(efb.Port)+"/graphql", "application/json", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("systems: EFB write %s: %w", name, err)
	}
	defer resp.Body.Close()
	var out struct {
		Errors []struct{ Message string } `json:"errors"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || resp.StatusCode != http.StatusOK {
		return fmt.Errorf("systems: EFB write %s: status %d %v", name, resp.StatusCode, err)
	}
	if len(out.Errors) > 0 {
		return fmt.Errorf("systems: EFB write %s: %s", name, out.Errors[0].Message)
	}
	return nil
}

func (c *Controls) setVar(name string, v float64) error {
	c.mu.Lock()
	def, ok := c.defs[name]
	client := c.client
	if !ok {
		var err error
		if def, err = c.nextID(); err != nil {
			c.mu.Unlock()
			return fmt.Errorf("systems: define %s: %w", name, err)
		}
		if err := client.AddToDataDefinition(def, name, "number", types.SIMCONNECT_DATATYPE_FLOAT64, 0, 0); err != nil {
			c.mu.Unlock()
			return fmt.Errorf("systems: define %s: %w", name, err)
		}
		c.defs[name] = def
	}
	c.mu.Unlock()
	return client.SetDataOnSimObject(def, types.SIMCONNECT_OBJECT_ID_USER, 0, 0, 8, unsafe.Pointer(&v))
}

// count presses a counted button standing at v: to the next odd count,
// then the even one after (press and release).
func (c *Controls) count(name string, v float64) error {
	n := math.Floor(v)
	if int(n)%2 != 0 {
		n++ // released half way: from the next even count
	}
	if err := c.setVar(name, n+1); err != nil {
		return err
	}
	time.Sleep(pressHold)
	return c.setVar(name, n+2)
}

// Press presses control name once, whatever its state (CabinCall): a
// counted button, a button variable or an event (#759).
func (c *Controls) Press(name string, now State) error {
	c.mu.Lock()
	a, ok := c.actions[name]
	c.mu.Unlock()
	if !ok {
		return fmt.Errorf("%w: %s", ErrNoControl, name)
	}
	press := 1.0
	if a.On != nil {
		press = *a.On
	}
	if done, err := c.inSimWrite(a, press); done {
		return err
	}
	switch {
	case len(a.Positions) > 0:
		pos := 1.0
		if a.On != nil {
			pos = *a.On
		}
		return c.position(name, a, pos)
	case a.Set != "":
		want := 1.0 // a variable set: pressed, it takes its On value
		if a.On != nil {
			want = *a.On
		}
		return c.setVars(a, want)
	case a.Counter != "":
		return c.count(a.Counter, now.Values[name+"Counter"])
	case a.Press != "":
		// Pressed with On where given: a knob pushed (−1) or pulled (+1)
		// on one variable, each its own control (the Fenix's FCU).
		if err := c.setVar(a.Press, press); err != nil {
			return err
		}
		time.Sleep(pressHold)
		return c.setVar(a.Press, 0)
	case a.Encoder != "":
		// A click of a relative knob from its count now: On clicks (nil: 1;
		// −1 turns it down).
		return c.setVar(a.Encoder, now.Values[name+"Encoder"]+press)
	case a.Event != "":
		if len(a.Args) > 0 {
			return c.eventEx(a.Event, a.Args)
		}
		data := uint32(1)
		if a.Data != nil {
			data = *a.Data
		}
		return c.sendAll(a, data)
	case a.EFB != "":
		return c.efbWrite(a.EFB, true)
	}
	return fmt.Errorf("%w: %s (an empty action)", ErrNoControl, name)
}

// SetValue puts control name to value v (the no smoking sign: 0 off, 1
// auto, 2 on): a variable set to v; any other action on (v != 0) or off
// (#759).
func (c *Controls) SetValue(name string, v float64, now State) error {
	c.mu.Lock()
	a, ok := c.actions[name]
	c.mu.Unlock()
	if !ok {
		return fmt.Errorf("%w: %s", ErrNoControl, name)
	}
	if len(a.InSim) > 0 {
		arg := v
		if a.Min != nil {
			arg = math.Max(arg, *a.Min)
		}
		if a.Max != nil {
			arg = math.Min(arg, *a.Max)
		}
		if a.Scale != nil {
			arg *= *a.Scale
		}
		if a.Offset != nil {
			arg += *a.Offset
		}
		if done, err := c.inSimWrite(a, arg); done {
			return err
		}
	}
	if len(a.Positions) > 0 {
		return c.position(name, a, v)
	}
	if a.Min != nil {
		v = math.Max(v, *a.Min)
	}
	if a.Max != nil {
		v = math.Min(v, *a.Max)
	}
	if a.Set != "" {
		if a.Scale != nil {
			v *= *a.Scale
		}
		if a.Offset != nil {
			v += *a.Offset
		}
		return c.setVars(a, v)
	}
	if a.Encoder != "" {
		return c.turn(name, a, v, now)
	}
	if a.Event != "" && a.Value {
		return c.sendAll(a, eventData(v, a.Scale, a.Offset))
	}
	return c.Set(name, v != 0, now)
}

// ErrNoPosition: a switch of positions (Action.Positions) has no such
// position.
var ErrNoPosition = errors.New("systems: no such switch position")

// position turns switch name (Action.Positions) to position p, rounded:
// that position's key event, with Data (nil: 1), or an "L:" entry's
// button pressed.
func (c *Controls) position(name string, a Action, p float64) error {
	i := int(math.Round(p))
	if i < 0 || i >= len(a.Positions) || a.Positions[i] == "" {
		return fmt.Errorf("%w: %s %v (0–%d)", ErrNoPosition, name, p, len(a.Positions)-1)
	}
	if ev := a.Positions[i]; strings.HasPrefix(ev, "L:") {
		// A button per position (the Fenix's autobrake LO, MED, MAX):
		// pressed, 1 then 0.
		if err := c.setVar(ev, 1); err != nil {
			return err
		}
		time.Sleep(pressHold)
		return c.setVar(ev, 0)
	}
	data := uint32(1)
	if a.Data != nil {
		data = *a.Data
	}
	return c.event(a.Positions[i], data)
}

// eventData is v times scale (nil: 1), rounded, as a key event's data: a
// negative value as its two's complement.
func eventData(v float64, scale, offset *float64) uint32 {
	if scale != nil {
		v *= *scale
	}
	if offset != nil {
		v += *offset
	}
	return uint32(int32(math.Round(v)))
}

// ErrEncoderWoken: the knob's display was dashed (0); one click was turned
// to show it. Call SetValue again with a state read after it.
var ErrEncoderWoken = errors.New("systems: encoder display woken, set again")

// turn sets value name to v on a relative knob (Action.Encoder): its
// counter moved by the clicks from the value shown to v.
func (c *Controls) turn(name string, a Action, v float64, now State) error {
	step := a.Step
	if step <= 0 {
		step = 1
	}
	count := now.Values[name+"Encoder"]
	shown := now.Values[a.Display]
	if shown == 0 && a.Wake {
		if err := c.setVar(a.Encoder, count+1); err != nil {
			return err
		}
		return ErrEncoderWoken
	}
	clicks := math.Round((v - shown) / step)
	if clicks == 0 {
		return nil
	}
	return c.setVar(a.Encoder, count+clicks)
}

// setVars writes v to a's Set variable and each of Also.
func (c *Controls) setVars(a Action, v float64) error {
	for _, name := range append([]string{a.Set}, a.Also...) {
		if err := c.setVar(name, v); err != nil {
			return err
		}
	}
	return nil
}

// fitted is actions without the empty ones: a profile gives an action as
// {} (no event, variable, L:var or tablet call) for what its aircraft does
// not have (a light aircraft's jetway or catering), so Can reports false
// and Set returns ErrNoControl.
func fitted(actions map[string]Action) map[string]Action {
	out := make(map[string]Action, len(actions))
	for k, a := range actions {
		if reflect.DeepEqual(a, Action{}) {
			continue
		}
		out[k] = a
	}
	return out
}
