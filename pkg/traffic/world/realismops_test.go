package world

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/nav"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

func lkprTestLayout(t *testing.T) *airport.Layout {
	t.Helper()
	b, err := os.ReadFile("../../airport/testdata/LKPR.json")
	if err != nil {
		t.Fatal(err)
	}
	var raw airport.RawAirport
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	l, err := airport.BuildLayout(raw)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// TestRealismOpsConfig: what is refused (nothing changes), off is none, the
// shares by the mode and the host's.
func TestRealismOpsConfig(t *testing.T) {
	w := New(Options{DataDir: t.TempDir()})
	two, half := 2.0, 0.5
	for _, bad := range []*RealismOps{
		{Mode: "loud"},
		{Mode: traffic.RealismRandom, Level: "hard"},
		{Mode: traffic.RealismScripted, BlockedCrews: &two},
		{Mode: traffic.RealismScripted, Noise: map[string]NoiseRunways{"LKPR": {}}},
		{Mode: traffic.RealismScripted, Noise: map[string]NoiseRunways{"LKPR": {Departure: []string{"06"}, From: "25:00", Until: "06:00"}}},
		{Mode: traffic.RealismScripted, Noise: map[string]NoiseRunways{"LKPR": {Departure: []string{"06"}, MaxTailwindKts: -1}}},
	} {
		if err := w.SetRealismOps(bad); err == nil {
			t.Errorf("%+v taken", bad)
		}
	}
	if w.RealismOps() != nil {
		t.Fatal("a refused config set")
	}
	for _, off := range []*RealismOps{nil, {Mode: traffic.RealismOff, BlockedCrews: &half}} {
		if err := w.SetRealismOps(off); err != nil || w.RealismOps() != nil || w.RealismOpsNow().Mode != traffic.RealismOff {
			t.Errorf("%+v: not off", off)
		}
	}
	if err := w.SetRealismOps(&RealismOps{Mode: traffic.RealismScripted, BlockedCrews: &half, LongerRunwayFlights: []string{" csa1 "}}); err != nil {
		t.Fatal(err)
	}
	s := w.RealismOpsNow().SharesInUse
	if s.BlockedCrews != 0.5 || s.BlockedController != 0 || s.LongerRunway != 0 {
		t.Errorf("scripted shares %+v", s)
	}
	if f := w.RealismOps().LongerRunwayFlights; len(f) != 1 || f[0] != "CSA1" {
		t.Errorf("flights %v", f)
	}
	if err := w.SetRealismOps(&RealismOps{Mode: traffic.RealismRandom, Level: traffic.WxSimulation}); err != nil {
		t.Fatal(err)
	}
	s = w.RealismOpsNow().SharesInUse
	if s.BlockedCrews != traffic.BlockedCrewShare(traffic.WxSimulation) || s.LongerRunway != traffic.LongerRunwayShare(traffic.WxSimulation) {
		t.Errorf("random shares %+v", s)
	}
}

// TestNoiseLimits (LKPR): in its window the noise ends go into the runway
// limits, arrivals only with glide path guidance (an approach procedure to
// the end, CAP 493 §23A.2); outside it, with the runway made the one in
// use, or off, nothing; the wind limits are never touched.
func TestNoiseLimits(t *testing.T) {
	l := lkprTestLayout(t)
	w := New(Options{DataDir: t.TempDir()})
	k := w.st.core
	allDay := &RealismOps{Mode: traffic.RealismScripted, Noise: map[string]NoiseRunways{"lkpr": {Departure: []string{"06"}, From: "00:00", Until: "00:00", MaxCrosswindKts: 12}}}
	if err := w.SetRealismOps(allDay); err != nil {
		t.Fatal(err)
	}
	lim := func() (nav.RunwayLimits, bool) {
		r := nav.RunwayLimits{Preferred: []string{"24", "06"}}
		ok := k.noiseLimits(l, "LKPR", &r)
		return r, ok
	}
	r, ok := lim()
	if !ok || fmt.Sprint(r.NoiseDeparture) != "[06]" || len(r.NoiseArrival) != 0 || r.NoiseMaxCrosswindKts != 12 {
		t.Errorf("no guidance known: %v %+v", ok, r)
	}
	if r.MaxCrosswindKts != 0 || r.MaxTailwindKts != 0 || fmt.Sprint(r.Preferred) != "[24 06]" {
		t.Errorf("wind limits or preferences changed: %+v", r)
	}
	k.realism().noteProcedures("LKPR", airport.Procedures{Approaches: []airport.Approach{{Name: "ILS 06", Runway: "06"}}})
	if r, _ := lim(); fmt.Sprint(r.NoiseArrival) != "[06]" {
		t.Errorf("an approach to 06: arrivals %v", r.NoiseArrival)
	}
	used := nav.RunwayLimits{ChangeNow: true}
	if k.noiseLimits(l, "LKPR", &used) || used.NoiseDeparture != nil {
		t.Errorf("runway made the one in use: %+v", used)
	}
	later := traffic.Now().UTC().Add(2 * time.Hour)
	out := &RealismOps{Mode: traffic.RealismScripted, Noise: map[string]NoiseRunways{"LKPR": {Departure: []string{"06"},
		From: later.Format("15:04"), Until: later.Add(time.Hour).Format("15:04")}}}
	if err := w.SetRealismOps(out); err != nil {
		t.Fatal(err)
	}
	if r, ok := lim(); ok || r.NoiseDeparture != nil {
		t.Errorf("outside the window: %+v", r)
	}
	if err := w.SetRealismOps(nil); err != nil {
		t.Fatal(err)
	}
	if r, ok := lim(); ok || r.NoiseDeparture != nil {
		t.Errorf("off: %+v", r)
	}
}
