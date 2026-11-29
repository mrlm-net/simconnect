//go:build windows

// Package hotkeys binds keys and joystick buttons the player presses in
// the simulator to actions of an add-on (SimConnect input groups): "answer
// the checklist item" on Ctrl+Shift+C or a yoke button. Bindings are by
// action name, can be changed (the host keeps them in a local file), and
// are mapped again after a reconnect.
//
// A definition is SimConnect's input string: keys joined with "+"
// ("Ctrl+Shift+C", "VK_F12"), or a joystick input ("joystick:0:button:5").
// Which keys MSFS 2024 passes to SimConnect is to verify live.
package hotkeys

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/mrlm-net/simconnect/pkg/engine"
	"github.com/mrlm-net/simconnect/pkg/types"
)

// Client is what Hotkeys needs of a connection (an engine or a manager).
type Client interface {
	MapClientEventToSimEvent(eventID uint32, eventName string) error
	MapInputEventToClientEvent(groupID uint32, definition string, downEventID, downValue, upEventID, upValue uint32, maskable bool) error
	SetInputGroupPriority(groupID uint32, priority uint32) error
	SetInputGroupState(groupID uint32, state uint32) error
	RemoveInputEvent(groupID uint32, definition string) error
}

// groupClearer is the optional ClearInputGroup of a client (the engine and
// the manager have it): a capture group is cleared with one call when the
// client has it, or input by input when not.
type groupClearer interface {
	ClearInputGroup(groupID uint32) error
}

// DefaultIDBase: the input group is IDBase and the actions' client events
// IDBase+1 on (clear of the World's 0xA000 range and pkg/systems').
const DefaultIDBase = 0xB100

// MaxActions is how many actions one Hotkeys binds.
const MaxActions = 64

// The IDs after the actions' down events, from the base: the release
// events of hold actions (BindHold), then the capture group and its event
// (Capture). With DefaultIDBase: 0xB141–0xB180, 0xB181 and 0xB182.
const (
	upOffset           = 1 + MaxActions
	captureGroupOffset = 1 + 2*MaxActions
	captureEventOffset = captureGroupOffset + 1
)

const unused = ^uint32(0) // SIMCONNECT_UNUSED

// ErrNotAttached: Capture needs a connection (Attach first).
var ErrNotAttached = errors.New("hotkeys: not attached to a connection")

// ErrCapturing: a capture is already waiting for a press.
var ErrCapturing = errors.New("hotkeys: a capture is already running")

type binding struct {
	definition string
	onDown     func()
	onUp       func()
	hold       bool // BindHold: its release is mapped too
	event      uint32
	upEvent    uint32
	mapped     bool // mapped on the current connection
	declared   bool // its client event declared on the current connection
	declaredUp bool // its release event declared on the current connection
}

// capture is a running Capture.
type capture struct {
	candidates []string
	done       func(definition string)
	mapped     []string // candidates mapped on the current connection
}

// Hotkeys is one input group of bound actions.
type Hotkeys struct {
	idBase uint32

	mu              sync.Mutex
	client          Client
	order           []string // action names, in binding order
	byName          map[string]*binding
	enabled         bool
	capture         *capture
	captureDeclared bool // the capture event declared on the current connection
	captureUsed     bool // Capture called once: its event is claimed by Handle
}

// New returns Hotkeys using IDs from idBase (0: DefaultIDBase): the group
// idBase, the actions' events idBase+1…idBase+MaxActions, their release
// events idBase+MaxActions+1…idBase+2*MaxActions (BindHold), and the
// capture group and event idBase+2*MaxActions+1 and +2 (Capture).
func New(idBase uint32) *Hotkeys {
	if idBase == 0 {
		idBase = DefaultIDBase
	}
	return &Hotkeys{idBase: idBase, byName: map[string]*binding{}, enabled: true}
}

// Bind binds action name to definition, calling onDown when it is pressed;
// binding a name again moves it to the new definition ("" unbinds it).
// An action bound with BindHold stays a hold action, its onUp kept.
func (h *Hotkeys) Bind(name, definition string, onDown func()) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.bindLocked(name, definition, onDown, nil, false)
}

// BindHold binds action name to definition like Bind, calling onDown when
// it is pressed and onUp when it is released (push-to-talk on a key or a
// yoke button). It is mapped again after a reconnect like Bind's. Binding
// the name again, with Bind, BindHold or SetBindings, moves it to the new
// definition and keeps it a hold action; a nil onDown or onUp keeps the
// one it had.
//
// SimConnect sends the release only while the group is on: Enable(false)
// or a lost connection while the input is held means no onUp, so a host
// ends what onDown started there too.
func (h *Hotkeys) BindHold(name, definition string, onDown, onUp func()) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.bindLocked(name, definition, onDown, onUp, true)
}

