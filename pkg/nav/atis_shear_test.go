package nav

import (
	"strings"
	"testing"
	"time"
)

// TestATISWindShear: wind shear reported on the ATIS (UK CAA CAP 493 S2
// Ch4 §6.1), a new letter when it comes and when it goes.
func TestATISWindShear(t *testing.T) {
	l := loadLKPR(t)
	var ops ATISOps
	s := NewATISService("Ruzyne", l, lkprLimits, 5000, ATISWithOps(func() ATISOps { return ops }))
	t0 := time.Date(2026, 12, 29, 14, 0, 0, 0, time.UTC)
	w := StaticWeather(240, 8, 9999, 2, 1, 1013)
	s.Update(w, t0)
	ops.WindShear = []ATISShear{{Runway: "24"}}
	a, changed := s.Update(w, t0.Add(time.Minute))
	if !changed || a.Letter != 'B' {
		t.Fatalf("windshear: letter %c changed %v, want B", a.Letter, changed)
	}
	if want := "windshear reported on final runway 24"; !strings.Contains(a.Text(), want) {
		t.Errorf("%q: no %q", a.Text(), want)
	}
	if want := "windshear reported on final runway two four"; !strings.Contains(a.Spoken(), want) {
		t.Errorf("spoken %q: no %q", a.Spoken(), want)
	}
	if _, changed := s.Update(w, t0.Add(2*time.Minute)); changed {
		t.Error("the same report: a new letter")
	}
	ops.WindShear = []ATISShear{{Runway: "24", Departure: true}}
	if a, changed = s.Update(w, t0.Add(3*time.Minute)); !changed || !strings.Contains(a.Text(), "windshear reported on climb-out runway 24") {
		t.Errorf("climb-out: changed %v, %q", changed, a.Text())
	}
	ops = ATISOps{}
	if a, changed = s.Update(w, t0.Add(4*time.Minute)); !changed || strings.Contains(a.Text(), "windshear") {
		t.Errorf("gone: changed %v, %q", changed, a.Text())
	}
}
