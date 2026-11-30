package traffic

import (
	"math"
	"strings"
)

// tugGearAlias: types with no gear geometry of their own (no FSLTL
// flight_model.cfg: stock models are encrypted) whose tug takes a measured
// sibling's gear (the user, #495, 2026-11-29). For the tug only: the
// ground mover keeps gearFor (moverGear).
var tugGearAlias = map[string]string{
	"B38M": "B738", "B39M": "B738",
	"E175": "E190", "E195": "E190",
	"CRJ9": "CRJ7",
}

// tugGearFor is the gear geometry the tug of model goes by: gearFor, else
// the tugGearAlias sibling of the type a token of the title starts with
// (FSLTL_B38M_RYR, CRJ900). Not by the type ProfileFor resolves: its
// profiles match wider (CRJ9 takes every CRJ, the CRJ200 too; E195 the
// E295), and the alias is for these types only.
func tugGearFor(model string) (gearGeom, bool) {
	if g, ok := gearFor(model); ok {
		return g, true
	}
	tokens := strings.FieldsFunc(strings.ToUpper(model), func(r rune) bool {
		return (r < 'A' || r > 'Z') && (r < '0' || r > '9')
	})
	for _, t := range tokens {
		for k, sib := range tugGearAlias {
			if strings.HasPrefix(t, k) {
				return gearGeometry[sib], true
			}
		}
	}
	return gearGeom{}, false
}

// tugBox is a tug model's rest-pose footprint in its own frame (metres):
// +z along its heading, +x to its left (the GSX models' SX side).
type tugBox struct{ xLo, xHi, zLo, zHi float64 }

// tugModelBox: the footprints of the one-piece tugs, every mesh node of the
// LOD0 glTF with the node transforms applied to its POSITION accessor's
// min and max (GSX Pro SimObjects/GroundVehicles/<folder>/model.*/<name>.gltf,
// MyCrew Tug from mycrew-ground-vehicles MyCrew_Tug/model/TUG_LOD0.gltf;
// read 2026-11-29). Whole boxes, loose parts included (TPX_200's chain
// reaches z 2.34). The stick tugs are left out: their rest pose hangs the
// tug across the bar (tug_bar.go), and the tug stands ahead of its hook.
var tugModelBox = map[string]tugBox{
	DefaultTugTitle:    {-2.35, 2.35, -5.17, 4.16},
	"FSDT_TPX_100_E":   {-1.35, 1.35, -7.36, -0.63},
	"FSDT_TPX_200":     {-3.33, 1.74, -7.56, 2.34},
	"FSDT_TPX_500_MTS": {-3.12, 3.03, -10.71, 0.27},
	TugMediumTitle:     {-1.35, 1.35, -5.03, -1.60},
	TugSmallTitle:      {-2.00, 2.00, -5.85, -1.81},
	"MyCrew Tug":       {-1.15, 1.17, -2.33, 2.60},
}

// tugReachBehindWheel is how far tug title reaches behind the nose wheel
// it is on, toward the main gear: its footprint (tugModelBox) placed at
// TugAheadFor (else TugAheadMeters), facing the aircraft, swung by the bar
// up to TugMaxBarDeg either way. False for a tug with no footprint.
func tugReachBehindWheel(title string) (float64, bool) {
	b, ok := tugModelBox[title]
	if !ok {
		return 0, false
	}
	ahead := TugAheadMeters
	if a, ok := TugAheadFor(title); ok {
		ahead = a
	}
	reach := math.Inf(-1)
	for d := -TugMaxBarDeg; d <= TugMaxBarDeg; d++ {
		s, c := math.Sincos(d * math.Pi / 180)
		for _, z := range []float64{b.zLo, b.zHi} {
			for _, x := range []float64{b.xLo, b.xHi} {
				reach = math.Max(reach, (z-ahead)*c+x*s)
			}
		}
	}
	return reach, true
}

// tugFitsModel reports that tug title stays short of model's main gear
// (tugReachBehindWheel against its wheelbase: tugGearFor, else the
// profile's); true when either is not known.
func tugFitsModel(title, model string) bool {
	reach, ok := tugReachBehindWheel(title)
	if !ok {
		return true
	}
	wb := ProfileFor(model).Motion.WheelbaseMeters
	if g, ok := tugGearFor(model); ok {
		wb = g.NoseM + g.MainM
	}
	return wb <= 0 || reach < wb
}
