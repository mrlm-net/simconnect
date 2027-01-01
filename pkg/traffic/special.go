package traffic

import (
	"fmt"
	"strings"
	"time"
)

// Special flights (docs/traffic-special.md): VIP movements (a head of
// state's flight; in the UK a "Royal Flight", UK CAA CAP 493 S1 Ch9) and
// military movements (formations, fast jets crossing the zone; CAP 493 S1
// Ch4 §15, CAP 413 §2.38–§2.44 and §10.54). The rules and words are here;
// world/specialops.go runs them. Numbers marked estimate have no source.

// SpecialMode is how special flights come: off, only those a host asks
// for (scripted), or at random by the level with the host's on top.
type SpecialMode string

const (
	// SpecialOff: none, the traffic as without them ("" is off too).
	SpecialOff SpecialMode = "off"
	// SpecialScripted: only the movements the host asks for.
	SpecialScripted SpecialMode = "scripted"
	// SpecialRandom: movements at random by the level, the same for the
	// same seed; the host's on top.
	SpecialRandom SpecialMode = "random"
)

// Active reports a mode that does something.
func (m SpecialMode) Active() bool { return m == SpecialScripted || m == SpecialRandom }

// ParseSpecialMode reads a mode by its name ("" off).
func ParseSpecialMode(s string) (SpecialMode, error) {
	switch m := SpecialMode(strings.TrimSpace(s)); m {
	case "", SpecialOff:
		return SpecialOff, nil
	case SpecialScripted, SpecialRandom:
		return m, nil
	}
	return SpecialOff, fmt.Errorf("traffic: special ops mode %q: off, scripted or random", s)
}

// The special flights' priority categories (CAP 493 S1 Ch4 §10C.1 Table
// 2, A highest): an emergency A; Royal Flights and flights carrying
// visiting Heads of State C; heads of government D. A VIP movement is
// sequenced with priority, ahead of normal flights, after an emergency.
const (
	PriorityEmergency = "A"
	PriorityVIP       = "C"
)

// The temporary control zone around a VIP's aerodrome (CAS-T, CAP 493 S1
// Ch9 §2A.2 (1)): from 15 minutes before until 30 minutes after its ETA
// (inbound) or ETD (outbound). Reported with each VIP movement; the
// traffic itself is kept off the VIP's runway by VIPRunwayWindow.
const (
	VIPZoneBefore = 15 * time.Minute
	VIPZoneAfter  = 30 * time.Minute
)

// VIPRunwayWindow is how long before and after a VIP's landing or take-off
// no other movement is on its runway, by level (estimate: CAP 493 asks for
// the zone, not a runway window; a short one keeps the delays small).
func VIPRunwayWindow(l WxLevel) (before, after time.Duration) {
	switch l {
	case WxFun:
		return 2 * time.Minute, 2 * time.Minute
	case WxSimulation:
		return 5 * time.Minute, 5 * time.Minute
	}
	return 3 * time.Minute, 3 * time.Minute
}

// SpecialEvery is the mean time between random movements of a kind
// ("vip" or "military") at the level (estimates).
func SpecialEvery(kind string, l WxLevel) time.Duration {
	m := map[WxLevel][2]time.Duration{
		WxFun:        {40 * time.Minute, 20 * time.Minute},
		WxStandard:   {90 * time.Minute, 45 * time.Minute},
		WxSimulation: {180 * time.Minute, 90 * time.Minute},
	}[l]
	if m[0] == 0 {
		m = [2]time.Duration{90 * time.Minute, 45 * time.Minute}
	}
	if kind == "military" {
		return m[1]
	}
	return m[0]
}

// SpecialRoll is a number in [0, 1) from the seed, a key and n: the same
// for the same three.
func SpecialRoll(seed uint64, key string, n int) float64 {
	return realismRand(seed, "special "+key, n)
}

// SpecialReason is said as the reason for a delay a VIP movement causes
// ("expect 3 minutes delay due special flight"; the wording is ours, CAP
// 413 §4.11 gives the reason after "due", §7.17 asks for it where it is
// not self-evident). CrossingReason: a take-off held for a fast jet
// crossing (estimate).
const (
	SpecialReason  = "special flight"
	CrossingReason = "crossing traffic"
)

