package nav

import (
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
)

// Defaults for RunwayLimits.
const (
	DefaultMaxTailwindKts  = 5
	DefaultMaxCrosswindKts = 25
)

// Approach hints of RunwayUse.Approach.
const (
	ApproachILS    = "ILS"
	ApproachVisual = "visual/RNAV"
)

// VisualApproachVisibilityM and VisualApproachCeilingFt: below either an
// airport advertises the ILS (ApproachFor), and no crew asks for a visual
// approach (pkg/traffic/world). One pair for both, so the ATIS never
// advertises a visual approach no crew would ask for (#1526). Chosen
// figures, not book values: the SERA.5005(b) VFR control-zone minima
// (5 km, 1500 ft, pkg/traffic ControlZoneVisibilityM) decide whether VFR
// may fly, not which approach IFR arrivals expect.
const (
	VisualApproachVisibilityM = 8000
	VisualApproachCeilingFt   = 3000
)

// RunwayLimits are an airport's rules for choosing the runway in use.
type RunwayLimits struct {
	// MaxTailwindKts is the most tailwind a runway end may have, gusts
	// included; 0 means DefaultMaxTailwindKts, a negative value no tailwind.
	MaxTailwindKts float64
	// MaxCrosswindKts is the most crosswind, gusts included; 0 means
	// DefaultMaxCrosswindKts.
	MaxCrosswindKts float64
	// Preferred are the preferential runway ends in order, e.g. "24", "06"
	// at LKPR. The first one within the wind limits is used even when
	// another end has more headwind, as preferential runway systems do.
	Preferred []string
	// PreferredArrival, when set, replaces Preferred for arrivals.
	PreferredArrival []string
	// MinLengthM leaves out shorter runways.
	MinLengthM float64
	// Parallel is how parallel runways are used together: ParallelAuto
	// (0) the most their spacing allows (ParallelModeFor), ParallelNone one
	// runway, or a mode the airport uses (never more than the spacing
	// allows).
	Parallel ParallelMode
	// ThresholdEntry, when set, tells whether a runway end can be entered
	// at its take-off threshold, without backtracking (airport.Graph's
	// ThresholdEntry). Parallels in use together where one can and the
	// other cannot are segregated: departures on the one with the entry,
	// arrivals on the other.
	ThresholdEntry func(end string) bool `json:"-"`
	// Closed are runways out of use (works, a NOTAM): by name ("06/24") or
	// either end ("24"). They are never chosen, and a configuration held
	// through wind shifts that uses one changes at once.
	Closed []string `json:"closed,omitempty"`
	// ChangeNow: the choice is a supervisor's, not the wind's (a runway made
	// the one in use): a RunwaySelector changes to it at its next Ready
	// moment, without waiting ChangeAfter for the wind to settle (live,
	// LKPR: 24 made the runway in use, changed to ten minutes later).
	ChangeNow bool `json:"changeNow,omitempty"`
	// Served, when set, tells whether the field's traffic can use a runway
	// end as published (a SID off it, a STAR or an approach to it). Among
	// the ends within the wind limits, served ones are chosen first: a field
	// whose procedures serve only 10 uses 10 in a 5 kt tailwind rather than
	// 28, where every IFR departure would be refused (VECTOR.PRO #98,
	// TNCM). With none served within limits the choice is as without it.
	Served func(end string) bool `json:"-"`
	// NoiseDeparture and NoiseArrival are runway ends nominated for noise
	// abatement now (UK CAA CAP 493 S2 Ch1 §23A.1), in order, for
	// departures and for arrivals: chosen before Preferred while their
	// crosswind and tailwind, gusts included, are within
	// NoiseMaxCrosswindKts and NoiseMaxTailwindKts (§23A.3). Out of those,
	// noise is not a factor: the choice is as without them, by Preferred and
	// the wind limits above, which they never change. Nil: none.
	NoiseDeparture []string `json:"noiseDeparture,omitempty"`
	NoiseArrival   []string `json:"noiseArrival,omitempty"`
	// NoiseMaxCrosswindKts and NoiseMaxTailwindKts: 0 means
	// DefaultNoiseMaxCrosswindKts and DefaultNoiseMaxTailwindKts.
	NoiseMaxCrosswindKts float64 `json:"noiseMaxCrosswindKts,omitempty"`
	NoiseMaxTailwindKts  float64 `json:"noiseMaxTailwindKts,omitempty"`
}