func (h *Hotkeys) bindLocked(name, definition string, onDown, onUp func(), hold bool) error {
	b := h.byName[name]
	if b == nil {
		if len(h.order) >= MaxActions {
			return fmt.Errorf("hotkeys: more than %d actions", MaxActions)
		}
		n := uint32(len(h.order))
		b = &binding{event: h.idBase + 1 + n, upEvent: h.idBase + upOffset + n}
		h.byName[name] = b
		h.order = append(h.order, name)
	}
	if onDown != nil {
		b.onDown = onDown
	}
	if onUp != nil {
		b.onUp = onUp
	}
	definition = strings.TrimSpace(definition)
	becameHold := hold && !b.hold
	if hold {
		b.hold = true
	}
	if definition == b.definition && !becameHold {
		return nil
	}
	if b.mapped && h.client != nil {
		_ = h.client.RemoveInputEvent(h.idBase, b.definition)
	}
	b.definition, b.mapped = definition, false
	return h.mapLocked(b)
}

// Bindings are the actions' definitions by name (for the host's file).
func (h *Hotkeys) Bindings() map[string]string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := map[string]string{}
	for name, b := range h.byName {
		out[name] = b.definition
	}
	return out
}

// SetBindings rebinds the actions named in defs (a host's file read back);
// actions not bound yet are bound without a handler until Bind gives one.
func (h *Hotkeys) SetBindings(defs map[string]string) error {
	names := make([]string, 0, len(defs))
	for n := range defs {
		names = append(names, n)
	}
	slices.Sort(names)
	var errs []string
	for _, n := range names {
		if err := h.Bind(n, defs[n], nil); err != nil {
			errs = append(errs, err.Error())
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("hotkeys: %s", strings.Join(errs, "; "))
	}
	return nil
}

// Attach maps every binding on client (a new connection, or the same one
// after a reconnect: call it again then), with the group at the highest
// priority and on. A running capture is mapped again too.
func (h *Hotkeys) Attach(client Client) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.client = client
	for _, b := range h.byName {
		b.mapped, b.declared, b.declaredUp = false, false, false
	}
	h.captureDeclared = false
	if h.capture != nil {
		h.capture.mapped = nil
	}
	if client == nil {
		return nil
	}
	var first error
	for _, n := range h.order {
		if err := h.mapLocked(h.byName[n]); err != nil && first == nil {
			first = err
		}
	}
	if h.capture != nil {
		if err := h.mapCaptureLocked(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// mapLocked maps b on the current client, and sets the group up after its
// first mapping (SimConnect creates the group with it).
func (h *Hotkeys) mapLocked(b *binding) error {
	if h.client == nil || b.definition == "" || b.mapped {
		return nil
	}
	// Its client event declared first, a private one (no sim event name),
	// as the SDK's input sample does: undeclared, every mapping was refused
	// with exception 1 (SIMCONNECT_EXCEPTION_ERROR), checked live in MSFS
	// 2024.
	if !b.declared {
		if err := h.client.MapClientEventToSimEvent(b.event, ""); err != nil {
			return fmt.Errorf("hotkeys: %q: %w", b.definition, err)
		}
		b.declared = true
	}
	up := unused
	if b.hold {
		if !b.declaredUp {
			if err := h.client.MapClientEventToSimEvent(b.upEvent, ""); err != nil {
				return fmt.Errorf("hotkeys: %q: %w", b.definition, err)
			}
			b.declaredUp = true
		}
		up = b.upEvent
	}
	if err := h.client.MapInputEventToClientEvent(h.idBase, b.definition, b.event, 0, up, 0, false); err != nil {
		return fmt.Errorf("hotkeys: %q: %w", b.definition, err)
	}
	b.mapped = true
	_ = h.client.SetInputGroupPriority(h.idBase, types.SIMCONNECT_GROUP_PRIORITY_HIGHEST)
	state := uint32(types.SIMCONNECT_STATE_OFF)
	if h.enabled {
		state = uint32(types.SIMCONNECT_STATE_ON)
	}
	return h.client.SetInputGroupState(h.idBase, state)
}

// Enable turns the group on or off (off: the keys reach the sim as usual).
func (h *Hotkeys) Enable(on bool) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.enabled = on
	if h.client == nil {
		return nil
	}
	state := uint32(types.SIMCONNECT_STATE_OFF)
	if on {
		state = uint32(types.SIMCONNECT_STATE_ON)
	}
	return h.client.SetInputGroupState(h.idBase, state)
}

// DefaultCaptureCandidates are the inputs Capture listens for when given
// none: the keys A–Z and VK_F1–VK_F12, and buttons 0–31 of joysticks 0–3
// ("joystick:0:button:5"). Key combinations ("Ctrl+Shift+C") are not in
// it; a host lists them itself, or the player types them.
func DefaultCaptureCandidates() []string {
	out := make([]string, 0, 26+12+4*32)
	for c := 'A'; c <= 'Z'; c++ {
		out = append(out, string(c))
	}
	for i := 1; i <= 12; i++ {
		out = append(out, fmt.Sprintf("VK_F%d", i))
	}
	for j := 0; j < 4; j++ {
		for b := 0; b < 32; b++ {
			out = append(out, fmt.Sprintf("joystick:%d:button:%d", j, b))
		}
	}
	return out
}

// Capture is "press to bind": it maps every candidate input (nil:
// DefaultCaptureCandidates) in a group of its own, at the highest priority,
// and calls done (outside the lock, from Handle) with the definition of
// the first one pressed, ready for Bind or BindHold. The capture group is
// then removed. While a capture runs, the bound actions are not called.
//
// SimConnect has no "any input" mapping, so only listed inputs are seen.
// Capture needs a connection (ErrNotAttached); a reconnect during it maps
// the candidates again. A candidate SimConnect refuses is skipped; if all
// are refused, Capture fails and nothing runs.
func (h *Hotkeys) Capture(candidates []string, done func(definition string)) error {
	if done == nil {
		return errors.New("hotkeys: Capture needs a done function")
	}
	if candidates == nil {
		candidates = DefaultCaptureCandidates()
	}
	list := make([]string, 0, len(candidates))
	for _, c := range candidates {
		if c = strings.TrimSpace(c); c != "" && !slices.Contains(list, c) {
			list = append(list, c)
		}
	}
	if len(list) == 0 {
		return errors.New("hotkeys: Capture has no candidates")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.client == nil {
		return ErrNotAttached
	}
	if h.capture != nil {
		return ErrCapturing
	}
	h.capture = &capture{candidates: list, done: done}
	h.captureUsed = true
	if err := h.mapCaptureLocked(); err != nil {
		h.clearCaptureLocked()
		h.capture = nil
		return err
	}
	return nil
}

// Capturing reports whether a capture waits for a press.
func (h *Hotkeys) Capturing() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.capture != nil
}

// CancelCapture ends a running capture without calling its done function
// (the player closed the dialog); without one it does nothing.
func (h *Hotkeys) CancelCapture() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.capture == nil {
		return
	}
	h.clearCaptureLocked()
	h.capture = nil
}

// mapCaptureLocked maps the running capture's candidates on the current
// client, each to the capture event with its index as the value.
func (h *Hotkeys) mapCaptureLocked() error {
	c := h.capture
	group, event := h.idBase+captureGroupOffset, h.idBase+captureEventOffset
	if !h.captureDeclared {
		if err := h.client.MapClientEventToSimEvent(event, ""); err != nil {
			return fmt.Errorf("hotkeys: capture: %w", err)
		}
		h.captureDeclared = true
	}
	var first error
	c.mapped = c.mapped[:0]
	for i, def := range c.candidates {
		if err := h.client.MapInputEventToClientEvent(group, def, event, uint32(i), unused, 0, false); err != nil {
			if first == nil {
				first = fmt.Errorf("hotkeys: capture %q: %w", def, err)
			}
			continue
		}
		c.mapped = append(c.mapped, def)
	}
	if len(c.mapped) == 0 {
		return first
	}
	_ = h.client.SetInputGroupPriority(group, types.SIMCONNECT_GROUP_PRIORITY_HIGHEST)
	return h.client.SetInputGroupState(group, uint32(types.SIMCONNECT_STATE_ON))
}

// clearCaptureLocked removes the capture group's inputs from the client.
func (h *Hotkeys) clearCaptureLocked() {
	c := h.capture
	if h.client == nil || c == nil || len(c.mapped) == 0 {
		return
	}
	group := h.idBase + captureGroupOffset
	_ = h.client.SetInputGroupState(group, uint32(types.SIMCONNECT_STATE_OFF))
	if gc, ok := h.client.(groupClearer); ok {
		_ = gc.ClearInputGroup(group)
	} else {
		for _, def := range c.mapped {
			_ = h.client.RemoveInputEvent(group, def)
		}
	}
	c.mapped = nil
}

// Handle takes a message: an event of one of the actions calls its
// handler (outside the lock) and reports true. A press during a capture
// ends it and calls its done function instead. Release and capture events
// are claimed only once BindHold or Capture has been used.
func (h *Hotkeys) Handle(msg engine.Message) bool {
	ev := msg.AsEvent()
	if ev == nil {
		return false
	}
	id := uint32(ev.UEventID)
	if id <= h.idBase || id > h.idBase+captureEventOffset || id == h.idBase+captureGroupOffset {
		return false
	}
	h.mu.Lock()
	if id == h.idBase+captureEventOffset {
		if !h.captureUsed {
			h.mu.Unlock()
			return false
		}
		var done func(string)
		var def string
		if c := h.capture; c != nil && int(ev.DwData) < len(c.candidates) {
			done, def = c.done, c.candidates[ev.DwData]
			h.clearCaptureLocked()
			h.capture = nil
		}
		h.mu.Unlock()
		if done != nil {
			done(def)
		}
		return true
	}
	var fn func()
	isUp := id >= h.idBase+upOffset
	claimed := !isUp
	for _, b := range h.byName {
		switch {
		case !isUp && b.event == id:
			fn = b.onDown
		case isUp && b.hold && b.upEvent == id:
			fn, claimed = b.onUp, true
		}
	}
	if h.capture != nil {
		fn = nil
	}
	h.mu.Unlock()
	if !claimed {
		return false
	}
	if fn != nil {
		fn()
	}
	return true
}
