//go:build windows
// +build windows

package systems

import (
	"strings"
	"testing"
)

// TestInstrumentValues: "inst." values may give no vars (absent), and a
// Reader neither reads nor resolves them.
func TestInstrumentValues(t *testing.T) {
	p, err := ReadProfile(strings.NewReader(`{"name": "x", "values": {
		"inst.navDme": {"note": "no DME"},
		"inst.ias": {"vars": ["L:MY_IAS"], "unit": "knots"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ReadProfile(strings.NewReader(`{"name": "x", "values": {"battery": {}}}`)); err == nil {
		t.Error("a systems value with no vars read")
	}
	m := Merge(Default(), p)
	for _, v := range m.vars() {
		if v.name == "L:MY_IAS" {
			t.Error("an instrument var read by the Reader")
		}
	}
	s := resolveState(m, map[varUnit]float64{{"L:MY_IAS", "knots"}: 90})
	for k := range s.Values {
		if IsInstrument(k) {
			t.Errorf("state has %s", k)
		}
	}
}