// The wind beyond which noise abatement is not the determining factor in
// choosing the runway (UK CAA CAP 493 S2 Ch1 §23A.3: "the crosswind
// component, including gusts, exceeds 15 kt, or the tailwind component,
// including gusts, exceeds 5 kt").
const (
	DefaultNoiseMaxCrosswindKts = 15
	DefaultNoiseMaxTailwindKts  = 5
)

// noiseSentinel is a preferred end no runway has: arrivals with no
// preference of their own while departures have one (PreferredArrival
// empty falls back to Preferred).
const noiseSentinel = "-"

// NoiseWithin reports whether end e is within the noise limits of lim in
// w, gusts included (§23A.3).
func (lim RunwayLimits) NoiseWithin(e airport.RunwayEnd, w Weather) bool {
	maxX, maxT := lim.NoiseMaxCrosswindKts, lim.NoiseMaxTailwindKts
	if maxX <= 0 {
		maxX = DefaultNoiseMaxCrosswindKts
	}
	if maxT <= 0 {
		maxT = DefaultNoiseMaxTailwindKts
	}
	g := w
	g.WindKts = max(w.WindKts, w.GustKts)
	h, x := g.Components(e.Heading)
	return -h <= maxT+1e-9 && x <= maxX+1e-9
}

// noiseFolded is lim with its noise ends within the noise limits in w put
// before Preferred (and PreferredArrival), the noise fields cleared: the
// choice and the selector go by the preferred ends alone. lim itself when it
// has no noise ends.
func (lim RunwayLimits) noiseFolded(l *airport.Layout, w Weather) RunwayLimits {
	if len(lim.NoiseDeparture) == 0 && len(lim.NoiseArrival) == 0 {
		return lim
	}
	within := func(names []string) []string {
		var out []string
		for _, n := range names {
			n = normalizeEnd(n)
			if l == nil || lim.ClosedEnd(n) {
				continue
			}
			if _, e, ok := l.RunwayEnd(n); ok && lim.NoiseWithin(e, w) {
				out = append(out, n)
			}
		}
		return out
	}
	dep, arr := within(lim.NoiseDeparture), within(lim.NoiseArrival)
	arrPref := lim.Preferred
	if len(lim.PreferredArrival) > 0 {
		arrPref = lim.PreferredArrival
	}
	if len(dep) > 0 || len(arr) > 0 {
		newArr := append(slices.Clone(arr), arrPref...)
		lim.Preferred = append(dep, lim.Preferred...)
		if len(newArr) == 0 {
			newArr = []string{noiseSentinel}
		}
		lim.PreferredArrival = newArr
	}
	lim.NoiseDeparture, lim.NoiseArrival = nil, nil
	return lim
}

// RunwayLimitsFrom returns runway limits with the airport's preferential
// runways (airport.LimitsFor) for departures and arrivals and the default
// wind limits.
func RunwayLimitsFrom(l airport.Limits) RunwayLimits {
	return RunwayLimits{Preferred: slices.Clone(l.PreferredRunways)}
}

// RunwayUse is the runway configuration of an airport.
type RunwayUse struct {
	// Departure and Arrival are the runway ends in use, the first of
	// Departures and Arrivals: all of them, with parallel runways used
	// together (Parallel).
	Departure  airport.RunwayEnd
	Arrival    airport.RunwayEnd
	Departures []airport.RunwayEnd
	Arrivals   []airport.RunwayEnd
	// Parallel is how the parallels are used (ParallelNone: one runway),
	// SpacingM the distance between their centre lines.
	Parallel ParallelMode
	SpacingM float64
	// HeadwindKts (negative: tailwind) and CrosswindKts are the mean wind
	// components on the arrival end.
	HeadwindKts  float64
	CrosswindKts float64
	// WithinLimits is false when no runway end meets the wind limits and the
	// ends with the most headwind were taken anyway.
	WithinLimits bool
	// Approach is ApproachILS in low visibility or a low ceiling, else
	// ApproachVisual; see airport.Procedures for the approaches themselves.
	Approach string
}

