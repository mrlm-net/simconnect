package traffic

import (
	"reflect"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
)

// TestParkedSameDay (#1763): with SameDay the same seed draws the same
// aircraft at the same local hour on any date; another seed others. Without
// it, the date still changes them.
func TestParkedSameDay(t *testing.T) {
	g := lkprGraph(t)
	cfg, o := DefaultScheduleConfig(), DefaultParkedOptions()
	if reflect.DeepEqual(ParkedAt(g, cfg, o, nil, parkedNight), ParkedAt(g, cfg, o, nil, parkedNight.Add(24*time.Hour))) {
		t.Fatal("the next day drew the same aircraft by the date: the case is gone")
	}
	o.SameDay = true
	a := ParkedAt(g, cfg, o, nil, parkedNight)
	if len(a) == 0 {
		t.Fatal("no aircraft parked at LKPR at night")
	}
	// The same local hour: 150 days on is summer time, an hour earlier in UTC.
	ref := airport.LatLon{Lat: g.Layout.Latitude, Lon: g.Layout.Longitude}
	want := LocalHour(g.Layout.ICAO, ref, parkedNight)
	for _, days := range []int{1, 2, 31, 150} {
		at := parkedNight.AddDate(0, 0, days)
		for h := -2; h <= 2 && LocalHour(g.Layout.ICAO, ref, at) != want; h++ {
			at = parkedNight.AddDate(0, 0, days).Add(time.Duration(h) * time.Hour)
		}
		if b := ParkedAt(g, cfg, o, nil, at); !reflect.DeepEqual(a, b) {
			t.Errorf("%d days on: other aircraft drawn", days)
		}
	}
	o.Seed = 7
	if reflect.DeepEqual(a, ParkedAt(g, cfg, o, nil, parkedNight)) {
		t.Error("another seed drew the same aircraft")
	}
}
