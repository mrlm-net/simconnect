//go:build windows

package hotkeys

import (
	"errors"
	"fmt"
	"testing"

	"github.com/mrlm-net/simconnect/pkg/engine"
	"github.com/mrlm-net/simconnect/pkg/types"
)

// valueClient is a fakeClient that also records each mapping's down value
// and refuses the definitions in refuse.
type valueClient struct {
	fakeClient
	refuse map[string]bool
	values []string
}

func (f *valueClient) MapInputEventToClientEvent(g uint32, def string, down, dv, up, uv uint32, m bool) error {
	if f.refuse[def] {
		return errors.New("refused")
	}
	f.values = append(f.values, fmt.Sprintf("%x %s %x=%d", g, def, down, dv))
	return f.fakeClient.MapInputEventToClientEvent(g, def, down, dv, up, uv, m)
}

// clearingClient has ClearInputGroup, as the engine and the manager do.
type clearingClient struct {
	valueClient
}

func (f *clearingClient) ClearInputGroup(g uint32) error {
	f.calls = append(f.calls, fmt.Sprintf("clear %x", g))
	return nil
}

func eventData(id, data uint32) engine.Message {
	ev := &types.SIMCONNECT_RECV_EVENT{SIMCONNECT_RECV: types.SIMCONNECT_RECV{DwID: types.DWORD(types.SIMCONNECT_RECV_ID_EVENT)}, UEventID: types.DWORD(id), DwData: types.DWORD(data)}
	return engine.Message{SIMCONNECT_RECV: &ev.SIMCONNECT_RECV}
}

// TestBindHold: a hold action maps its press and its release, both events
// declared first; press and release call onDown and onUp; rebinding from a
// settings file keeps it a hold action; a reconnect maps both again. A
// Bind action next to it is unchanged: no release mapped, and its release
// ID is not claimed.
func TestBindHold(t *testing.T) {
	h := New(0)
	var log []string
	if err := h.Bind("checklistItem", "Ctrl+Shift+C", func() { log = append(log, "item") }); err != nil {
		t.Fatal(err)
	}
	if err := h.BindHold("ptt", "VK_F11", func() { log = append(log, "down") }, func() { log = append(log, "up") }); err != nil {
		t.Fatal(err)
	}
	f := &fakeClient{}
	if err := h.Attach(f); err != nil {
		t.Fatal(err)
	}
	if !has(f.calls, "map b100 Ctrl+Shift+C b101 ffffffff") {
		t.Errorf("Bind changed: %v", f.calls)
	}
	want := []string{`declare b102 ""`, `declare b142 ""`, "map b100 VK_F11 b102 b142"}
	i := 0
	for _, c := range f.calls {
		if i < len(want) && c == want[i] {
			i++
		}
	}
	if i != len(want) {
		t.Errorf("hold not declared and mapped in order %v: %v", want, f.calls)
	}
	h.Handle(event(0xB102))
	h.Handle(event(0xB142))
	h.Handle(event(0xB101))
	if fmt.Sprint(log) != "[down up item]" {
		t.Errorf("calls %v", log)
	}
	if h.Handle(event(0xB141)) {
		t.Error("release of a Bind action claimed")
	}
	if err := h.SetBindings(map[string]string{"ptt": "joystick:0:button:3"}); err != nil {
		t.Fatal(err)
	}
	if !has(f.calls, "remove b100 VK_F11") || !has(f.calls, "map b100 joystick:0:button:3 b102 b142") {
		t.Errorf("rebind lost the release: %v", f.calls)
	}
	g := &fakeClient{}
	h.Attach(g)
	if !has(g.calls, `declare b142 ""`) || !has(g.calls, "map b100 joystick:0:button:3 b102 b142") || !has(g.calls, "map b100 Ctrl+Shift+C b101 ffffffff") {
		t.Errorf("reconnect: %v", g.calls)
	}

	// A Bind action made a hold action on the same input is mapped again
	// with its release.
	g.calls = nil
	if err := h.BindHold("checklistItem", "Ctrl+Shift+C", nil, func() { log = append(log, "itemUp") }); err != nil {
		t.Fatal(err)
	}
	if !has(g.calls, "remove b100 Ctrl+Shift+C") || !has(g.calls, "map b100 Ctrl+Shift+C b101 b141") {
		t.Errorf("made hold: %v", g.calls)
	}
	log = nil
	h.Handle(event(0xB101))
	h.Handle(event(0xB141))
	if fmt.Sprint(log) != "[item itemUp]" {
		t.Errorf("kept onDown: %v", log)
	}
}