// Single reports whether departures and arrivals use the same runway end.
func (u RunwayUse) Single() bool { return u.Departure.Name == u.Arrival.Name }

// ApproachFor returns the approach hint for w: ApproachILS when visibility is
// below VisualApproachVisibilityM, the ceiling below VisualApproachCeilingFt
// (0: none), else ApproachVisual.
func ApproachFor(w Weather) string {
	if w.VisibilityM > 0 && w.VisibilityM < VisualApproachVisibilityM || w.CeilingFt > 0 && w.CeilingFt < VisualApproachCeilingFt {
		return ApproachILS
	}
	return ApproachVisual
}

type runwayCandidate struct {
	end             airport.RunwayEnd
	length          float64
	headwind, cross float64 // mean wind
	limitH, limitX  float64 // gusts included
	withinLimits    bool
}

// ActiveRunways chooses the departure and arrival runway ends of l for the
// wind in w. The first Preferred end within the limits wins; otherwise the
// end with the most headwind, ties (within 1 kt) going to the longer runway.
// Departures only from ends used for take-offs, arrivals only onto ends
// used for landings (airport.RunwayEnd.Use, #1661).
// Runway headings are the layout's true headings and the wind is true, so no
// magnetic variation is involved. Names are empty when l has no runway.
func ActiveRunways(l *airport.Layout, w Weather, lim RunwayLimits) RunwayUse {
	lim = lim.noiseFolded(l, w)
	maxTail, maxCross := lim.MaxTailwindKts, lim.MaxCrosswindKts
	switch {
	case maxTail == 0:
		maxTail = DefaultMaxTailwindKts
	case maxTail < 0:
		maxTail = 0
	}
	if maxCross <= 0 {
		maxCross = DefaultMaxCrosswindKts
	}
	gustW := w
	gustW.WindKts = max(w.WindKts, w.GustKts)
	var cands []runwayCandidate
	if l != nil {
		for _, r := range l.Runways {
			if r.Length < lim.MinLengthM || lim.closedRunway(r) {
				continue
			}
			for _, e := range []airport.RunwayEnd{r.Primary, r.Secondary} {
				c := runwayCandidate{end: e, length: r.Length}
				c.headwind, c.cross = w.Components(e.Heading)
				c.limitH, c.limitX = gustW.Components(e.Heading)
				c.withinLimits = -c.limitH <= maxTail+1e-9 && c.limitX <= maxCross+1e-9
				cands = append(cands, c)
			}
		}
	}
	depCands := slices.DeleteFunc(slices.Clone(cands), func(c runwayCandidate) bool { return !c.end.ForTakeoff() })
	arrCands := slices.DeleteFunc(slices.Clone(cands), func(c runwayCandidate) bool { return !c.end.ForLanding() })
	arrPref := lim.Preferred
	if len(lim.PreferredArrival) > 0 {
		arrPref = lim.PreferredArrival
	}
	dep, depOK := chooseServed(depCands, lim.Preferred, lim.Served)
	arr, arrOK := chooseServed(arrCands, arrPref, lim.Served)
	return withParallels(l, RunwayUse{
		Departure:    dep.end,
		Arrival:      arr.end,
		HeadwindKts:  arr.headwind,
		CrosswindKts: arr.cross,
		WithinLimits: depOK && arrOK && len(depCands) > 0 && len(arrCands) > 0,
		Approach:     ApproachFor(w),
		Parallel:     ParallelNone,
	}, cands, lim)
}

