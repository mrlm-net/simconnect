package world

import (
	"testing"
	"time"
)

// TestScheduleSeedByHourOfDay (#1763): by default the seed of an hour
// changes with the date; with seedByHourOfDay it is the seed and the hour
// of day only, the same on any date and different from hour to hour.
func TestScheduleSeedByHourOfDay(t *testing.T) {
	at := time.Date(2026, 12, 21, 7, 0, 0, 0, time.UTC)
	s := &scheduler{seed: 42}
	if s.seedAt(at, nil) == s.seedAt(at.AddDate(0, 0, 1), nil) {
		t.Fatal("by default the next day has the same seed: the case is gone")
	}
	s.byHourOfDay = true
	for _, days := range []int{1, 7, 150} {
		if a, b := s.seedAt(at, nil), s.seedAt(at.AddDate(0, 0, days), nil); a != b {
			t.Errorf("%d days on: seed %d, want %d", days, b, a)
		}
	}
	if s.seedAt(at, nil) == s.seedAt(at.Add(time.Hour), nil) {
		t.Error("the next hour has the same seed")
	}
}
