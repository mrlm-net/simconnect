package nav

import (
	"strings"
	"testing"
	"time"
)

// TestATISOps: the weather operations on the ATIS: the RVR, the runway's
// surface and LVP said; a change of LVP or of the surface a new letter, the
// RVR alone not; none set, the broadcast as before.
func TestATISOps(t *testing.T) {
	l := loadLKPR(t)
	var ops ATISOps
	s := NewATISService("Ruzyne", l, lkprLimits, 5000, ATISWithOps(func() ATISOps { return ops }))
	plain := NewATISService("Ruzyne", l, lkprLimits, 5000)
	t0 := time.Date(2026, 12, 27, 6, 0, 0, 0, time.UTC)
	w := StaticWeather(240, 8, 400, 2, 1, 1013)
	a, _ := s.Update(w, t0)
	b, _ := plain.Update(w, t0)
	if a.Text() != b.Text() {
		t.Errorf("no ops: %q, want %q", a.Text(), b.Text())
	}
	ops = ATISOps{RVR: []ATISRVR{{Runway: "24", M: 375}}}
	if _, changed := s.Update(w, t0.Add(time.Minute)); changed {
		t.Error("the RVR alone made a new information")
	}
	ops.LVP = true
	a, changed := s.Update(w, t0.Add(2*time.Minute))
	if !changed || a.Letter != 'B' {
		t.Fatalf("LVP: letter %c changed %v, want B", a.Letter, changed)
	}
	for _, want := range []string{"RVR runway 24 350 meters", "low visibility procedures in operation"} {
		if !strings.Contains(a.Text(), want) {
			t.Errorf("%q: no %q", a.Text(), want)
		}
	}
	ops.Runway = []ATISRunwayCondition{{Runway: "24", Codes: [3]int{5, 5, 3}, Surface: "wet, wet, slush", Braking: "medium"}}
	a, changed = s.Update(w, t0.Add(3*time.Minute))
	if !changed || a.Letter != 'C' {
		t.Fatalf("surface: letter %c changed %v, want C", a.Letter, changed)
	}
	if want := "runway 24 condition code 5 5 3, wet, wet, slush, braking action medium"; !strings.Contains(a.Text(), want) {
		t.Errorf("%q: no %q", a.Text(), want)
	}
	if want := "runway two four condition code five five three"; !strings.Contains(a.Spoken(), want) {
		t.Errorf("spoken %q: no %q", a.Spoken(), want)
	}
	ops = ATISOps{}
	if _, changed := s.Update(w, t0.Add(4*time.Minute)); !changed {
		t.Error("LVP cancelled: no new information")
	}
}
