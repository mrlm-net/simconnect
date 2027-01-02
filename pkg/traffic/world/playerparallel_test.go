package world

import (
	"testing"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
)

// parallelLayout: 09/27 (1000 m), 09L/27R 200 m north of it, closer than
// nav.ParallelSegregatedM, and 08/26 1000 m north, wider.
func parallelLayout() *airport.Layout {
	mk := func(p, s string, northM float64) airport.Runway {
		la, lo := calc.DisplaceByHeading(50, 14, 0, northM)
		wLa, wLo := calc.DisplaceByHeading(la, lo, 270, 500)
		eLa, eLo := calc.DisplaceByHeading(la, lo, 90, 500)
		return airport.Runway{Center: airport.LatLon{Lat: la, Lon: lo}, Heading: 90, Length: 1000, Width: 30,
			Primary:   airport.RunwayEnd{Name: p, Heading: 90, Threshold: airport.LatLon{Lat: wLa, Lon: wLo}},
			Secondary: airport.RunwayEnd{Name: s, Heading: 270, Threshold: airport.LatLon{Lat: eLa, Lon: eLo}}}
	}
	return &airport.Layout{ICAO: "ZZPA", Latitude: 50, Longitude: 14,
		Runways: []airport.Runway{mk("09", "27", 0), mk("09L", "27R", 200), mk("08", "26", 1000)}}
}

// TestPlayerCloseParallelHolds: the user aircraft on a close parallel holds
// our take-offs (its final: not our landings) as one of ours would (#1561):
// on a 2 NM final to 27R, below 100 ft short of it, rolling on it, cleared for take-off, climbing
// out 1 NM past its far end; not lined up without a take-off clearance,
// not off the runway, not 4 NM out past it, and never on a parallel
// 1000 m away (LOWI, offline: OKLUX off 26 beside the player landing on
// the grass 26R, 0.1 NM).
func TestPlayerCloseParallelHolds(t *testing.T) {
	l := parallelLayout()
	layout := func(string) *airport.Layout { return l }
	_, e27R, _ := l.RunwayEnd("27R")
	at := func(along, north float64) airport.LatLon { // m along 27R from its threshold, north of it
		la, lo := calc.DisplaceByHeading(e27R.Threshold.Lat, e27R.Threshold.Lon, 270, along)
		la, lo = calc.DisplaceByHeading(la, lo, 0, north)
		return airport.LatLon{Lat: la, Lon: lo}
	}
	cases := []struct {
		name          string
		p             *PlayerClearance
		pos           airport.LatLon
		agl, kts      float64
		gnd           bool
		takeoff, land bool // held on 09/27
	}{
		{"2 NM final", &PlayerClearance{ICAO: "ZZPA", Runway: "27R", Phase: PlayerLanding}, at(-2*1852, 0), 640, 65, false, true, false},
		{"50 ft, short of the threshold", &PlayerClearance{ICAO: "ZZPA", Runway: "27R", Phase: PlayerLanding}, at(-150, 0), 50, 60, false, true, false},
		{"rolling", nil, at(300, 0), 0, 50, true, true, true},
		{"landed, off the runway", &PlayerClearance{ICAO: "ZZPA", Runway: "27R", Phase: PlayerVacated}, at(800, 60), 0, 5, true, false, false},
		{"lined up, no take-off clearance", &PlayerClearance{ICAO: "ZZPA", Runway: "27R", Phase: PlayerLineUp}, at(10, 0), 0, 0, true, false, false},
		{"cleared for take-off", &PlayerClearance{ICAO: "ZZPA", Runway: "27R", Phase: PlayerTakeoff}, at(10, 0), 0, 0, true, true, true},
		{"climbing out 1 NM past", nil, at(1000+1852, 0), 700, 75, false, true, true},
		{"4 NM past", nil, at(1000+4*1852, 0), 1500, 75, false, false, false},
	}
	for _, c := range cases {
		ua := userAt(c.pos, 270, c.agl, c.kts, c.gnd)
		uses := playerCrossUses(c.p, ua, []string{"ZZPA"}, layout)
		if got := crossBlocked(l, "09/27", uses, true) != ""; got != c.takeoff {
			t.Errorf("%s: take-off on 27 held %v, want %v (%+v)", c.name, got, c.takeoff, uses)
		}
		if got := crossBlocked(l, "09/27", uses, false) != ""; got != c.land {
			t.Errorf("%s: landing on 27 held %v, want %v (%+v)", c.name, got, c.land, uses)
		}
		if by := crossBlocked(l, "08/26", uses, true); by != "" {
			t.Errorf("%s: take-off on 26, 1000 m away, held by %s", c.name, by)
		}
		if by := crossBlocked(l, "09L/27R", uses, true); by != "" {
			t.Errorf("%s: its own runway held by %s (its own rules)", c.name, by)
		}
	}
}