// TestCapture: a capture maps every candidate in its own group to one
// event, the candidate's index as the value; the first press gives its
// definition, clears the group, and is ready for BindHold. Bound actions
// are not called while it runs; a reconnect maps it again.
func TestCapture(t *testing.T) {
	h := New(0)
	if err := h.Capture(nil, func(string) {}); !errors.Is(err, ErrNotAttached) {
		t.Fatalf("unattached: %v", err)
	}
	pressed := 0
	h.Bind("checklistItem", "VK_F12", func() { pressed++ })
	f := &clearingClient{}
	h.Attach(f)
	if h.Handle(eventData(0xB182, 0)) {
		t.Error("capture event claimed before any capture")
	}
	got := ""
	cands := []string{"VK_F11", "joystick:0:button:5", " ", "VK_F11"}
	if err := h.Capture(cands, func(d string) { got = d }); err != nil {
		t.Fatal(err)
	}
	if err := h.Capture(nil, func(string) {}); !errors.Is(err, ErrCapturing) {
		t.Errorf("second capture: %v", err)
	}
	if !has(f.calls, `declare b182 ""`) || !has(f.values, "b181 VK_F11 b182=0") || !has(f.values, "b181 joystick:0:button:5 b182=1") || !has(f.calls, "priority b181 1") || !has(f.calls, "state b181 1") {
		t.Errorf("capture mapped: %v %v", f.calls, f.values)
	}
	if len(f.values) != 3 {
		t.Errorf("blank or repeated candidates mapped: %v", f.values)
	}
	if !h.Handle(event(0xB101)) || pressed != 0 {
		t.Errorf("action called during capture: %d", pressed)
	}
	g := &clearingClient{}
	h.Attach(g)
	if !has(g.values, "b181 joystick:0:button:5 b182=1") || !has(g.calls, `declare b182 ""`) {
		t.Errorf("capture not mapped again: %v", g.calls)
	}
	if !h.Handle(eventData(0xB182, 1)) || got != "joystick:0:button:5" {
		t.Fatalf("captured %q", got)
	}
	if h.Capturing() || !has(g.calls, "state b181 0") || !has(g.calls, "clear b181") {
		t.Errorf("capture group left: %v", g.calls)
	}
	if err := h.BindHold("ptt", got, func() {}, func() {}); err != nil || !has(g.calls, "map b100 joystick:0:button:5 b102 b142") {
		t.Errorf("bind captured: %v %v", err, g.calls)
	}
	h.Handle(event(0xB101))
	if pressed != 1 {
		t.Errorf("action after capture: %d", pressed)
	}
}

// TestCaptureCancelAndRefused: a client without ClearInputGroup has the
// inputs removed one by one; a cancelled capture calls nothing; refused
// candidates are skipped, and all refused is an error with no capture.
func TestCaptureCancelAndRefused(t *testing.T) {
	h := New(0)
	f := &valueClient{refuse: map[string]bool{"Q": true}}
	h.Attach(f)
	called := false
	if err := h.Capture([]string{"Q", "VK_F5"}, func(string) { called = true }); err != nil {
		t.Fatal(err)
	}
	if has(f.values, "b181 Q b182=0") || !has(f.values, "b181 VK_F5 b182=1") {
		t.Errorf("refused candidate: %v", f.values)
	}
	h.CancelCapture()
	if !has(f.calls, "remove b181 VK_F5") || has(f.calls, "remove b181 Q") || h.Capturing() {
		t.Errorf("cancel: %v", f.calls)
	}
	if !h.Handle(eventData(0xB182, 1)) || called {
		t.Error("late press after cancel called done")
	}
	if err := h.Capture([]string{"Q"}, func(string) {}); err == nil || h.Capturing() {
		t.Errorf("all refused: %v", err)
	}
	if n := len(DefaultCaptureCandidates()); n != 26+12+128 {
		t.Errorf("default candidates %d", n)
	}
}
