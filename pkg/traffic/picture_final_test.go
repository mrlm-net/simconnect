package traffic

import (
	"testing"
	"time"
)

// A light aircraft on a short final descends slower than ProfileEnterFpm
// (3 degrees at 60 kt, about 320 fpm): an approach to the airport, not
// en route at no airport (TFFJ: the user's C172 at 107 ft on final, its
// pair with ours not the tower's, the conflict watch firing).
func TestPicturePhaseSlowFinal(t *testing.T) {
	p, _ := phasePicture(t)
	now := time.Now()
	final := offsetHeading(pictureLKPR.Position, 64, 2*1852)
	var obs []Observation
	for i := range 16 {
		alt := 2000 - 11*float64(i) // 330 fpm down, a scan every 2 s
		obs = append(obs, Observation{Position: final, AltFt: alt, AGLFt: alt - 1200, VSFpm: -330})
	}
	if a := observeTrack(p, now, obs); a.Phase != PhaseApproach || a.Airport != "LKPR" {
		t.Errorf("slow descent on a short final: %s at %q, want approach at LKPR", a.Phase, a.Airport)
	}
	// Level low by the field (a circuit): not an approach.
	p, _ = phasePicture(t)
	obs = nil
	for range 16 {
		obs = append(obs, Observation{Position: final, AltFt: 2200, AGLFt: 1000})
	}
	if a := observeTrack(p, now, obs); a.Phase == PhaseApproach {
		t.Errorf("level low by the field: %s, want not approach", a.Phase)
	}
}