// chooseServed is chooseRunway among the served ends (served nil: all),
// when one of them is within limits; else chooseRunway among all.
func chooseServed(cands []runwayCandidate, preferred []string, served func(string) bool) (runwayCandidate, bool) {
	if served != nil {
		some := slices.DeleteFunc(slices.Clone(cands), func(c runwayCandidate) bool { return !served(c.end.Name) })
		if c, ok := chooseRunway(some, preferred); ok && len(some) > 0 {
			return c, true
		}
	}
	return chooseRunway(cands, preferred)
}

// chooseRunway picks from cands; ok is false when none is within limits.
func chooseRunway(cands []runwayCandidate, preferred []string) (runwayCandidate, bool) {
	for _, p := range preferred {
		p = normalizeEnd(p)
		for _, c := range cands {
			if c.withinLimits && c.end.Name == p {
				return c, true
			}
		}
	}
	within := slices.ContainsFunc(cands, func(c runwayCandidate) bool { return c.withinLimits })
	var best runwayCandidate
	found := false
	for _, c := range cands {
		if within && !c.withinLimits {
			continue
		}
		if !found || c.headwind > best.headwind+1 ||
			math.Abs(c.headwind-best.headwind) <= 1 && c.length > best.length {
			best, found = c, true
		}
	}
	return best, within
}

// normalizeEnd turns "6", "rwy06" or "rw 24l" into "06", "24L".
func normalizeEnd(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	s = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(s, "RWY"), "RW"))
	if s != "" && isDigit(s[0]) && (len(s) == 1 || !isDigit(s[1])) {
		s = "0" + s
	}
	return s
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }

// RunwayChangeAfter is how long another runway must be the better choice
// before a RunwaySelector changes the runway in use.
const RunwayChangeAfter = 10 * time.Minute

// RunwaySelector keeps the runway in use as an airport does: it changes
// only when the runway in use is out of its wind limits (gusts included),
// or when another has been the better choice for ChangeAfter — not with
// every wind shift near a limit.
type RunwaySelector struct {
	// ChangeAfter: 0 means RunwayChangeAfter.
	ChangeAfter time.Duration
	// Ready, when set, picks the moment of a change that is due (the better
	// choice held ChangeAfter): false waits, for a gap in the traffic, at
	// most MaxChangeWait more (0: RunwayChangeMaxWait). A runway out of its
	// limits changes at once all the same. It is called with the selector
	// locked: it must not call the selector.
	Ready         func(from, to RunwayUse) bool
	MaxChangeWait time.Duration

	mu         sync.Mutex
	use        RunwayUse
	have       bool
	since      time.Time // when the choice first differed
	pending    string    // the better choice (RunwayUse.key)
	pendingUse RunwayUse
	gone       time.Time // when the better choice was last gone
	outSince   time.Time // since when the runway in use is just out of its limits
	// winds: the wind speeds (gusts included) of the last RunwayWindMemory,
	// for a change to be within its limits at the strongest of them.
	winds []windSeen
	// settleUntil: until then the choice follows the weather now and keeps
	// no wind memory (RunwaySettle); settle: one begins at the next choice
	// (Resettle).
	settleUntil time.Time
	settle      bool
	// seeded: the runway in use was given (Seed), not chosen from a
	// reading: a settle keeps it while within its limits.
	seeded bool
}

// RunwaySettle: after Resettle (a new connection to the simulator, its
// weather loading), the choice follows the weather now this
// long, with no wind memory: a simulator loading reports placeholder
// weather first (live, LKPR: 090°/10 kt and 15 °C, the real 140°/6 kt a
// minute later), and remembered it held the wrong runway 40 minutes.
const RunwaySettle = 3 * time.Minute

// Resettle starts a settle (RunwaySettle) at the next Choose: the
// simulator's weather is being loaded again. A runway already in use is
// kept through it while within its limits, as a seeded one (Seed).
func (s *RunwaySelector) Resettle() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settleUntil, s.settle = time.Time{}, true
	s.seeded = s.seeded || s.have
}

type windSeen struct {
	at       time.Time
	dir, kts float64
	variable bool
}