// FastJetKts is a military fast jet's ground speed crossing the area
// (estimate; CAP 413 §2.38: above 250 kt below FL100 is for exempted
// fast jets). FastJetVSFpm: its climb or descent when it changes level
// (estimate).
const (
	FastJetKts   = 420.0
	FastJetVSFpm = 4000.0
)

// FastJetStandIn is the type a military fast jet landing or departing is
// flown as when no military model is installed: a light business jet of
// about its size (estimate). VIPType: a VIP flight's type by default (an
// airliner's corporate version, ACJ or BBJ, where one is installed).
const (
	FastJetStandIn = "C25C"
	VIPType        = "A319"
)

// FormationMax is the most aircraft a formation of ours has (estimate).
const FormationMax = 8

// FormationNM is how far a formation keeps its elements from its leader
// (CAP 493 S1 Ch4 §15A.1 Table 3: military aircraft 1 NM laterally and
// longitudinally, within 100 ft vertically, in class A/C/D): it is one
// unit for separation within it.
const FormationNM = 1.0

// stateDesignators: by ICAO region, an air force's designator in
// telephony.tsv, for a VIP or military call sign (the designator and its
// telephony are real; which serves an airport is by its country).
var stateDesignators = map[string]string{
	"LK": "CEF", "ED": "GAF", "ET": "GAF", "LF": "FAF", "EG": "RFR", "LH": "HUF", "LD": "HRZ",
	"LI": "IAM", "LG": "HAF", "LT": "HVK", "EK": "DAF", "EF": "FNF", "EB": "BAF", "LP": "AFP",
	"LE": "AME", "EE": "EEF", "EV": "LAF", "EP": "PLF", "ES": "SVF", "EH": "NAF", "LS": "SUI",
}

// StateDesignator is the air force designator of airport icao's country
// ("LKPR" → "CEF", CZECH AIR FORCE); "" none known.
func StateDesignator(icao string) string {
	if len(icao) < 2 {
		return ""
	}
	d := stateDesignators[strings.ToUpper(icao[:2])]
	if _, _, ok := Telephony(d); !ok {
		return ""
	}
	return d
}

// SpecialCallsign is a VIP or military call sign at icao: the country's
// air force designator and a number ("CEF001" for a VIP, "CEF21" for a
// military flight); "" none known.
func SpecialCallsign(icao string, vip bool, n int) string {
	d := StateDesignator(icao)
	if d == "" {
		return ""
	}
	if vip {
		return fmt.Sprintf("%s%03d", d, 1+n%999)
	}
	return fmt.Sprintf("%s%d", d, 11+n%89)
}

// SpecialModel is the installed title a special flight of type typ flies
// as: for a VIP one named VIP, BBJ or ACJ of its size, for a military one
// named MILITARY or AIR FORCE of its size (those the timetable never
// takes, skipModel), else the type's generic model (ModelsFor). fallback
// says which: "" the special model, "generic" the type's, "type" none
// installed (the designator itself, as offline).
func SpecialModel(models []string, typ string, vip bool) (title, fallback string) {
	want := ProfileFor(typ)
	var tokens []string
	if vip {
		tokens = []string{"VIP", "BBJ", "ACJ"}
	} else {
		tokens = []string{"MILITARY", "AIRFORCE"}
	}
	best, bestRank := "", 3
	for _, t := range models {
		if ModelNever(t) {
			continue
		}
		u := strings.ToUpper(t)
		hit := strings.Contains(u, "AIR FORCE") && !vip
		for _, w := range modelTokens(t) {
			for _, k := range tokens {
				hit = hit || w == k
			}
		}
		if !hit {
			continue
		}
		p := ProfileFor(t)
		rank := 2
		switch {
		case p.Type != "" && p.Type == want.Type:
			rank = 0
		case p.Type != "" && p.ICAOCode == want.ICAOCode && p.Category == want.Category:
			rank = 1
		}
		if rank < bestRank || rank == bestRank && t < best {
			best, bestRank = t, rank
		}
	}
	if best != "" && bestRank < 2 {
		return best, ""
	}
	if m := ModelsFor(models, "", "", typ, 1); len(m) > 0 {
		return m[0], "generic"
	}
	return typ, "type"
}
