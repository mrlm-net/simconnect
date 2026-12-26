package addons

import (
	"math"
	"os"
	"path/filepath"
	"testing"
)

// The jetway door's height at rest (#572): static_cg_height, the datum's
// height and the door's, pitched static_pitch; missing any, not known.
func TestModelDoorUp(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "A320")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(s string) {
		if err := os.WriteFile(filepath.Join(dir, "flight_model.cfg"), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "aircraft.cfg"), []byte("[GENERAL]\nicao_type_designator = \"A320\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	door := "[INTERACTIVE POINTS]\ninteractive_point.0 = 0.4, 37.654, -6.137, 0.203, 0\n"
	write(door + "[CONTACT_POINTS]\nstatic_cg_height = 9.5\nstatic_pitch = 1.0\n[WEIGHT_AND_BALANCE]\nreference_datum_position = 2, 0, 1.5\n")
	d, ok := ReadModelDoor(dir)
	want := 9.5 + 1.5 + 0.203 + (2+37.654)*math.Sin(math.Pi/180)
	if !ok || !d.HasFirstUp || math.Abs(d.FirstUpFt-want) > 1e-9 {
		t.Errorf("up %v (%v), want %v", d.FirstUpFt, d.HasFirstUp, want)
	}
	write(door + "[CONTACT_POINTS]\nstatic_cg_height = 9.5\n")
	if d, _ := ReadModelDoor(dir); d.HasFirstUp {
		t.Errorf("no pitch or datum: %v", d.FirstUpFt)
	}
}