// RunwayWindMemory: a change chosen is within its limits (with the choice
// margin) at the strongest wind of this long before, not only the wind now
// (live LKPR, 010° at 5 to 9 kt: 24, the preferred runway, chosen at 5 kt
// with 3 kt of tailwind, dropped at 9 kt; 06 and 24 swapped six times in
// four hours, twice a minute apart, arrivals and departures on both ends).
const RunwayWindMemory = 30 * time.Minute

// RunwayBackMemory: back to a more preferred runway (not one out of its
// limits) only once the wind of this long before has been within its limits:
// a calm half hour in a morning of north-easterlies put LKPR back on 24, and
// the north-easterly back put it on 06 again (live, 06 → 24 → 06 in 2.5 h,
// the departures re-planned both times).
const RunwayBackMemory = 60 * time.Minute

// RunwayForceOverKts: a runway this far or more beyond its wind limits is
// changed at once; less, at a gap in the traffic within
// RunwayOutOfLimitsWait.
const (
	RunwayForceOverKts    = 2.0
	RunwayOutOfLimitsWait = 5 * time.Minute
)

// RunwayChangeMaxWait is how long a change that is due waits for its
// RunwaySelector.Ready moment.
const RunwayChangeMaxWait = 15 * time.Minute

// Seed starts the selector from the runway in use already, e.g. saved by an
// earlier run: it is kept as one in use is, not chosen afresh with the
// tighter margin (two selectors started apart otherwise hold different
// runways near a limit).
func (s *RunwaySelector) Seed(use RunwayUse) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if use.Departure.Name == "" {
		return
	}
	s.use, s.have, s.since, s.pending, s.seeded = use, true, time.Time{}, "", true
}

// Pending is the change coming, if any: the better runway in use and since
// when it has been better (it changes ChangeAfter after that, at the Ready
// moment).
func (s *RunwaySelector) Pending() (RunwayUse, time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.since.IsZero() {
		return RunwayUse{}, time.Time{}, false
	}
	return s.pendingUse, s.since, true
}

// RunwayChoiceMarginKts is how far within its wind limits a runway must be
// to be chosen; one in use is kept up to the limits themselves. Without it
// a runway right at its tailwind limit was chosen and dropped at the next
// gust (LKPR, live: 24 with 4.2 kt of tailwind at the start, 06 a minute
// later, flights spawned for both).
const RunwayChoiceMarginKts = 2.0

// RunwayCalmKts: a wind below this keeps the runway in use while it is
// within its limits; no change is chosen for it.
const RunwayCalmKts = 3.0

// RunwayBetterByKts: a choice with less than this more headwind than the
// runway in use is no better; the runway in use stays while within its
// limits (live KSAN: 010/3–6 kt, a pure crosswind, flipped 09 and 27 every
// ten minutes on half a knot either way).
const RunwayBetterByKts = 2.5

// RunwayPendingClearAfter is how long the better choice must be gone
// before its pending change is dropped.
const RunwayPendingClearAfter = time.Minute

// useStill reports whether each end of u is still used, in l, for what u
// uses it for (#1661): departures from ends used for take-offs, arrivals
// onto ends used for landings. An end l lacks counts as still used.
func useStill(l *airport.Layout, u RunwayUse) bool {
	if l == nil {
		return true
	}
	for _, e := range u.Departures {
		if _, cur, ok := l.RunwayEnd(e.Name); ok && !cur.ForTakeoff() {
			return false
		}
	}
	for _, e := range u.Arrivals {
		if _, cur, ok := l.RunwayEnd(e.Name); ok && !cur.ForLanding() {
			return false
		}
	}
	return true
}

