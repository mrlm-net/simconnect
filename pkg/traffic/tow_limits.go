package traffic

import (
	"sort"
	"strings"
)

// towLimitDeg is the nose-gear steering limit while towed or pushed (the
// steering bypass pin in, or the torsion link connected), by type
// designator prefix, the longest match winning: a tow bar on the nose gear
// turns no further off the aircraft axis than this (#102 VECTOR.PRO). Types
// not listed keep TugMaxBarDeg.
//
// Sources (as VECTOR.PRO game/data/tow_steering.json cites them):
//   - Airbus A320 family, ATA 09 towing: ±95° either side of the centreline;
//     the same 95° in the A300-600 AMM 09-11-00.
//   - Boeing 737 towing instructions: beyond 78° the nose gear torsion link
//     must be disconnected, so 78° with the steering bypass in.
var towLimitDeg = map[string]float64{
	"A319": 95, "A19N": 95, "A320": 95, "A20N": 95, "A321": 95, "A21N": 95, "A306": 95,
	"B73": 78, "B37M": 78, "B38M": 78, "B39M": 78,
}

// towLimitKeys: towLimitDeg's keys, longest first.
var towLimitKeys = func() []string {
	k := make([]string, 0, len(towLimitDeg))
	for t := range towLimitDeg {
		k = append(k, t)
	}
	sort.Slice(k, func(i, j int) bool { return len(k[i]) > len(k[j]) || len(k[i]) == len(k[j]) && k[i] < k[j] })
	return k
}()

// TowBarLimitDeg is how far a tow bar on model's nose gear may turn off
// the aircraft axis: its towing steering limit (towLimitDeg) where that is
// tighter than TugMaxBarDeg, else TugMaxBarDeg.
func TowBarLimitDeg(model string) float64 {
	typ := ProfileFor(model).Type
	tokens := append(strings.FieldsFunc(strings.ToUpper(model), func(r rune) bool {
		return (r < 'A' || r > 'Z') && (r < '0' || r > '9')
	}), strings.ToUpper(typ))
	for _, t := range tokens {
		for _, k := range towLimitKeys {
			if t != "" && strings.HasPrefix(t, k) {
				return min(TugMaxBarDeg, towLimitDeg[k])
			}
		}
	}
	return TugMaxBarDeg
}
