package flight

import "github.com/mrlm-net/simconnect/pkg/systems"

// Standards are the limits Assess judges a flight by. StandardsFor gives
// the preset of an aircraft class; AssessOptions.Standards overrides it
// value by value (a field's zero keeps the preset's, a Skip set to true
// adds to it).
type Standards struct {
	// TaxiKts: the fastest taxi on the ground.
	TaxiKts float64 `json:"taxiKts,omitempty"`
	// RotateRate: the fastest pitch rate in the rotation (°/s).
	RotateRate float64 `json:"rotateRate,omitempty"`
	// SpeedLimitKts below SpeedLimitFt (the 250 kt rule; found 10 kt over).
	SpeedLimitKts float64 `json:"speedLimitKts,omitempty"`
	SpeedLimitFt  float64 `json:"speedLimitFt,omitempty"`
	// BankDeg: airborne bank, minor over it, major over BankMajorDeg;
	// BankLowDeg below 100 ft above the ground (major).
	BankDeg      float64 `json:"bankDeg,omitempty"`
	BankMajorDeg float64 `json:"bankMajorDeg,omitempty"`
	BankLowDeg   float64 `json:"bankLowDeg,omitempty"`
	// GateFt: the stabilised approach gate above the ground; stable is
	// Vapp − StableBelowKts to Vapp + StableAboveKts (or the type's
	// approach band, AssessOptions.VSpeeds) and sinking no more than
	// StableSinkFpm.
	GateFt         float64 `json:"gateFt,omitempty"`
	StableBelowKts float64 `json:"stableBelowKts,omitempty"`
	StableAboveKts float64 `json:"stableAboveKts,omitempty"`
	StableSinkFpm  float64 `json:"stableSinkFpm,omitempty"`

	// Checks left out: the tail strike pitch (lift-off and touchdown), the
	// rotation rate, the gear (up at the gate, late at 1000 ft), the
	// landing flaps at the gate, the speed limit.
	SkipTailstrike   bool `json:"skipTailstrike,omitempty"`
	SkipRotateRate   bool `json:"skipRotateRate,omitempty"`
	SkipGear         bool `json:"skipGear,omitempty"`
	SkipLandingFlaps bool `json:"skipLandingFlaps,omitempty"`
	SkipSpeedLimit   bool `json:"skipSpeedLimit,omitempty"`
}

// AirlineStandards: common airline practice, what Assess has always
// judged by.
var AirlineStandards = Standards{
	TaxiKts:        assessTaxiKts,
	RotateRate:     assessRotateRate,
	SpeedLimitKts:  assessSpeedLimitKts,
	SpeedLimitFt:   assessSpeedLimitFt,
	BankDeg:        assessBank,
	BankMajorDeg:   assessBank + 5,
	BankLowDeg:     assessBankLow,
	GateFt:         500,
	StableBelowKts: assessStableBelowKts,
	StableAboveKts: assessStableAboveKts,
	StableSinkFpm:  assessStableSinkFpm,
}

// GAStandards: a light aircraft in the circuit (systems.ClassGA).
//
// From the Cessna Model 172S Nav III Information Manual (172SPHAUS-03):
// landing flaps "as desired" (section 4, Normal Landing), so the flaps at
// the gate are not judged; fixed gear, so neither is the gear; a tail
// strike and the rotation rate are an airliner's concern (VR 55 KIAS,
// nose lifted, section 4 Normal Takeoff). The approach band, when
// AssessOptions.VSpeeds gives it: 65–75 KIAS flaps up, 60–70 flaps full
// (section 4, Airspeeds for Normal Operation).
//
// Estimates, no source read, override them: the 300 ft gate (VFR gates
// are 300–500 ft above the ground), the 30° circuit bank (major over
// 45°; the manual's normal category limit is 60°, section 2), sinking
// no more than 800 fpm at the gate (a 3° path at 70 kt is about 370
// fpm), Vapp −5/+10 kt without the type's band, and the taxi speed, the
// 10° below 100 ft as the airline's.
var GAStandards = Standards{
	TaxiKts:          assessTaxiKts,
	BankDeg:          30,
	BankMajorDeg:     45,
	BankLowDeg:       assessBankLow,
	GateFt:           300,
	StableBelowKts:   5,
	StableAboveKts:   10,
	StableSinkFpm:    800,
	SkipTailstrike:   true,
	SkipRotateRate:   true,
	SkipGear:         true,
	SkipLandingFlaps: true,
	SkipSpeedLimit:   true,
}

// StandardsFor is class's preset (systems.ClassGA: GAStandards; any
// other, "" too: AirlineStandards).
func StandardsFor(class string) Standards {
	if class == systems.ClassGA {
		return GAStandards
	}
	return AirlineStandards
}

// With is s with over's non-zero values in place of its own.
func (s Standards) With(over Standards) Standards {
	for _, f := range [][2]*float64{
		{&s.TaxiKts, &over.TaxiKts}, {&s.RotateRate, &over.RotateRate},
		{&s.SpeedLimitKts, &over.SpeedLimitKts}, {&s.SpeedLimitFt, &over.SpeedLimitFt},
		{&s.BankDeg, &over.BankDeg}, {&s.BankMajorDeg, &over.BankMajorDeg}, {&s.BankLowDeg, &over.BankLowDeg},
		{&s.GateFt, &over.GateFt}, {&s.StableBelowKts, &over.StableBelowKts},
		{&s.StableAboveKts, &over.StableAboveKts}, {&s.StableSinkFpm, &over.StableSinkFpm},
	} {
		if *f[1] != 0 {
			*f[0] = *f[1]
		}
	}
	s.SkipTailstrike = s.SkipTailstrike || over.SkipTailstrike
	s.SkipRotateRate = s.SkipRotateRate || over.SkipRotateRate
	s.SkipGear = s.SkipGear || over.SkipGear
	s.SkipLandingFlaps = s.SkipLandingFlaps || over.SkipLandingFlaps
	s.SkipSpeedLimit = s.SkipSpeedLimit || over.SkipSpeedLimit
	return s
}

// approachBand is the type's stable speeds at the gate with the flaps at
// index flaps of maxFlaps: flaps up 65–75, landing flaps 60–70 (the C172),
// between the two the widest. ok false: no band known.
func approachBand(v *systems.VSpeeds, flaps, maxFlaps int) (lo, hi float64, ok bool) {
	if v == nil {
		return 0, 0, false
	}
	upOK := v.ApproachFlapsUpMin > 0 && v.ApproachFlapsUpMax > 0
	fullOK := v.ApproachFlapsFullMin > 0 && v.ApproachFlapsFullMax > 0
	switch {
	case flaps <= 0 && upOK:
		return v.ApproachFlapsUpMin, v.ApproachFlapsUpMax, true
	case flaps >= maxFlaps && maxFlaps > 0 && fullOK:
		return v.ApproachFlapsFullMin, v.ApproachFlapsFullMax, true
	case upOK && fullOK:
		return min(v.ApproachFlapsUpMin, v.ApproachFlapsFullMin), max(v.ApproachFlapsUpMax, v.ApproachFlapsFullMax), true
	case upOK:
		return v.ApproachFlapsUpMin, v.ApproachFlapsUpMax, true
	case fullOK:
		return v.ApproachFlapsFullMin, v.ApproachFlapsFullMax, true
	}
	return 0, 0, false
}