// freshChoice is ActiveRunways with the wind limits RunwayChoiceMarginKts
// tighter, unless that is an end the field has no procedure for
// (RunwayLimits.Served) where one it has is within the limits themselves:
// the margin keeps the choice from flipping near a limit, and must not send
// the traffic to a runway it cannot fly from (VECTOR.PRO #98: TNCM, 10's
// 4.7 kt tailwind inside the margin, 28 without a procedure).
func freshChoice(l *airport.Layout, w Weather, lim RunwayLimits) RunwayUse {
	fresh := ActiveRunways(l, w, withMargin(lim, RunwayChoiceMarginKts))
	served := func(u RunwayUse) bool { return lim.Served(u.Departure.Name) && lim.Served(u.Arrival.Name) }
	if lim.Served == nil || fresh.Departure.Name == "" || served(fresh) {
		return fresh
	}
	if u := ActiveRunways(l, w, lim); u.WithinLimits && served(u) {
		return u
	}
	return fresh
}

// Choose is the runway in use at now: ActiveRunways with the wind limits
// RunwayChoiceMarginKts tighter, held as above.
func (s *RunwaySelector) Choose(now time.Time, l *airport.Layout, w Weather, lim RunwayLimits) RunwayUse {
	lim = lim.noiseFolded(l, w) // noise ends within their limits: preferred
	fresh := freshChoice(l, w, lim)
	s.mu.Lock()
	defer s.mu.Unlock()
	peak := s.peakWind(now, w)
	after := s.ChangeAfter
	if after == 0 {
		after = RunwayChangeAfter
	}
	if lim.ChangeNow {
		after = 0 // a supervisor's choice: at the next Ready moment
	}
	// A runway in use closed, or an end in use no longer used for what it
	// is used for (#1661: the layout's use changed): the fresh choice at
	// once, whatever its wind.
	if s.have && (slices.ContainsFunc(append(slices.Clone(s.use.Departures), s.use.Arrivals...), func(e airport.RunwayEnd) bool { return lim.ClosedEnd(e.Name) }) || !useStill(l, s.use)) {
		s.use, s.since, s.have = fresh, time.Time{}, fresh.Departure.Name != ""
		return fresh
	}
	if s.settle && fresh.Departure.Name != "" {
		s.settle, s.settleUntil = false, now.Add(RunwaySettle)
	}
	if !s.have || fresh.Departure.Name == "" || now.Before(s.settleUntil) {
		// Settling: this wind only, nothing pending. A runway given (Seed)
		// stays while within its limits in this wind: kept over a restart,
		// as without a settle.
		s.winds = s.winds[len(s.winds)-min(1, len(s.winds)):]
		s.since, s.pending, s.outSince = time.Time{}, "", time.Time{}
		if s.seeded && s.have && fresh.Departure.Name != "" && !slices.ContainsFunc(append(slices.Clone(s.use.Departures), s.use.Arrivals...), func(e airport.RunwayEnd) bool { return !endWithin(e, w, lim) }) {
			return s.use
		}
		// One chosen in the settle stays while it is still the choice
		// without the margin: the margin is for choosing, not keeping (live
		// LKPR, 170°/24 kt: 24's crosswind at the margined limit, 24 and 12
		// swapped four times in a minute after the start).
		if s.have && fresh.Departure.Name != "" && fresh.key() != s.use.key() && ActiveRunways(l, w, lim).key() == s.use.key() {
			kept := s.use
			kept.HeadwindKts, kept.CrosswindKts = w.Components(kept.Arrival.Heading)
			kept.Approach = ApproachFor(w)
			return kept
		}
		s.use, s.have, s.seeded = fresh, fresh.Departure.Name != "", false
		return fresh
	}
	if fresh.key() == s.use.key() {
		// The same runways: current wind figures. A pending change goes only
		// once the better choice has been gone RunwayPendingClearAfter (a
		// puff to it and back flickered Pending every few seconds).
		if s.gone.IsZero() {
			s.gone = now
		}
		if now.Sub(s.gone) >= RunwayPendingClearAfter {
			s.since = time.Time{}
		}
		s.use = fresh
		return fresh
	}
	// Near calm, or too little more headwind to be worth a change: the
	// runway in use stays while within its limits (live LKPR: 083/2–3 kt
	// made 06 the choice at each puff).
	// A preferred runway (noise, the AIP) is gone back to all the same.
	curHead, _ := w.Components(s.use.Arrival.Heading)
	little := fresh.HeadwindKts-curHead < RunwayBetterByKts && !slices.ContainsFunc(lim.Preferred, func(p string) bool {
		return normalizeEnd(p) == fresh.Departure.Name && normalizeEnd(p) != s.use.Departure.Name
	})
	// A runway in use preferred over the better choice (earlier in
	// Preferred) is kept while within its limits, however
	// much more headwind another has (live LKPR: 24 with 3 kt of tailwind
	// left for 06 ten minutes after the start).
	rank := func(name string) int { // its place among the preferred, else after them
		if i := slices.IndexFunc(lim.Preferred, func(p string) bool { return normalizeEnd(p) == name }); i >= 0 {
			return i
		}
		return len(lim.Preferred)
	}
	if rank(s.use.Departure.Name) < rank(fresh.Departure.Name) {
		little = true
	}
	// Calm keeps the runway in use, unless that one is less preferred than
	// the choice (live LKPR: 12 after 06 reopened, kept at 070°/2–4 kt, each
	// puff under RunwayCalmKts starting its wait again).
	calm := w.WindKts < RunwayCalmKts && rank(fresh.Departure.Name) >= rank(s.use.Departure.Name)
	if (calm || little) && !slices.ContainsFunc(append(slices.Clone(s.use.Departures), s.use.Arrivals...), func(e airport.RunwayEnd) bool { return !endWithin(e, w, lim) }) {
		s.since = time.Time{}
		kept := s.use
		kept.HeadwindKts, kept.CrosswindKts = w.Components(kept.Arrival.Heading)
		kept.Approach = ApproachFor(w)
		return kept
	}
	s.gone = time.Time{}
	// Well out of limits (RunwayForceOverKts beyond them): change now, to
	// one within them (none within them, the best of the out-of-limits ones
	// would flip with every gust). Just out of them: a change that is due,
	// at a gap in the traffic, waited for RunwayOutOfLimitsWait at most (live
	// LKPR: 24 at 5.7 kt of tailwind changed at once, arrivals moved to the 06
	// final with a departure lined up on 24).
	forced := withMargin(lim, -RunwayForceOverKts)
	outNow := slices.ContainsFunc(append(slices.Clone(s.use.Departures), s.use.Arrivals...), func(e airport.RunwayEnd) bool { return !endWithin(e, w, lim) })
	if outNow && s.outSince.IsZero() {
		s.outSince = now
	}
	if !outNow {
		s.outSince = time.Time{}
	}
	if fresh.WithinLimits && outNow && (slices.ContainsFunc(append(slices.Clone(s.use.Departures), s.use.Arrivals...), func(e airport.RunwayEnd) bool { return !endWithin(e, w, forced) }) ||
		now.Sub(s.outSince) >= RunwayOutOfLimitsWait || s.Ready == nil || s.Ready(s.use, fresh)) {
		s.outSince = time.Time{}
		s.use, s.since = fresh, time.Time{}
		return fresh
	}
	// A better choice: only once it has held.
	// Back to a more preferred runway: its wait goes on while the choice
	// swaps between such ones (live LKPR, near calm: 06 and 24 by turns
	// started the wait on 12 again each minute).
	back := func(name string) bool { return rank(name) < rank(s.use.Departure.Name) }
	if s.since.IsZero() || fresh.key() != s.pending && !(back(fresh.Departure.Name) && back(s.pendingUse.Departure.Name)) {
		s.since = now
	}
	s.pending = fresh.key()
	s.pendingUse = fresh
	// Due: at the Ready moment, or once that has been waited for too long.
	wait := s.MaxChangeWait
	if wait == 0 {
		wait = RunwayChangeMaxWait
	}
	// Not to one the wind of the last RunwayWindMemory takes out of its
	// limits again: the runway in use stays.
	// Every wind of that memory, its direction too (live LKPR: back to 24
	// at 350°/6 kt, out again at 024°/7 kt twenty minutes later).
	margined := withMargin(lim, RunwayChoiceMarginKts)
	_ = peak
	outAtSome := false
	for _, x := range s.winds {
		if now.Sub(x.at) > RunwayWindMemory && !back(fresh.Departure.Name) {
			continue // older: only for a way back to a preferred runway
		}
		seen := w
		seen.WindDirTrue, seen.WindKts, seen.GustKts, seen.Variable = x.dir, x.kts, 0, x.variable
		if slices.ContainsFunc(append(slices.Clone(fresh.Departures), fresh.Arrivals...), func(e airport.RunwayEnd) bool { return !endWithin(e, seen, margined) }) {
			outAtSome = true
			break
		}
	}
	if outAtSome { // still pending: it goes once the memory is clear
		kept := s.use
		kept.HeadwindKts, kept.CrosswindKts = w.Components(kept.Arrival.Heading)
		kept.Approach = ApproachFor(w)
		return kept
	}
	if held := now.Sub(s.since); held >= after && (s.Ready == nil || held >= after+wait || s.Ready(s.use, fresh)) {
		s.use, s.since = fresh, time.Time{}
		return fresh
	}
	kept := s.use
	kept.HeadwindKts, kept.CrosswindKts = w.Components(kept.Arrival.Heading)
	kept.Approach = ApproachFor(w)
	return kept
}

