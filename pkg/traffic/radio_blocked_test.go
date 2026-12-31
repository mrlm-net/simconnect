package traffic

import (
	"testing"
	"time"
)

// blockRadio is a radio on one ground frequency at LKPR with the crews'
// readbacks, every transmission heard; b nil: no blocking.
func blockRadio(at time.Time, b *RadioBlocking) (*Radio, *[]Transmission) {
	var heard []Transmission
	r := NewRadio(RadioOptions{ReadBack: true, Now: func() time.Time { return at },
		FrequencyOf:    func(string, Position) string { return "121.905" },
		OnTransmission: func(t Transmission) { heard = append(heard, t) }})
	r.SetBlocking(b)
	return r, &heard
}

func texts(ts []Transmission) []string {
	out := make([]string, len(ts))
	for i, t := range ts {
		out[i] = t.Text
	}
	return out
}

func always(string) float64 { return 1 }

// TestBlockedCrews: CSA2 calls while CSA1's call is still being said: its
// call goes out over CSA1's (Blocked), the controller says "Transmission
// blocked, say again" (CAP 413 §2.80) and both call again in turn, after
// it. Without blocking (none set, or a share of 0) CSA2's call waits for
// CSA1's, as before. A call after CSA1's has ended is not blocked.
func TestBlockedCrews(t *testing.T) {
	t0 := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	calls := func(r *Radio, second time.Duration) {
		a := RequestTaxi("CSA1")
		a.At = t0
		r.Transmit("LKPR", a)
		b := RequestTaxi("CSA2")
		b.At = t0.Add(second)
		r.Transmit("LKPR", b)
	}
	r, heard := blockRadio(t0, &RadioBlocking{Seed: 1, Crews: always})
	calls(r, time.Second)
	want := []string{"CSA1, request taxi", "CSA2, request taxi", "Transmission blocked, say again", "CSA1, request taxi", "CSA2, request taxi"}
	if got := texts(*heard); len(got) != len(want) {
		t.Fatalf("heard %q, want %q", got, want)
	}
	h := *heard
	for i, w := range want {
		if h[i].Text != w {
			t.Errorf("%d: %q, want %q", i, h[i].Text, w)
		}
	}
	if !h[1].Blocked || !h[1].At.Equal(t0.Add(time.Second)) || h[0].Blocked {
		t.Errorf("CSA2 over CSA1: blocked %v at %s", h[1].Blocked, h[1].At.Format("15:04:05"))
	}
	if h[2].Intent != IntentTransmissionBlocked || h[2].Pilot || !h[2].At.After(h[0].At.Add(h[0].SpeakingTime())) {
		t.Errorf("the controller's call: %+v", h[2])
	}
	for i := 3; i < 5; i++ {
		if h[i].Blocked || h[i].Params[ParamRepeat] != "1" || !h[i].At.After(h[i-1].At) {
			t.Errorf("%d: said again %+v", i, h[i])
		}
	}
	for _, b := range []*RadioBlocking{nil, {Seed: 1, Crews: func(string) float64 { return 0 }}} {
		r, heard := blockRadio(t0, b)
		calls(r, time.Second)
		h := *heard
		if len(h) != 2 || h[1].Blocked || !h[1].At.After(h[0].At.Add(h[0].SpeakingTime())) {
			t.Errorf("blocking %v: heard %q", b, texts(h))
		}
	}
	r, heard = blockRadio(t0, &RadioBlocking{Seed: 1, Crews: always})
	calls(r, 10*time.Second)
	if h := *heard; len(h) != 2 || h[1].Blocked {
		t.Errorf("after CSA1's call: heard %q", texts(h))
	}
	// Skipped (a staffed station): as without.
	r, heard = blockRadio(t0, &RadioBlocking{Seed: 1, Crews: always, Skip: func(string, Position, string) bool { return true }})
	calls(r, time.Second)
	if h := *heard; len(h) != 2 || h[1].Blocked {
		t.Errorf("skipped: heard %q", texts(h))
	}
}

// TestBlockedController: a taxi clearance blocked for its crew: "Transmission
// blocked, Ruzyne Ground say again, CSA1" (CAP 413 §2.81), the clearance
// again, then the readback. Without blocking the readback follows at once.
func TestBlockedController(t *testing.T) {
	t0 := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	clear := func(r *Radio) {
		c := ClearedTaxiToRunway("CSA1", "24", "", []string{"A", "B"})
		c.At = t0
		r.Transmit("LKPR", c)
	}
	r, heard := blockRadio(t0, &RadioBlocking{Seed: 1, Controller: always, StationOf: func(string, Position) string { return "Ruzyne Ground" }})
	clear(r)
	h := *heard
	if len(h) != 4 {
		t.Fatalf("heard %q", texts(h))
	}
	if h[1].Text != "Transmission blocked, Ruzyne Ground say again, CSA1" || !h[1].Pilot || h[1].Intent != IntentPilotTransmissionBlocked {
		t.Errorf("crew: %+v", h[1])
	}
	if h[2].Text != h[0].Text || h[2].Params[ParamRepeat] != "1" || h[3].Intent != IntentReadback {
		t.Errorf("then %q, %q", h[2].Text, h[3].Text)
	}
	r, heard = blockRadio(t0, nil)
	clear(r)
	if h := *heard; len(h) != 2 || h[1].Intent != IntentReadback {
		t.Errorf("no blocking: heard %q", texts(h))
	}
}

// TestRealismWindows: the night window over midnight, a day window, the
// whole day.
func TestRealismWindows(t *testing.T) {
	from, _ := ParseClock(NoiseNightFrom)
	until, _ := ParseClock(NoiseNightUntil)
	for _, c := range []struct {
		hh, mm int
		in     bool
	}{{21, 59, false}, {22, 0, true}, {23, 30, true}, {0, 0, true}, {5, 59, true}, {6, 0, false}, {12, 0, false}} {
		at := time.Date(2026, 12, 30, c.hh, c.mm, 0, 0, time.UTC)
		if got := InWindow(at, from, until); got != c.in {
			t.Errorf("%02d:%02d: in %v, want %v", c.hh, c.mm, got, c.in)
		}
	}
	if !InWindow(time.Date(2026, 1, 1, 3, 0, 0, 0, time.UTC), 600, 600) || InWindow(time.Date(2026, 1, 1, 3, 0, 0, 0, time.UTC), 600, 900) {
		t.Error("whole day or day window wrong")
	}
	for _, s := range []string{"24:00", "7", "ab:cd", "12:60"} {
		if _, err := ParseClock(s); err == nil {
			t.Errorf("%q read", s)
		}
	}
}
