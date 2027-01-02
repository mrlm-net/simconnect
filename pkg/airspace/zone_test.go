package airspace

import (
	"math"
	"testing"
)

// zoneRecords: a made-up class D control zone of 5 NM round 50N 14E,
// surface to 3,500 ft MSL, a class D terminal area of 15 NM over it from
// 3,500 ft to FL95, a class E area round both and a restricted area on
// the way: only the two class D records are zones.
func zoneRecords() []*Airspace {
	circle := func(id uint64, name string, t BoundaryType, nm, minM, maxM float64, minT AltType) *Airspace {
		d := nm * 1852 / metersPerDeg
		return &Airspace{ID: id, Name: name, Type: t, MinAlt: minM, MaxAlt: maxM, MinAltType: minT, MaxAltType: AltMSL,
			TopLeft: LatLong{Lat: 50 + d, Long: 14 - 2*d}, BottomRight: LatLong{Lat: 50 - d, Long: 14 + 2*d},
			Vectors: []Vector{{Type: VectorOrigin, Lat: 50, Lon: 14}, {Type: VectorCircle, Radius: nm * 1852}}}
	}
	return []*Airspace{
		circle(1, "TEST CTR", ClassD, 5, 0, 1066.8, AltAGL),
		circle(2, "TEST TMA", ClassD, 15, 1066.8, 2895.6, AltMSL),
		circle(3, "TEST CTA", ClassE, 40, 304.8, 2895.6, AltAGL),
		circle(4, "TEST R1", Restricted, 30, 0, 3000, AltAGL),
	}
}

var testAirport = ZoneAirport{ICAO: "XXXX", Lat: 50, Lon: 14, Station: "Test Tower", Frequency: "118.105", Points: []ZonePoint{
	{Name: "WHISKEY", Lat: 50, Lon: 13.87, Entry: true},
	{Name: "ALFA", Lat: 50, Lon: 13.95},
	{Name: "ECHO", Lat: 50, Lon: 14.13, Entry: true},
	{Name: "NOVEMBER", Lat: 50.1, Lon: 14, Entry: true},
}}

// TestZonesStraight: east through the zone at 2,500 ft on a 20 NM track,
// the CTR is entered 5 NM before its centre and left 5 NM after it, by
// WHISKEY and ECHO, with its station, frequency and ceiling; the TMA above
// and the class E and restricted records are not zones.
func TestZonesStraight(t *testing.T) {
	s := NewStore(zoneRecords())
	start := PathPoint{Lat: 50, Lon: 13.7, AltM: 762, GroundM: 300}
	zs, err := s.Zones(Straight(start, 90, 20), []ZoneAirport{{ICAO: "YYYY", Lat: 51, Lon: 14}, testAirport})
	if err != nil {
		t.Fatal(err)
	}
	if len(zs) != 1 {
		t.Fatalf("zones %+v", zs)
	}
	z := zs[0]
	toCentre := distM(start, PathPoint{Lat: 50, Lon: 14})
	r := 5 * 1852.0
	if z.Name != "TEST CTR" || !z.Surface || z.Start || z.Open || z.Airport != "XXXX" || z.Station != "Test Tower" || z.Frequency != "118.105" {
		t.Errorf("zone %+v", z)
	}
	if math.Abs(z.EntryAlongM-(toCentre-r)) > 60 || math.Abs(z.ExitAlongM-(toCentre+r)) > 60 {
		t.Errorf("entry %.0f m, exit %.0f m along; want %.0f and %.0f", z.EntryAlongM, z.ExitAlongM, toCentre-r, toCentre+r)
	}
	sh, _ := s.Shape(z.Airspace)
	if !sh.Contains(z.Entry.Lat, z.Entry.Lon, z.Entry.AltM, z.Entry.GroundM) || sh.Contains(z.Exit.Lat, z.Exit.Lon, z.Exit.AltM, z.Exit.GroundM) {
		t.Errorf("entry %+v should be just inside, exit %+v just outside", z.Entry, z.Exit)
	}
	if math.Abs(z.CeilingM-1066.8) > 0.01 || z.FloorM != 300 {
		t.Errorf("limits %.1f–%.1f m", z.FloorM, z.CeilingM)
	}
	if z.EntryPoint == nil || z.EntryPoint.Name != "WHISKEY" || z.ExitPoint == nil || z.ExitPoint.Name != "ECHO" || len(z.Points) != 4 {
		t.Errorf("points: entry %v exit %v, %d", z.EntryPoint, z.ExitPoint, len(z.Points))
	}
}