// peakWind notes w and is the strongest wind (gusts included) of the last
// RunwayWindMemory. s.mu held.
func (s *RunwaySelector) peakWind(now time.Time, w Weather) float64 {
	s.winds = append(s.winds, windSeen{at: now, dir: w.WindDirTrue, kts: max(w.WindKts, w.GustKts), variable: w.Variable})
	i := 0
	for i < len(s.winds) && now.Sub(s.winds[i].at) > max(RunwayWindMemory, RunwayBackMemory) {
		i++
	}
	s.winds = s.winds[i:]
	peak := 0.0
	for _, x := range s.winds {
		peak = max(peak, x.kts)
	}
	return peak
}

// withMargin is lim with its wind limits margin knots tighter.
func withMargin(lim RunwayLimits, margin float64) RunwayLimits {
	tail := lim.MaxTailwindKts
	switch {
	case tail == 0:
		tail = DefaultMaxTailwindKts
	case tail < 0:
		tail = 0
	}
	if tail -= margin; tail <= 0 {
		lim.MaxTailwindKts = -1 // none
	} else {
		lim.MaxTailwindKts = tail
	}
	cross := lim.MaxCrosswindKts
	if cross <= 0 {
		cross = DefaultMaxCrosswindKts
	}
	lim.MaxCrosswindKts = max(cross-margin, 1)
	return lim
}

