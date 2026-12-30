package traffic

import (
	"fmt"
	"hash/fnv"
	"math"
	"math/rand/v2"
	"strings"
	"time"
)

// Ground disruptions (weather and real-life operations, step 5): what
// stops a runway for a while besides the weather. A runway is inspected
// after a rejected take-off (UK CAA CAP 493 S2 Ch1 §30.2) or debris
// reported on it, the inspection vehicle entering and vacating it in UK
// CAA CAP 413's words (§4.133, §4.134); birds on or near the runway are
// passed to the crews as essential aerodrome information (CAP 493 S2 Ch1,
// "Essential Aerodrome Information" item (8); CAP 413 §4.69) and their
// dispersal stops the runway briefly. The World keeps the operator's
// settings (world.GroundOps); the rules and the words are here. Numbers
// no source read gives are marked "estimate".

// GroundMode says where the ground disruptions come from.
type GroundMode string

const (
	// GroundOff: none, the traffic as without them (the zero value: ""
	// is off too).
	GroundOff GroundMode = "off"
	// GroundScripted: only what the host sets or reports (events, the
	// API) and the rejected take-offs.
	GroundScripted GroundMode = "scripted"
	// GroundRandom: scripted, and debris, birds and returns to stand
	// generated at each airport by the level, the same for the same seed.
	GroundRandom GroundMode = "random"
)

// Active reports a mode that does something.
func (m GroundMode) Active() bool { return m == GroundScripted || m == GroundRandom }

// ParseGroundMode reads a mode by its name ("" off).
func ParseGroundMode(s string) (GroundMode, error) {
	switch m := GroundMode(strings.TrimSpace(s)); m {
	case "", GroundOff:
		return GroundOff, nil
	case GroundScripted, GroundRandom:
		return m, nil
	}
	return GroundOff, fmt.Errorf("traffic: ground mode %q: off, scripted or random", s)
}

// GroundKind is a ground disruption's kind.
type GroundKind string

const (
	// GroundInspection: the runway inspected (CAP 493 S2 Ch1 §30.2), held
	// until the vehicle reports it vacated.
	GroundInspection GroundKind = "inspection"
	// GroundDebris: debris (FOD) reported on the runway: take-offs below
	// GroundTakeoffCancelKts stopped, the runway held and inspected, the
	// debris found and removed.
	GroundDebris GroundKind = "debris"
	// GroundBirds: a flock of birds by the runway: a caution to each crew
	// before its take-off or landing clearance, the runway held while
	// they are dispersed.
	GroundBirds GroundKind = "birds"
	// GroundReturn: a departure of ours taxiing asks to return to its
	// stand (a technical problem; the reason not modelled): held, then
	// taxied back to its stand or another, its departure ended.
	GroundReturn GroundKind = "return"
)

// ParseGroundKind reads a kind by its name ("fod" is debris).
func ParseGroundKind(s string) (GroundKind, error) {
	switch k := GroundKind(strings.ToLower(strings.TrimSpace(s))); k {
	case GroundInspection, GroundDebris, GroundBirds, GroundReturn:
		return k, nil
	case "fod":
		return GroundDebris, nil
	}
	return "", fmt.Errorf("traffic: ground event %q: inspection, debris, birds or return", s)
}

// GroundEvent is one disruption: scripted (world.GroundOps.Events, at
// AtMin minutes after the config is set) or generated (GenerateGround).
type GroundEvent struct {
	Kind GroundKind `json:"kind"`
	ICAO string     `json:"icao"`
	// Runway: the runway ("06/24") or one of its ends ("24"); "" the
	// runway in use for departures when it comes.
	Runway string  `json:"runway,omitempty"`
	AtMin  float64 `json:"atMin,omitempty"`
	// Side: birds, where of the runway as said ("north"); "" one drawn
	// from the runway's heading.
	Side string `json:"side,omitempty"`
	// Debris: an inspection, debris found on it.
	Debris bool `json:"debris,omitempty"`
	// Tail: a return, the departure's call sign; "" one of ours taxiing
	// there, drawn.
	Tail string `json:"tail,omitempty"`
}

// GroundTakeoffCancelKts: debris reported, a take-off rolling slower is
// stopped, a faster one goes on. CAP 493 S2 Ch1 §16.4: above about 80 kt
// a take-off clearance "should normally only be cancelled if there is a
// serious risk of collision ... or if substantial debris is observed or
// reported on the runway in a location likely to result in damage to the
// aircraft". Debris reported is not taken as known to be substantial (the
// project's reading: a report says nothing of its size).
const GroundTakeoffCancelKts = 80.0

// GroundLevel is the numbers of one level (all estimates: no source read
// gives how long an inspection takes nor how often debris, birds or a
// return to stand are met).
type GroundLevel struct {
	// Inspection: the vehicle on the runway; DebrisExtra more when it
	// finds debris (removed).
	Inspection, DebrisExtra time.Duration
	// DebrisShare: the share of inspections after a rejected take-off
	// that find debris.
	DebrisShare float64
	// DebrisPerHour, BirdsPerHour, ReturnsPerHour: generated
	// (GroundRandom) at each airport.
	DebrisPerHour, BirdsPerHour, ReturnsPerHour float64
	// BirdsFor: a flock reported stands this long (the cautions);
	// Dispersal: the runway held this long from the report (0 none).
	BirdsFor, Dispersal time.Duration
}

