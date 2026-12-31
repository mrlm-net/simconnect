package nav

import (
	"math"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
)

// windOn is a wind giving end e head (negative: tail) and cross (from the
// right) components, gust kts over it.
func windOn(e airport.RunwayEnd, head, cross, gust float64) Weather {
	kts := math.Hypot(head, cross)
	dir := e.Heading + math.Atan2(cross, head)*180/math.Pi
	w := StaticWeather(dir, kts, 9999, 15, 5, 1013)
	if gust > 0 {
		w.GustKts = kts + gust
	}
	return w
}

// TestNoiseRunways (LKPR, preferred 24 then 06): with 06 nominated for
// noise abatement, 06 is chosen for departures and arrivals while its
// crosswind and tailwind, gusts included, are within 15 and 5 kt (CAP 493
// S2 Ch1 §23A.3); beyond them, the choice is as without noise runways (24,
// the preferred). Departures-only noise leaves the arrivals alone. The wind
// limits (25 kt crosswind, 5 kt tailwind) are the same with them as
// without: with 24 out of its limits, the choice is the same either way.
func TestNoiseRunways(t *testing.T) {
	l := lkprInfo(t).Layout
	_, e06, ok := l.RunwayEnd("06")
	if !ok {
		t.Fatal("no 06")
	}
	base := RunwayLimits{Preferred: []string{"24", "06"}}
	noise := base
	noise.NoiseDeparture, noise.NoiseArrival = []string{"06"}, []string{"06"}
	for _, c := range []struct {
		name               string
		w                  Weather
		withNoise, without string
	}{
		{"calm", windOn(e06, 0, 0, 0), "06", "24"},
		{"tailwind 4 on 06", windOn(e06, -4, 0, 0), "06", "24"},
		{"tailwind 4 gusting 6 on 06", windOn(e06, -4, 0, 2), "24", "24"},
		{"crosswind 14 on 06", windOn(e06, 2, 14, 0), "06", "24"},
		{"crosswind 14 gusting 17 on 06", windOn(e06, 0, 14, 3), "24", "24"},
		{"crosswind 18 on 06", windOn(e06, 3, 18, 0), "24", "24"},
		{"headwind 12 on 06 (24 out of limits)", windOn(e06, 12, 0, 0), "06", "06"},
	} {
		got, plain := ActiveRunways(l, c.w, noise), ActiveRunways(l, c.w, base)
		if got.Departure.Name != c.withNoise || got.Arrival.Name != c.withNoise {
			t.Errorf("%s: with noise %s/%s, want %s", c.name, got.Departure.Name, got.Arrival.Name, c.withNoise)
		}
		if plain.Departure.Name != c.without || plain.Arrival.Name != c.without {
			t.Errorf("%s: without noise %s/%s, want %s", c.name, plain.Departure.Name, plain.Arrival.Name, c.without)
		}
		if got.WithinLimits != plain.WithinLimits {
			t.Errorf("%s: within limits %v with noise, %v without", c.name, got.WithinLimits, plain.WithinLimits)
		}
	}
	// Departures only: arrivals by Preferred.
	dep := base
	dep.NoiseDeparture = []string{"06"}
	if u := ActiveRunways(l, windOn(e06, 0, 0, 0), dep); u.Departure.Name != "06" || u.Arrival.Name != "24" {
		t.Errorf("departures-only noise: %s/%s, want 06/24", u.Departure.Name, u.Arrival.Name)
	}
	// No preference at all: departures on 06, arrivals by the headwind
	// (06: 2 kt of it), not the departures' 06 by fallback.
	free := RunwayLimits{NoiseDeparture: []string{"06"}}
	if u := ActiveRunways(l, windOn(e06, -2, 0, 0), free); u.Departure.Name != "06" || u.Arrival.Name != "24" {
		t.Errorf("no preference, departures-only noise: %s/%s, want 06/24", u.Departure.Name, u.Arrival.Name)
	}
	// Own limits: 10 kt crosswind, 2 kt tailwind.
	tight := noise
	tight.NoiseMaxCrosswindKts, tight.NoiseMaxTailwindKts = 10, 2
	if u := ActiveRunways(l, windOn(e06, -3, 0, 0), tight); u.Departure.Name != "24" {
		t.Errorf("3 kt tailwind, noise limit 2: %s, want 24", u.Departure.Name)
	}
}

// TestNoiseRunwaySelector: the runway in use goes to the noise runway once
// it has held as the choice (ChangeAfter), and back to the preferred one
// once noise is lifted (the night over), as any change; a crosswind beyond
// 15 kt on the noise runway sends it back too.
func TestNoiseRunwaySelector(t *testing.T) {
	l := lkprInfo(t).Layout
	_, e06, _ := l.RunwayEnd("06")
	base := RunwayLimits{Preferred: []string{"24", "06"}}
	noise := base
	noise.NoiseDeparture, noise.NoiseArrival = []string{"06"}, []string{"06"}
	calm := windOn(e06, 0, 0, 0)
	now := time.Date(2026, 12, 30, 21, 0, 0, 0, time.UTC)
	var s RunwaySelector
	if u := s.Choose(now, l, calm, base); u.Departure.Name != "24" {
		t.Fatalf("day: %s, want 24", u.Departure.Name)
	}
	at := func(m int) time.Time { return now.Add(time.Duration(m) * time.Minute) }
	if u := s.Choose(at(1), l, calm, noise); u.Departure.Name != "24" {
		t.Fatalf("noise a minute in: %s, want 24 still", u.Departure.Name)
	}
	if u := s.Choose(at(12), l, calm, noise); u.Departure.Name != "06" || u.Arrival.Name != "06" {
		t.Fatalf("noise 12 min in: %s/%s, want 06", u.Departure.Name, u.Arrival.Name)
	}
	cross := windOn(e06, 3, 18, 0)
	s.Choose(at(13), l, cross, noise)
	if u := s.Choose(at(13+backMemoryMin()+15), l, cross, noise); u.Departure.Name != "24" {
		t.Fatalf("18 kt crosswind on 06: %s, want back to 24", u.Departure.Name)
	}
}

// backMemoryMin is RunwayBackMemory in minutes.
func backMemoryMin() int { return int(RunwayBackMemory / time.Minute) }