// endWithin reports whether a runway end is within the wind limits in w,
// gusts included.
func endWithin(e airport.RunwayEnd, w Weather, lim RunwayLimits) bool {
	maxTail, maxCross := lim.MaxTailwindKts, lim.MaxCrosswindKts
	switch {
	case maxTail == 0:
		maxTail = DefaultMaxTailwindKts
	case maxTail < 0:
		maxTail = 0
	}
	if maxCross <= 0 {
		maxCross = DefaultMaxCrosswindKts
	}
	if lim.ClosedEnd(e.Name) {
		return false // closed: never within its limits
	}
	g := w
	g.WindKts = max(w.WindKts, w.GustKts)
	h, x := g.Components(e.Heading)
	return -h <= maxTail+1e-9 && x <= maxCross+1e-9
}

// ClosedEnd reports whether runway end name is on a runway lim closes.
func (lim RunwayLimits) ClosedEnd(name string) bool {
	for _, c := range lim.Closed {
		for _, part := range strings.Split(c, "/") {
			if strings.EqualFold(strings.TrimSpace(part), name) {
				return true
			}
		}
	}
	return false
}

// closedRunway reports whether r is closed (either end).
func (lim RunwayLimits) closedRunway(r airport.Runway) bool {
	return lim.ClosedEnd(r.Primary.Name) || lim.ClosedEnd(r.Secondary.Name)
}