// groundLevels are the levels' numbers (estimates).
var groundLevels = map[WxLevel]GroundLevel{
	WxFun:        {Inspection: 3 * time.Minute, DebrisExtra: 2 * time.Minute, DebrisShare: 0, DebrisPerHour: 0, BirdsPerHour: 0.2, ReturnsPerHour: 0, BirdsFor: 15 * time.Minute, Dispersal: 0},
	WxStandard:   {Inspection: 5 * time.Minute, DebrisExtra: 4 * time.Minute, DebrisShare: 0.2, DebrisPerHour: 0.1, BirdsPerHour: 0.3, ReturnsPerHour: 0.05, BirdsFor: 20 * time.Minute, Dispersal: time.Minute},
	WxSimulation: {Inspection: 8 * time.Minute, DebrisExtra: 6 * time.Minute, DebrisShare: 0.35, DebrisPerHour: 0.25, BirdsPerHour: 0.5, ReturnsPerHour: 0.1, BirdsFor: 30 * time.Minute, Dispersal: 2 * time.Minute},
}

// GroundLevelOf is level's numbers ("" standard).
func GroundLevelOf(level WxLevel) GroundLevel {
	if l, ok := groundLevels[level]; ok {
		return l
	}
	return groundLevels[WxStandard]
}

// GroundInspectAfter: the vehicle asks to enter the runway this long after
// it is free of aircraft (estimate: its drive to the holding point).
const GroundInspectAfter = 45 * time.Second

// GroundDebrisFound reports whether the inspection n of runway at icao
// (n from 0) finds debris, share of them, the same for the same seed.
func GroundDebrisFound(seed uint64, icao, runway string, n int, share float64) bool {
	if share <= 0 {
		return false
	}
	h := fnv.New64a()
	fmt.Fprintf(h, "%s %s %d", strings.ToUpper(icao), strings.ToUpper(runway), n)
	return rand.New(rand.NewPCG(seed, h.Sum64())).Float64() < share
}

// GenerateGround is the debris and birds of hour (from 0) at icao for
// GroundRandom, at debrisPerHour and birdsPerHour (each minute a draw),
// AtMin from the hour's start, in order; the same seed, the same events.
// The runway is the one in use when each comes ("").
func GenerateGround(seed uint64, icao string, hour int, debrisPerHour, birdsPerHour float64) []GroundEvent {
	h := fnv.New64a()
	fmt.Fprintf(h, "ground %s %d", strings.ToUpper(icao), hour)
	r := rand.New(rand.NewPCG(seed, h.Sum64()))
	var out []GroundEvent
	for m := range 60 {
		d, b := r.Float64(), r.Float64()
		at := float64(hour*60 + m)
		if d < debrisPerHour/60 {
			out = append(out, GroundEvent{Kind: GroundDebris, ICAO: strings.ToUpper(icao), AtMin: at})
		}
		if b < birdsPerHour/60 {
			out = append(out, GroundEvent{Kind: GroundBirds, ICAO: strings.ToUpper(icao), AtMin: at})
		}
	}
	return out
}

// GenerateReturns is the returns to stand of hour (from 0) at icao for
// GroundRandom, at perHour (each minute a draw, a stream of its own: the
// debris and birds of GenerateGround as without it), AtMin from the
// hour's start; the same seed, the same events. Which departure asks is
// drawn when each comes (Tail "").
func GenerateReturns(seed uint64, icao string, hour int, perHour float64) []GroundEvent {
	if perHour <= 0 {
		return nil
	}
	h := fnv.New64a()
	fmt.Fprintf(h, "ground return %s %d", strings.ToUpper(icao), hour)
	r := rand.New(rand.NewPCG(seed, h.Sum64()))
	var out []GroundEvent
	for m := range 60 {
		if r.Float64() < perHour/60 {
			out = append(out, GroundEvent{Kind: GroundReturn, ICAO: strings.ToUpper(icao), AtMin: float64(hour*60 + m)})
		}
	}
	return out
}

// GroundReturnPick is which of n departures taxiing at icao asks to return
// (the return n so far there), the same for the same seed.
func GroundReturnPick(seed uint64, icao string, count, n int) int {
	if n <= 1 {
		return 0
	}
	h := fnv.New64a()
	fmt.Fprintf(h, "return %s %d", strings.ToUpper(icao), count)
	return rand.New(rand.NewPCG(seed, h.Sum64())).IntN(n)
}

// compass8 are the eight points of the compass as said.
var compass8 = [...]string{"north", "north-east", "east", "south-east", "south", "south-west", "west", "north-west"}

// CompassSide is a true bearing as a point of the compass ("north", "south-
// east").
func CompassSide(trueDeg float64) string {
	i := int(math.Floor(math.Mod(math.Mod(trueDeg, 360)+360+22.5, 360) / 45))
	return compass8[i%8]
}

// GroundBirdsSide is the side of a runway of heading trueDeg a flock is
// drawn on (to its left or right, as a point of the compass), the same for
// the same seed and n.
func GroundBirdsSide(seed uint64, icao string, n int, trueDeg float64) string {
	h := fnv.New64a()
	fmt.Fprintf(h, "birds %s %d", strings.ToUpper(icao), n)
	off := 90.0
	if rand.New(rand.NewPCG(seed, h.Sum64())).IntN(2) == 0 {
		off = -90
	}
	return CompassSide(trueDeg + off)
}