// TestZonesLevels: at 4,000 ft the path meets only the terminal area
// (not from the surface); a path from inside the CTR that ends in it is
// Start and Open, without entry or exit points; without airports the
// station is unknown.
func TestZonesLevels(t *testing.T) {
	s := NewStore(zoneRecords())
	zs, _ := s.Zones(Straight(PathPoint{Lat: 50, Lon: 13.5, AltM: 1219, GroundM: 300}, 90, 40), []ZoneAirport{testAirport})
	if len(zs) != 1 || zs[0].Name != "TEST TMA" || zs[0].Surface || zs[0].Start || zs[0].Open {
		t.Fatalf("at 4,000 ft: %+v", zs)
	}
	zs, _ = s.Zones([]PathPoint{{Lat: 50, Lon: 14, AltM: 600, GroundM: 300}, {Lat: 50.02, Lon: 14, AltM: 600, GroundM: 300}}, nil)
	if len(zs) != 1 || !zs[0].Start || !zs[0].Open || zs[0].EntryAlongM != 0 || zs[0].EntryPoint != nil || zs[0].ExitPoint != nil ||
		zs[0].Station != "" || math.Abs(zs[0].ExitAlongM-0.02*metersPerDeg) > 50 {
		t.Errorf("inside: %+v", zs)
	}
}

// TestZonesTwice: a path that leaves the zone and comes back crosses it
// twice; one that climbs out through its ceiling leaves there.
func TestZonesTwice(t *testing.T) {
	s := NewStore(zoneRecords())
	path := []PathPoint{
		{Lat: 50, Lon: 13.8, AltM: 762, GroundM: 300}, {Lat: 50, Lon: 14.2, AltM: 762, GroundM: 300},
		{Lat: 50.03, Lon: 14.2, AltM: 762, GroundM: 300}, {Lat: 50.03, Lon: 13.8, AltM: 762, GroundM: 300},
	}
	zs, _ := s.Zones(path, nil)
	if len(zs) != 2 || zs[0].ID != 1 || zs[1].ID != 1 || zs[1].EntryAlongM <= zs[0].ExitAlongM {
		t.Fatalf("there and back: %+v", zs)
	}
	zs, _ = s.Zones([]PathPoint{{Lat: 50, Lon: 14, AltM: 600, GroundM: 300}, {Lat: 50.04, Lon: 14, AltM: 1500, GroundM: 300}}, nil)
	var ctr *ZoneCrossing
	for i := range zs {
		if zs[i].ID == 1 {
			ctr = &zs[i]
		}
	}
	if ctr == nil || ctr.Open || math.Abs(ctr.Exit.AltM-1066.8) > 2 {
		t.Errorf("climb out: %+v", zs)
	}
}

// TestStraight: 20 NM due north is 20 minutes of latitude, and Ahead is
// Straight at its distance.
func TestStraight(t *testing.T) {
	p := Straight(PathPoint{Lat: 50, Lon: 14, AltM: 600}, 0, 20)
	if len(p) != 2 || math.Abs((p[1].Lat-50)*60-20) > 0.1 || math.Abs(p[1].Lon-14) > 1e-9 || p[1].AltM != 600 {
		t.Errorf("straight %+v", p)
	}
}
