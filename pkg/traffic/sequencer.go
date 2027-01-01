package traffic

import (
	"cmp"
	"maps"
	"math"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
)

// The approach sequencer (#390) is the approach controller of one runway:
// it predicts when each arrival would land, puts them in order (first
// come, first served) and gives each a landing time that keeps the wake
// spacing on final behind the one before, and the runway free. What an
// arrival must lose to make its time is its delay, which speed control,
// path stretching (#391) and holding (#392) absorb.

// ApproachAircraft is an arrival the sequencer plans for.
type ApproachAircraft struct {
	Callsign string
	Wake     Wake
	// DistanceToGoNM is its track distance to the threshold (DistanceToGo).
	DistanceToGoNM float64
	// GroundKts is its speed now; FinalKts its speed on final (0: 140).
	GroundKts, FinalKts float64
	// TopKts is its type's top speed (ApproachProfile.TransitionMaxKts,
	// #1682): its chain to the final is flown no faster. 0: none.
	TopKts float64
	// Fixed: it cannot be delayed — other traffic, or already established.
	// The sequencer also fixes aircraft inside FreezeNM.
	Fixed bool
	// Extendable: a VFR circuit arrival on its downwind, which can still
	// extend it: not fixed inside FreezeNM (live, OKJRU back on a short
	// downwind after a TCAS RA, fixed ahead of DLH792, which was sent
	// around).
	Extendable bool
	// Runway is the runway end it lands on: "" the sequencer's own. On
	// dependent parallel approaches the arrivals of the adjacent final are
	// given too (Fixed, with their runway): only DiagonalNM is kept to them.
	Runway string
	// Fixes are the named fixes ahead on its route, in order, with the
	// track distance to each: arrivals sharing one are put in trail there
	// (MergeSpacingNM), not only on the final.
	Fixes []FixAhead
	// RunwayOccupancy: how long it keeps the runway after landing when
	// longer than its wake's (RunwayOccupancyIn): a backtrack to its way
	// off (#1563, ArrivalPlan.BacktrackMeters). 0: its wake's.
	RunwayOccupancy time.Duration
}

// FixAhead is a named fix on an arrival's route and its track distance.
type FixAhead struct {
	Name string
	NM   float64
}

// SequenceEntry is an arrival's place in the landing sequence.
type SequenceEntry struct {
	Callsign string `json:"callsign"`
	Number   int    `json:"number"`           // 1 lands first
	Leader   string `json:"leader,omitempty"` // the one landing before
	Wake     Wake   `json:"wake"`
	// SpacingNM is the spacing it keeps behind its leader on final, and
	// SpacingWhy why it differs from the wake minimum (low visibility
	// procedures, contaminated runway, reduced separation, runway occupancy).
	SpacingNM  float64 `json:"spacingNM,omitempty"`
	SpacingWhy string  `json:"spacingWhy,omitempty"`
	// MinimumNM is the spacing it must not land closer than: SpacingNM
	// without the compression buffer (worked off with speed; live, RYR270
	// sent around 6.2 NM behind a PC-12 for the 7 NM with its buffer).
	MinimumNM float64 `json:"minimumNM,omitempty"`
	// SeparationNM is the separation minimum behind its leader (the wake
	// or radar minimum in the conditions), without a unit's MinSpacingNM:
	// closer than MinimumNM but not than this, it lands — a go-around only
	// below it (offline LKPR: THY1537 sent around 4.4 NM behind DLH1775 at
	// 7.2 NM to go, for the unit's 5 NM; the minimum was 3).
	SeparationNM float64 `json:"separationNM,omitempty"`
	// ETA is when it would land flying on as it is; Landing when it lands
	// in the sequence; Delay the difference it must absorb.
	ETA     time.Time     `json:"eta"`
	Landing time.Time     `json:"landing"`
	Delay   time.Duration `json:"delay"`
	Fixed   bool          `json:"fixed,omitempty"`
	// ShortBy is how much sooner than its spacing it would land behind its
	// leader: a fixed arrival (established, inside FreezeNM) keeps its
	// predicted time, so two of them closing up on the final show here
	// before they meet (0: spaced).
	ShortBy time.Duration `json:"shortBy,omitempty"`
	// DistanceToGoNM as given.
	DistanceToGoNM float64 `json:"distanceToGoNM"`
	// Runway: as given (ApproachAircraft.Runway); not "" for an arrival on
	// the adjacent final of dependent parallel approaches.
	Runway string `json:"runway,omitempty"`
}

// MoveUpRoomNM: an arrival this far or more outside FreezeNM can lose
// TacticalSwapMaxCost for one moved up past it; nearer in, in proportion,
// none at FreezeNM.
const MoveUpRoomNM = 30.0

// moveUpRoom is how much later an arrival dtg NM to go may land for one
// moved up past it (MoveUpRoomNM).
func (s *ApproachSequencer) moveUpRoom(dtg float64) time.Duration {
	f := math.Min(1, math.Max(0, (dtg-s.opts.FreezeNM)/MoveUpRoomNM))
	return time.Duration(f * float64(s.opts.TacticalSwapMaxCost))
}

// SequenceChange reports an arrival's new place or delay.
type SequenceChange struct {
	Runway   string
	Entry    SequenceEntry
	Previous int  // its number before; 0 when new
	Gone     bool // left the sequence (landed or removed)
}

// SequencerOptions tune an ApproachSequencer.
type SequencerOptions struct {
	Scheme SeparationScheme
	// FreezeNM: inside this distance to go an arrival is established and
	// keeps its place (default 8 NM, about the final approach fix).
	FreezeNM float64
	// FinalNM: the last part of the approach is flown at the final speed
	// (default 10 NM) — the rest at the ground speed now.
	FinalNM float64
	// DelayStep: a delay change smaller than this is not reported (30 s).
	DelayStep time.Duration
	// SwapMargin: arrivals in the sequence change places only when their
	// predicted landings part by more than this (default 90 s).
	SwapMargin time.Duration
	// TacticalSwapGain: two arrivals not yet fixed swap when that cuts
	// their delay by this or more (default 60 s; negative: never), and
	// TacticalSwapMaxCost is the most the one moved back may lose (3 min).
	TacticalSwapGain    time.Duration
	TacticalSwapMaxCost time.Duration
	// TacticalSwapHold: an arrival swapped is not swapped again for this
	// long (default 3 min): the one moved back is given its delay, and its
	// new prediction must not swap it straight back (live, LKPR: RYR730,
	// CSA1119 and CSA1009 traded places every few seconds).
	TacticalSwapHold time.Duration
	// GoneGrace: an arrival missing from the arrivals keeps its place this
	// long (default 2 min), and back within it, it is where it was — not a
	// newcomer at the back (offline LKPR: TVS993 and TVS1137 out of the
	// sequence for a look at a handover, back as newcomers, the order
	// behind them turned over every pass). Rejoin still starts it afresh.
	GoneGrace time.Duration
	// CompressionMaxNM caps the compression buffer behind a slower leader
	// (0: DefaultCompressionMaxNM, 2 NM; negative: none).
	CompressionMaxNM float64
	// MinSpacingNM is the least spacing on final whatever the wake (0: the
	// minimum radar separation, 3 NM); a unit may keep more, e.g. 5 NM.
	MinSpacingNM float64
	// AllowReduced uses the reduced radar separation (2.5 NM) where the
	// conditions allow it (and the airport is approved for it).
	AllowReduced bool
	// TimeBased keeps the spacing's time instead of its distance: in a
	// headwind the distance shrinks (time-based separation, TBS); the
	// default keeps the distance, which takes longer to fly into the wind.
	TimeBased bool
	// DiagonalNM is the spacing to an arrival on the adjacent final of
	// dependent parallel approaches (0: 2 NM, AN-Conf/11-IP/3 2.3.2.2 b).
	DiagonalNM float64
	// DepartureGapNM is the spacing on final that lets one departure go
	// between two arrivals on the same runway (mixed mode; 0: 6 NM). With
	// SetDepartureSlots, that many gaps open in front of the next arrivals
	// not yet established.
	DepartureGapNM float64
	// MergeSpacingNM: two arrivals whose routes merge at a fix outside the
	// final pass it in trail, the second at least this far behind the
	// first (0: DefaultMergeSpacingNM; negative: landings only). Live,
	// LKPR: THY319 and TVS979 from two STARs met at PR574 at 0.7 NM,
	// spaced for landing only.
	MergeSpacingNM float64
	// OnChange is called with every change of place or delay.
	OnChange func(SequenceChange)
}

// ApproachSequencer sequences the arrivals of one runway.
type ApproachSequencer struct {
	runway string
	opts   SequencerOptions

	mu   sync.Mutex
	last map[string]SequenceEntry
	seq  []SequenceEntry
	// first is each arrival's prediction when it joined the sequence; keys
	// its place in the order at the last Update, and manual the place a
	// controller gave it (Move), which it keeps.
	first  map[string]time.Time
	keys   map[string]time.Time
	manual map[string]time.Time
	// behind: arrivals told to follow another (Behind), by call sign, the
	// one they follow.
	behind map[string]string
	// swappedAt: when each arrival last changed places in a tactical swap.
	swappedAt map[string]time.Time
	// smooth: each arrival's prediction, smoothed (etaSmoothing), and when;
	// gapOf: the departures in the gap in front of each arrival, kept
	// once given (a gap does not move to another arrival and back).
	smooth map[string]smoothETA
	gapOf  map[string]int
	// goneAt: when an arrival went missing from the arrivals (GoneGrace).
	goneAt map[string]time.Time
	cond   ApproachConditions
	// depSlots: departures waiting for the runway, each to get a gap;
	// depBacktrack: the longest line-up of those that backtrack
	// (SetDepartureBacktrack).
	depSlots     int
	depBacktrack time.Duration
	// depReady: departures not at the runway yet (held on their stands for
	// its arrivals), each to get a gap behind the first arrival landing
	// once it can be there (SetDepartureReady, #1780).
	depReady []DepartureReady
	// notBefore: no arrival not yet established lands before it (a runway
	// change: the old direction's departures go first); zero none.
	notBefore time.Time
	// priority: arrivals with priority (an emergency): number 1, at their
	// own time, the others fitted around them.
	priority map[string]bool
	// protect: arrivals with priority whose runway is theirs alone a while
	// before and after their landing (a VIP movement, SetProtections);
	// closed: times no arrival not yet established lands in
	// (SetClosedWindows).
	protect map[string]Protection
	closed  []TimeWindow
}

// Protection is how long before and after an arrival's landing no other
// arrival not yet established lands (a VIP movement: special.go).
type Protection struct {
	Before, After time.Duration
	// Why: SequenceEntry.SpacingWhy of those it moved ("" "protected").
	Why string
}

// TimeWindow is a time from From until To; Why as Protection's.
type TimeWindow struct {
	From, To time.Time
	Why      string
}

// SetProtections sets the arrivals whose landing is protected (by call
// sign): each keeps its runway to itself Before and After its landing, the
// arrivals not yet established landing before or after that (their
// SpacingWhy Protection.Why). Only one with priority (SetPriority) keeps
// its own time; nil none.
func (s *ApproachSequencer) SetProtections(m map[string]Protection) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.protect = maps.Clone(m)
}

// SetClosedWindows sets times no arrival not yet established lands in (a
// VIP's departure): each one due in one lands at its end (its SpacingWhy
// the window's Why); nil none.
func (s *ApproachSequencer) SetClosedWindows(w []TimeWindow) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = slices.Clone(w)
}

// SetPriorities sets the call signs with priority (SetPriority), all at
// once: those not in m have none.
func (s *ApproachSequencer) SetPriorities(m map[string]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.priority = maps.Clone(m)
}

// SetPriority gives callsign priority (an emergency) or takes it away:
// it lands at its own predicted time, ahead of every arrival not yet
// established, and the others are fitted around it.
func (s *ApproachSequencer) SetPriority(callsign string, on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.priority == nil {
		s.priority = map[string]bool{}
	}
	if on {
		s.priority[callsign] = true
	} else {
		delete(s.priority, callsign)
	}
}

// SetNotBefore has no arrival not yet established land before t (zero:
// none): on a runway change, the runway is the new direction's only once
// the old direction's departures have gone (the user: departures leave,
// arrivals are given the spacing).
func (s *ApproachSequencer) SetNotBefore(t time.Time) {
	s.mu.Lock()
	s.notBefore = t
	s.mu.Unlock()
}

// SetDepartureSlots asks for n departure gaps (DepartureGapNM) in front of
// the next arrivals not yet established: the departures waiting at the
// runway (holding short, lining up, lined up) go between them. 0: none.
func (s *ApproachSequencer) SetDepartureSlots(n int) {
	s.mu.Lock()
	s.depSlots = max(0, n)
	s.mu.Unlock()
}

// DepartureReady is a departure not at the runway yet and the earliest it
// can be there, lined up behind a landing (#1780).
type DepartureReady struct {
	Callsign string
	At       time.Time
}

// SetDepartureReady asks for a gap (DepartureGapNM, as SetDepartureSlots)
// for each of list, a departure held on its stand for these arrivals (or
// taxiing out): in front of the first arrival not yet established whose
// leader lands no sooner than it is ready at the runway, within what that
// arrival can still lose; the gap's SpacingWhy names it ("departure gap
// for X"). Those at the runway (SetDepartureSlots) go first. nil: none.
func (s *ApproachSequencer) SetDepartureReady(list []DepartureReady) {
	s.mu.Lock()
	s.depReady = slices.Clone(list)
	slices.SortStableFunc(s.depReady, func(a, b DepartureReady) int { return a.At.Compare(b.At) })
	s.mu.Unlock()
}

// SetDepartureBacktrack sets the longest line-up time still ahead
// (TaxiController.LineUpLeft) of the departures waiting for the runway
// that backtrack on it; 0 none. One that backtracks never lines up behind
// a landing arrival (#1680): its gap counts the leader off the runway and
// then its whole line-up, as the tower does before it lets it go
// (RunwayUser.LineUpIn).
func (s *ApproachSequencer) SetDepartureBacktrack(d time.Duration) {
	s.mu.Lock()
	s.depBacktrack = max(0, d)
	s.mu.Unlock()
}

// departureGap is the time a departure gap takes on final between lead
// and follow, and its spacing: DepartureGapNM, and at least what the tower
// needs (RunwayController): the leader off the runway, then the follower
// still DepartureGapArrivalNM out as the departure rolls.
func (s *ApproachSequencer) departureGap(lead, follow ApproachAircraft, c ApproachConditions, departures int) (time.Duration, float64) {
	nm := s.opts.DepartureGapNM
	if nm == 0 {
		nm = DefaultDepartureGapNM
	}
	extra := float64(max(departures, 1)-1) * DoubleGapExtraNM // each departure more in the gap
	nm += extra
	// The gap at the threshold, not where it is set up: a follower faster
	// than its leader closes it as the normal spacing (live, CSA814 6.3 NM
	// behind a Citation down to 4.6 NM at 7 NM to go, sent around).
	cmp := s.compressionNM(lead, follow)
	nm += cmp
	kts := c.FinalGroundKts(follow.FinalKts)
	g := SeparationTime(nm, kts)
	// The first rolls once lined up behind the leader (or the leader off
	// the runway, if later), the next ones each DoubleGapExtraNM on.
	ready := max(lead.occupancy(c.Surface), LineUpBehindReady)
	// A departure that backtracks enters once the leader is off the runway
	// and lines up from there (SetDepartureBacktrack). Before, its gap
	// counted LineUpBehindReady while the tower counted its backtrack, so
	// no gap was ever wide enough for it (VECTOR.PRO #133, LOWI 26 since
	// v0.214.1: WZZ1228 held short 31 minutes, arrivals landing in every
	// gap made for it).
	s.mu.Lock()
	back := s.depBacktrack
	s.mu.Unlock()
	if back > 0 {
		ready = max(ready, lead.occupancy(c.Surface)+back)
	}
	if need := ready + SeparationTime(DepartureGapArrivalNM+extra+cmp, kts); need > g {
		g = need
		nm = g.Hours() * kts
	}
	return g, math.Round(nm*10) / 10
}

const (
	// DefaultDepartureGapNM is the least gap on final for one departure
	// in mixed mode.
	DefaultDepartureGapNM = 6.0
	// DepartureGapArrivalNM is how far out the next arrival still is as
	// the departure in the gap starts its roll: its roll (about 45 s, 1.8
	// NM of final) and the tower's LandingClearanceNM (2 NM) once it is
	// airborne, its take-off clearance said (15 s, 0.6 NM: takeoffSaidIn)
	// and 0.3 NM to spare.
	DepartureGapArrivalNM = 4.7
	// DoubleGapQueue: with this many departures waiting for a runway, its
	// gaps fit two departures each (a double gap): DoubleGapExtraNM more
	// for the second, its conditional line-up behind the first as that one
	// rolls (the interval on one route, its roll and LandingClearanceNM).
	// A long queue drains while the arrivals keep coming.
	DoubleGapQueue   = 3
	DoubleGapExtraNM = 5.5
)

// LineUpBehindReady: a departure told to line up behind a landing aircraft
// is lined up and ready this long after that one crosses the threshold (it
// passes the holding point in about 10 s; lining up to a stop takes 85 s,
// RunwayControllerOptions.LineUpWaitTime).
const LineUpBehindReady = 95 * time.Second

// NewApproachSequencer creates the sequencer of a runway end ("24").
func NewApproachSequencer(runway string, opts SequencerOptions) *ApproachSequencer {
	if opts.FreezeNM == 0 {
		opts.FreezeNM = 8
	}
	if opts.FinalNM == 0 {
		opts.FinalNM = 10
	}
	if opts.MergeSpacingNM == 0 {
		opts.MergeSpacingNM = DefaultMergeSpacingNM
	}
	if opts.DelayStep == 0 {
		opts.DelayStep = 30 * time.Second
	}
	if opts.SwapMargin == 0 {
		opts.SwapMargin = 90 * time.Second
	}
	if opts.TacticalSwapGain == 0 {
		opts.TacticalSwapGain = time.Minute
	}
	if opts.TacticalSwapGain < 0 {
		opts.TacticalSwapGain = time.Duration(math.MaxInt64) // never
	}
	if opts.TacticalSwapHold == 0 {
		opts.TacticalSwapHold = 3 * time.Minute
	}
	if opts.GoneGrace == 0 {
		opts.GoneGrace = 2 * time.Minute
	}
	if opts.TacticalSwapMaxCost == 0 {
		opts.TacticalSwapMaxCost = 3 * time.Minute
	}
	return &ApproachSequencer{runway: runway, opts: opts, last: map[string]SequenceEntry{}, first: map[string]time.Time{},
		keys: map[string]time.Time{}, manual: map[string]time.Time{}, behind: map[string]string{}, swappedAt: map[string]time.Time{}, smooth: map[string]smoothETA{}, gapOf: map[string]int{}, goneAt: map[string]time.Time{}}
}

// Rejoin puts an arrival back into the sequence afresh, by its prediction
// from now on — after a go-around it is sequenced again like a newcomer
// instead of keeping the place its first approach had (#394).
func (s *ApproachSequencer) Rejoin(callsign string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.first, callsign)
	delete(s.last, callsign)
	delete(s.manual, callsign)
	delete(s.behind, callsign)
	delete(s.goneAt, callsign)
	// Gone around: the ones told to follow it no longer do (live, LKPR:
	// OKRDE, told to follow OKXNU, was kept behind it round its go-around,
	// 21 minutes of delay, and the order swung with it).
	for cs, lead := range s.behind {
		if lead == callsign {
			delete(s.behind, cs)
		}
	}
}

// Behind keeps callsign landing after lead, a spacing behind it, close in
// or not, as the tower told it ("number 2, follow …"): ordered by their
// predicted times alone, a VFR arrival turning in from a short circuit was
// put in front of the jet it had been told to follow, and cleared to land
// (live, OKVUV and CSA549). It holds until lead lands or callsign rejoins.
func (s *ApproachSequencer) Behind(callsign, lead string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if lead == "" || lead == callsign {
		delete(s.behind, callsign)
		return
	}
	s.behind[callsign] = lead
}

// Move moves an arrival places on in the landing order (negative: earlier)
// among those not yet established, as a controller would; it keeps its new
// place (until Rejoin). It returns ErrNotSequenced when the arrival is not
// in the sequence and ErrEstablished when it is inside FreezeNM.
func (s *ApproachSequencer) Move(callsign string, places int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var order []SequenceEntry
	at := -1
	for _, e := range s.seq {
		if e.Callsign == callsign && e.Fixed {
			return ErrEstablished
		}
		if !e.Fixed {
			if e.Callsign == callsign {
				at = len(order)
			}
			order = append(order, e)
		}
	}
	if at < 0 {
		return ErrNotSequenced
	}
	to := max(0, min(len(order)-1, at+places))
	if to == at {
		return nil
	}
	// Past the one at its new place, by more than the swap margin.
	margin := s.opts.SwapMargin + time.Second
	if to < at {
		margin = -margin
	}
	s.manual[callsign] = s.keys[order[to].Callsign].Add(margin)
	return nil
}

// Runway is the sequencer's runway end.
func (s *ApproachSequencer) Runway() string { return s.runway }

// Sequence is the last sequence, first to land first.
func (s *ApproachSequencer) Sequence() []SequenceEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]SequenceEntry(nil), s.seq...)
}

// TerminalNM before the final an arrival is predicted at most at
// TerminalKts (250 kt below 10,000 ft).
const (
	TerminalNM  = 40.0
	TerminalKts = 250.0
)

// eta predicts when an arrival lands flying on as it is.
func (s *ApproachSequencer) eta(now time.Time, a ApproachAircraft, c ApproachConditions) time.Time {
	final := c.FinalGroundKts(a.FinalKts) // on final, into the wind
	gs := math.Max(a.GroundKts, final)
	if a.GroundKts < 1 && a.DistanceToGoNM > s.opts.FinalNM {
		// No speed yet (just created or adopted: the first look reports
		// 0 kt): not predicted at the final speed all the way (live,
		// TVS440 adopted at LOMKI went from number 2 to 3, delay 8 min, and
		// back a second later).
		gs = TerminalKts
	}
	// The terminal area is flown at most at TerminalKts whatever the speed
	// now: a jet at cruise is not predicted at 460 kt down to the final
	// (live, TVS440 at FL410 took number 2 from ENT1816, told it a
	// minute before, on such a prediction).
	term := math.Max(math.Min(gs, TerminalKts), final)
	d := a.DistanceToGoNM
	join := math.Min(ProcedureJoinNm, s.opts.FinalNM)
	far := math.Max(0, d-s.opts.FinalNM-TerminalNM)
	outer := math.Max(0, math.Min(d-s.opts.FinalNM, TerminalNM))
	// Its own speed to the join, then the final's schedule: a slow type is
	// slow only from there, and slower than halfway between (offline LKPR:
	// a TBM9 predicted 1m40s early, 18 NM out, the B738 behind it planned
	// that much too close).
	// To the join at most at the speeds its chain is flown at there
	// (ChainSpeeds, #1682): from the align point's down to the join's.
	mid := math.Max(0, math.Min(d, s.opts.FinalNM)-join)
	midKts := math.Max(math.Min(term, chainMidKts(a)), final)
	h := far/gs + outer/term + mid/midKts + finalScheduleHours(math.Min(d, join), join, a.FinalKts, c)
	return now.Add(time.Duration(h * float64(time.Hour)))
}

// chainMidKts is the mean of the align and join points' speeds an
// arrival's chain is flown at (ChainSpeeds).
func chainMidKts(a ApproachAircraft) float64 {
	fk := a.FinalKts
	if fk <= 0 {
		fk = 140
	}
	_, align, join := ChainSpeeds(fk+finalStartAboveKts, a.TopKts)
	return (align + join) / 2
}

// finalStartAboveKts: the injected final starts at the join this much
// above the approach speed (ApproachProfile.StartKts), falling linearly to
// it at finalApproachSpeedNM (ApproachProfile.ApproachSpeedNm).
const (
	finalStartAboveKts   = 15.0
	finalApproachSpeedNM = 1.0
)

// finalScheduleHours is the time over the last d NM of a final joined
// joinNM out, at the injected approach's speeds (ApproachMover.speedAt)
// over the ground in the conditions.
func finalScheduleHours(d, joinNM, finalKts float64, c ApproachConditions) float64 {
	a := c.FinalGroundKts(finalKts)
	in := math.Min(d, finalApproachSpeedNM)
	h := in / a
	if d <= finalApproachSpeedNM || joinNM <= finalApproachSpeedNM {
		return h + math.Max(0, d-in)/a
	}
	k := finalStartAboveKts / (joinNM - finalApproachSpeedNM) // kt per NM
	return h + math.Log((a+k*(d-finalApproachSpeedNM))/a)/k
}

// gap is the time between two landings in the conditions: the follower's
// spacing on final (ArrivalSpacing) flown at its ground speed on final —
// or, time-based, at its airspeed — and at least the leader's runway
// occupancy on the surface. It returns the time, the spacing and why the
// spacing differs from the wake minimum.
func (s *ApproachSequencer) gap(lead, follow ApproachAircraft, c ApproachConditions) (time.Duration, float64, string) {
	// On adjacent finals of dependent parallel approaches: the diagonal
	// spacing, and no runway occupancy (another runway).
	if lead.Runway != follow.Runway {
		nm := s.opts.DiagonalNM
		if nm == 0 {
			nm = 2
		}
		return SeparationTime(nm, c.FinalGroundKts(follow.FinalKts)), nm, "adjacent final"
	}
	nm, why := ArrivalSpacing(lead.Wake, follow.Wake, s.opts.Scheme, c, s.opts.AllowReduced && s.opts.MinSpacingNM == 0)
	if s.opts.MinSpacingNM > nm {
		nm, why = s.opts.MinSpacingNM, ""
	}
	// Compression: a follower faster on final than its leader closes on it
	// all the way down, and any error in either prediction comes off the
	// spacing; it is given CompressionNMPer30Kts per 30 kt of difference,
	// at most CompressionMaxNM (live, LKPR: a B738 behind a PC-24 at 108 kt
	// was 31 s short on the final and went around).
	if extra := s.compressionNM(lead, follow); extra > 0 {
		nm += extra
		if why == "" {
			why = "compression"
		}
	}
	kts := c.FinalGroundKts(follow.FinalKts)
	if s.opts.TimeBased {
		kts = ApproachConditions{}.FinalGroundKts(follow.FinalKts) // the time, not the distance, is kept
	}
	g := SeparationTime(nm, kts)
	if occ := lead.occupancy(c.Surface); occ > g {
		g = occ
		if why == "" {
			why = "runway occupancy"
		}
	}
	return g, nm, why
}

// compressionNM is the spacing a follower faster on final than its leader
// closes up by the threshold: CompressionNMPer30Kts per 30 kt of
// difference, at most CompressionMaxNM; 0 under 0.1 NM.
func (s *ApproachSequencer) compressionNM(lead, follow ApproachAircraft) float64 {
	diff := finalKtsOf(follow) - finalKtsOf(lead)
	if diff <= 0 || s.opts.CompressionMaxNM < 0 {
		return 0
	}
	limit := s.opts.CompressionMaxNM
	if limit == 0 {
		limit = DefaultCompressionMaxNM
	}
	if extra := math.Min(limit, diff/30*CompressionNMPer30Kts); extra >= 0.1 {
		return extra
	}
	return 0
}

// minimumNM is follow's spacing behind lead without the compression
// buffer: the diagonal on adjacent finals, else the wake or radar minimum
// in the conditions (at least MinSpacingNM).
func (s *ApproachSequencer) minimumNM(lead, follow ApproachAircraft, c ApproachConditions) float64 {
	if lead.Runway != follow.Runway {
		if s.opts.DiagonalNM > 0 {
			return s.opts.DiagonalNM
		}
		return 2
	}
	return math.Max(s.separationNM(lead, follow, c), s.opts.MinSpacingNM)
}

// separationNM is the separation minimum on final between lead and follow
// in the conditions: the wake or radar minimum, without MinSpacingNM.
func (s *ApproachSequencer) separationNM(lead, follow ApproachAircraft, c ApproachConditions) float64 {
	if lead.Runway != follow.Runway {
		if s.opts.DiagonalNM > 0 {
			return s.opts.DiagonalNM
		}
		return 2
	}
	nm, _ := ArrivalSpacing(lead.Wake, follow.Wake, s.opts.Scheme, c, s.opts.AllowReduced && s.opts.MinSpacingNM == 0)
	return nm
}

// SetConditions sets the weather on final the spacing follows
// (ConditionsFrom); until set, calm and good visibility on a dry runway.
func (s *ApproachSequencer) SetConditions(c ApproachConditions) {
	s.mu.Lock()
	s.cond = c
	s.mu.Unlock()
}

// Conditions are the conditions in use.
func (s *ApproachSequencer) Conditions() ApproachConditions {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cond
}

// Update sequences the arrivals at now and returns the sequence. Fixed
// arrivals keep their predicted time; the others, in order of their
// predicted times, take the earliest landing time that keeps the gap to
// the one before and the one after.
func (s *ApproachSequencer) Update(now time.Time, arrivals []ApproachAircraft) []SequenceEntry {
	c := s.Conditions()
	type slot struct {
		a   ApproachAircraft
		eta time.Time
		at  time.Time
		key time.Time // the order: first come, first served
	}
	var fixed, free []slot
	s.mu.Lock()
	prio := maps.Clone(s.priority)
	s.mu.Unlock()
	etas := make([]time.Time, len(arrivals))
	for i, a := range arrivals {
		etas[i] = s.smoothed(now, a.Callsign, s.eta(now, a, c))
	}
	// Fixed lands before the ones not fixed: not past one ahead of it the
	// last time that cannot lose the time it would cost (moveUpRoom); it
	// keeps its place behind it, the ones behind taking the rest (live,
	// LKPR: OKYQK fixed on its downwind took number 2 from CSA1293 12 NM
	// out, given 6 minutes; short on the final, sent around).
	s.mu.Lock()
	was := map[string]int{}
	for cs, e := range s.last {
		was[cs] = e.Number
	}
	s.mu.Unlock()
	behindFree := func(i int) bool {
		a := arrivals[i]
		n, ok := was[a.Callsign]
		if !ok || a.Runway != "" || prio[a.Callsign] {
			return false
		}
		for j, o := range arrivals {
			m, ok := was[o.Callsign]
			if !ok || m >= n || o.Fixed || o.Runway != "" || o.DistanceToGoNM < s.opts.FreezeNM && !o.Extendable {
				continue
			}
			g, _, _ := s.gap(a, o, c)
			if etas[i].Add(g).Sub(etas[j]) > min(s.opts.TacticalSwapMaxCost, s.moveUpRoom(o.DistanceToGoNM)) {
				return true
			}
		}
		return false
	}
	for i, a := range arrivals {
		sl := slot{a: a, eta: etas[i]}
		if a.Fixed && behindFree(i) {
			sl.a.Fixed = false
			free = append(free, sl)
		} else if a.Fixed || a.DistanceToGoNM < s.opts.FreezeNM && !a.Extendable || prio[a.Callsign] {
			sl.a.Fixed, sl.at = true, sl.eta
			fixed = append(fixed, sl)
		} else {
			free = append(free, sl)
		}
	}
	byETA := func(l []slot) {
		sort.SliceStable(l, func(i, j int) bool {
			if !l[i].eta.Equal(l[j].eta) {
				return l[i].eta.Before(l[j].eta)
			}
			return l[i].a.Callsign < l[j].a.Callsign
		})
	}
	byETA(fixed)
	byETA(free)
	// Fixed arrivals keep the order they had: one established on the final
	// is not passed by another fixed later, closer in by its prediction
	// (live, LKPR: a DA62 from SIERRA on a short base, number 2, took number
	// 1 from AUA529 on a 5 NM final, which was sent around). The one behind
	// shows the spacing it lacks (ShortBy) instead.
	s.mu.Lock()
	had := map[string]int{}
	for cs, e := range s.last {
		had[cs] = e.Number
	}
	s.mu.Unlock()
	for range len(fixed) {
		changed := false
		for i := range fixed {
			for j := range fixed {
				if prio[fixed[j].a.Callsign] {
					continue // with priority: at its own time, never pushed behind
				}
				pi, oki := had[fixed[i].a.Callsign]
				pj, okj := had[fixed[j].a.Callsign]
				// i was ahead of j: j lands after it, however close in.
				if oki && okj && pi < pj && !fixed[j].at.After(fixed[i].at) {
					fixed[j].at, changed = fixed[i].at.Add(time.Second), true
				}
			}
		}
		if !changed {
			break
		}
	}
	byLanding := func(l []slot) {
		sort.SliceStable(l, func(i, j int) bool { return l[i].at.Before(l[j].at) })
	}
	byLanding(fixed)
	// First come, first served by the unconstrained time: each arrival
	// keeps the prediction it had when it joined the sequence, so losing a
	// delay (slower, longer, holding) never costs it its place to a
	// newcomer. Its key is the earlier of that and its prediction now (a
	// shortcut still moves it up), a newcomer's its prediction; keys within
	// SwapMargin keep the order they had.
	s.mu.Lock()
	prev := map[string]int{}
	for cs, e := range s.last {
		prev[cs] = e.Number
	}
	for i, f := range free {
		first, ok := s.first[f.a.Callsign]
		if !ok || f.eta.Before(first) {
			first = f.eta
		}
		if !ok {
			s.first[f.a.Callsign] = f.eta
		}
		if m, ok := s.manual[f.a.Callsign]; ok {
			first = m // where a controller put it
		}
		free[i].key = first
		s.keys[f.a.Callsign] = first
	}
	s.mu.Unlock()
	sort.SliceStable(free, func(i, j int) bool {
		pi, oki := prev[free[i].a.Callsign]
		pj, okj := prev[free[j].a.Callsign]
		// The same place last time (one missing for a look, its number
		// taken by the one behind): by their keys.
		if oki && okj && pi != pj && absDuration(free[i].key.Sub(free[j].key)) <= s.opts.SwapMargin {
			return pi < pj
		}
		return free[i].key.Before(free[j].key)
	})
	// A newcomer on a route merging with one already sequenced goes ahead
	// of it only when it passes their merge fix a full spacing ahead;
	// level with it or behind there, it goes behind, whatever its time to
	// the runway (live, OKGOZ on GOLO4S slotted ahead of EZY131 on
	// LOMK8S, side by side at FL100: they met at 0.4 NM).
	for range len(free) {
		changed := false
		for i := 0; i+1 < len(free); i++ {
			n, e := &free[i], &free[i+1]
			// n new, or moving up past e (behind it the last time: OKGOZ
			// was number 5 behind EZY131 its first second, number 4 the
			// next).
			pn, nw := prev[n.a.Callsign]
			pe, ew := prev[e.a.Callsign]
			s.mu.Lock()
			_, placed := s.manual[n.a.Callsign] // a controller put it there
			s.mu.Unlock()
			// The same number: one of them missing the last look, the other
			// moved into its number; ahead by its key, it was the one ahead
			// (offline LKPR: TVS993 back after a reroute, put behind
			// TVS1137 here, its key reset; TVS1137 went around twice).
			ahead := nw && (pn < pe || pn == pe && !e.key.Before(n.key))
			if !ew || ahead || placed || n.a.Runway != e.a.Runway {
				continue
			}
			// Behind it at their merge fix, or ahead only by costing it more
			// than a tactical swap may (live, OKUFC, a DA62 joining 11 NM
			// out, moved up past TVS220 and TVS1568: minutes for each).
			tn, te, merges := firstMerge(n.a, e.a, s.opts.FinalNM)
			atMerge := merges && tn+SeparationTime(s.opts.MergeSpacingNM, mergeSpeed(n.a)) > te
			g, _, _ := s.gap(n.a, e.a, c)
			// No more than e can still lose before its final (live, OKJRU back
			// on a short downwind after a TCAS RA, moved up past DLH792 near
			// its final: 4m20s more for DLH792, sent around).
			costly := n.eta.Add(g).Sub(e.eta) > min(s.opts.TacticalSwapMaxCost, s.moveUpRoom(e.a.DistanceToGoNM))
			if !atMerge && !costly {
				continue
			}
			n.key = e.key.Add(time.Second)
			s.mu.Lock()
			s.keys[n.a.Callsign], s.first[n.a.Callsign] = n.key, n.key
			s.mu.Unlock()
			free[i], free[i+1] = free[i+1], free[i]
			changed = true
		}
		if !changed {
			break
		}
	}
	// Tactical swaps: two arrivals not yet fixed change places when that
	// cuts their delay by TacticalSwapGain or more and costs the one moved
	// back no more than TacticalSwapMaxCost; their keys change too, so the
	// next look keeps the new order (live, LKPR: OKYDV could land before
	// TVS223 turning base, which had room to extend). Not for an arrival a
	// controller placed (Move) or told to follow another (Behind), nor a
	// newcomer: it joins at the back first (first come, first served).
	s.mu.Lock()
	for i := 0; i+1 < len(free); i++ {
		a, b := &free[i], &free[i+1]
		_, am := s.manual[a.a.Callsign]
		_, bm := s.manual[b.a.Callsign]
		_, ab := s.behind[a.a.Callsign]
		_, bb := s.behind[b.a.Callsign]
		_, aw := prev[a.a.Callsign]
		_, bw := prev[b.a.Callsign]
		recent := now.Sub(s.swappedAt[a.a.Callsign]) < s.opts.TacticalSwapHold || now.Sub(s.swappedAt[b.a.Callsign]) < s.opts.TacticalSwapHold
		if !aw || !bw || am || bm || ab || bb || recent || !b.eta.Before(a.eta) {
			continue
		}
		// Not past one it meets at their merge fix level or behind.
		if tb, ta, ok := firstMerge(b.a, a.a, s.opts.FinalNM); ok && tb+SeparationTime(s.opts.MergeSpacingNM, mergeSpeed(b.a)) > ta {
			continue
		}
		gAB, _, _ := s.gap(a.a, b.a, c)
		gBA, _, _ := s.gap(b.a, a.a, c)
		// The pair alone: as ordered, A then B; swapped, B then A.
		delayAB := max(0, a.eta.Add(gAB).Sub(b.eta))
		delayBA := max(0, b.eta.Add(gBA).Sub(a.eta))
		// The one moved back loses no more than it can before its final
		// (moveUpRoom).
		if delayAB-delayBA < s.opts.TacticalSwapGain || delayBA > min(s.opts.TacticalSwapMaxCost, s.moveUpRoom(a.a.DistanceToGoNM)) {
			continue
		}
		a.key, b.key = b.key, a.key
		s.keys[a.a.Callsign], s.keys[b.a.Callsign] = a.key, b.key
		s.first[a.a.Callsign], s.first[b.a.Callsign] = a.key, b.key
		s.swappedAt[a.a.Callsign], s.swappedAt[b.a.Callsign] = now, now
		free[i], free[i+1] = free[i+1], free[i]
		i++ // a pair at a time
	}
	s.mu.Unlock()
	planned := fixed // sorted by landing time
	var lastFree *slot
	s.mu.Lock()
	slots, notBefore, ready := s.depSlots, s.notBefore, slices.Clone(s.depReady)
	protect, closed := maps.Clone(s.protect), slices.Clone(s.closed)
	s.mu.Unlock()
	protectedWhy := map[string]string{} // arrivals moved for a protected landing or a closed window: why
	gapped := map[string]float64{}      // arrivals behind a departure gap: its NM
	gapFor := map[string]string{}       // arrivals behind a gap for a departure not at the runway yet: whose (#1780)
	for k := range free {
		f := free[k]
		at := f.eta
		if at.Before(notBefore) {
			at = notBefore // the runway not yet its: after the old direction's departures
		}
		// Never before the one ahead of it in the order.
		ahead := lastFree
		// The last established one; a protected landing (a VIP's, far out,
		// at its own time) is not one to follow: those due well before it
		// land before it, the rest are kept out of its window below.
		for i := len(fixed) - 1; ahead == nil && i >= 0; i-- {
			if _, ok := protect[fixed[i].a.Callsign]; !ok || !prio[fixed[i].a.Callsign] {
				ahead = &fixed[i]
			}
		}
		if ahead != nil {
			g, _, _ := s.gap(ahead.a, f.a, c)
			// A departure gap in front of it, while departures wait (a wide
			// enough gap already is one).
			// None at the runway: one held on its stand (or taxiing out)
			// ready by the time the one ahead lands (#1780).
			forReady := slots <= 0 && len(ready) > 0 && !ahead.at.Before(ready[0].At)
			if (slots > 0 || forReady) && ahead.a.Runway == f.a.Runway {
				// A queue at the runway: two departures in one wider gap (a
				// double gap), less room off the arrivals than two single ones.
				n := 1
				if slots >= DoubleGapQueue {
					n = 2
				}
				// The gap it was given: kept (live, LKPR: OKBWJ's gap 10.5 and 6
				// NM by turns, its delay 62s, 4s, 2m54s, 4s within three minutes).
				s.mu.Lock()
				had, given := s.gapOf[f.a.Callsign]
				if given {
					n = min(had, n) // fewer waiting (held, heldSlots): a smaller gap
				}
				s.mu.Unlock()
				dg, nm := s.departureGap(ahead.a, f.a, c, n)
				// Not a new gap in front of one near its final that cannot lose
				// it with speed and its path: the next arrival takes it (offline
				// LKPR: THY1537 given 6.8 NM turning base, a minute it could not
				// lose; short on the final, sent around).
				if !given && dg > g && f.a.DistanceToGoNM-s.opts.FinalNM < gapAbsorbNM {
					with := at
					if t := ahead.at.Add(dg); t.After(with) {
						with = t
					}
					// A dog-leg this close adds at most the way still to fly.
					way := f.a.DistanceToGoNM - s.opts.FinalNM
					if a := PlanAbsorption(with.Sub(f.eta), way, ProcedureSpeedKts, MinProcedureSpeedKts); a.Left > 0 || a.ExtraNM > way {
						dg = 0
					}
				}
				if dg > 0 || given {
					s.mu.Lock()
					s.gapOf[f.a.Callsign] = n
					s.mu.Unlock()
					if dg > g {
						g = dg
						gapped[f.a.Callsign] = nm
					}
					if forReady {
						gapFor[f.a.Callsign] = ready[0].Callsign
						ready = ready[1:]
					} else {
						slots -= n
					}
				}
			}
			if at.Before(ahead.at.Add(g)) {
				at = ahead.at.Add(g)
			}
		}
		// In trail where its route merges with one landing before it.
		for _, p := range planned {
			if need := s.mergeDelay(p.a, p.at.Sub(p.eta), f.a); f.eta.Add(need).After(at) {
				at = f.eta.Add(need)
			}
		}
		for {
			moved := false
			for _, p := range planned {
				// Before p: f must land a gap before it; after: a gap after.
				gapAfter, _, _ := s.gap(p.a, f.a, c)
				gapBefore, _, _ := s.gap(f.a, p.a, c)
				// A protected landing (a VIP's): its runway its own a while
				// before and after it.
				pr, prot := protect[p.a.Callsign]
				prot = prot && prio[p.a.Callsign]
				if prot {
					gapAfter, gapBefore = max(gapAfter, pr.After), max(gapBefore, pr.Before)
				}
				if at.Before(p.at.Add(gapAfter)) && at.After(p.at.Add(-gapBefore)) {
					at = p.at.Add(gapAfter) // behind p
					moved = true
					if prot {
						protectedWhy[f.a.Callsign] = cmp.Or(pr.Why, "protected")
					}
				}
			}
			for _, w := range closed {
				if !at.Before(w.From) && at.Before(w.To) {
					at, moved = w.To, true
					protectedWhy[f.a.Callsign] = cmp.Or(w.Why, "protected")
				}
			}
			if !moved {
				break
			}
		}
		f.at = at
		free[k].at = at
		lastFree = &free[k]
		planned = append(planned, f)
		sort.SliceStable(planned, func(i, j int) bool { return planned[i].at.Before(planned[j].at) })
	}
	// Told to follow another (Behind): a spacing after it, whatever the
	// predictions; dropped once the one followed is out of the sequence.
	s.mu.Lock()
	for cs, lead := range s.behind {
		in := false
		for _, p := range planned {
			in = in || p.a.Callsign == lead
		}
		if !in {
			delete(s.behind, cs)
		}
	}
	behind := maps.Clone(s.behind)
	s.mu.Unlock()
	for range len(behind) + 1 {
		changed := false
		for i := range planned {
			lead, ok := behind[planned[i].a.Callsign]
			if !ok {
				continue
			}
			for j := range planned {
				if planned[j].a.Callsign != lead {
					continue
				}
				g, _, _ := s.gap(planned[j].a, planned[i].a, c)
				if earliest := planned[j].at.Add(g); planned[i].at.Before(earliest) {
					planned[i].at, changed = earliest, true
				}
			}
		}
		if !changed {
			break
		}
		sort.SliceStable(planned, func(i, j int) bool { return planned[i].at.Before(planned[j].at) })
	}
	out := make([]SequenceEntry, len(planned))
	for i, p := range planned {
		e := SequenceEntry{Callsign: p.a.Callsign, Number: i + 1, Wake: p.a.Wake, ETA: p.eta, Landing: p.at,
			Delay: p.at.Sub(p.eta), Fixed: p.a.Fixed, DistanceToGoNM: p.a.DistanceToGoNM, Runway: p.a.Runway}
		if i > 0 {
			e.Leader = planned[i-1].a.Callsign
			var g time.Duration
			g, e.SpacingNM, e.SpacingWhy = s.gap(planned[i-1].a, p.a, c)
			e.MinimumNM = s.minimumNM(planned[i-1].a, p.a, c)
			e.SeparationNM = s.separationNM(planned[i-1].a, p.a, c)
			if short := g - p.at.Sub(planned[i-1].at); short > 0 {
				e.ShortBy = short
			}
			if nm, ok := gapped[p.a.Callsign]; ok && planned[i-1].a.Callsign != "" {
				e.SpacingNM, e.SpacingWhy = nm, "departure gap"
				if dep := gapFor[p.a.Callsign]; dep != "" {
					e.SpacingWhy += " for " + dep
				}
			}
			if why, ok := protectedWhy[p.a.Callsign]; ok {
				e.SpacingWhy = why
			}
		}
		out[i] = e
	}
	s.report(now, out)
	return out
}

// report remembers the sequence at at and reports what changed.
func (s *ApproachSequencer) report(at time.Time, seq []SequenceEntry) {
	s.mu.Lock()
	var changes []SequenceChange
	now := map[string]bool{}
	for _, e := range seq {
		now[e.Callsign] = true
		delete(s.goneAt, e.Callsign)
		prev, had := s.last[e.Callsign]
		switch {
		case !had:
			changes = append(changes, SequenceChange{Runway: s.runway, Entry: e})
		case prev.Number != e.Number || absDuration(prev.Delay-e.Delay) >= s.opts.DelayStep:
			changes = append(changes, SequenceChange{Runway: s.runway, Entry: e, Previous: prev.Number})
		default:
			continue // unchanged: keep the reported values
		}
		s.last[e.Callsign] = e
	}
	for cs, e := range s.last {
		if !now[cs] {
			// Missing for a look: its place kept for GoneGrace.
			gone, ok := s.goneAt[cs]
			if !ok {
				s.goneAt[cs] = at
				continue
			}
			if at.Sub(gone) < s.opts.GoneGrace {
				continue
			}
			delete(s.goneAt, cs)
			delete(s.last, cs)
			delete(s.swappedAt, cs)
			delete(s.first, cs)
			// Its place moved by hand and its key go too (#97: the call sign
			// again later jumped to number 1).
			delete(s.manual, cs)
			delete(s.keys, cs)
			delete(s.behind, cs)
			delete(s.smooth, cs)
			delete(s.gapOf, cs)
			changes = append(changes, SequenceChange{Runway: s.runway, Entry: e, Previous: e.Number, Gone: true})
		}
	}
	s.seq = seq
	on := s.opts.OnChange
	s.mu.Unlock()
	if on != nil {
		for _, c := range changes {
			on(c)
		}
	}
}

func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}

// DistanceVia is the track distance in NM from pos to each point of route
// in turn, then to the threshold: for a route that starts at the point the
// aircraft flies to, as ArrivalController.ProcedureRoute gives it. Unlike
// DistanceToGo it does not look for the leg the aircraft is on, which a
// go-around's circuit — looping back past the final — would mislead.
func DistanceVia(pos airport.LatLon, route []airport.LatLon, threshold airport.LatLon) float64 {
	d, at := 0.0, pos
	for _, p := range append(append([]airport.LatLon(nil), route...), threshold) {
		d += calc.HaversineNM(at.Lat, at.Lon, p.Lat, p.Lon)
		at = p
	}
	return d
}

// RouteAhead is the part of route (the points of a route, in order) still
// to fly from pos: from the point after the leg it is nearest (the one it
// is heading for), as DistanceToGo counts it; all of it when pos is not
// at the route yet. For ConflictOptions.Route.
func RouteAhead(pos airport.LatLon, route []airport.LatLon) []airport.LatLon {
	return route[nextOnRoute(pos, route):]
}

// ProfileAhead is RouteAhead for a route with altitudes: the points still
// to fly from pos. For ConflictOptions.Profile.
func ProfileAhead(pos airport.LatLon, route []RoutePoint) []RoutePoint {
	pts := make([]airport.LatLon, len(route))
	for i, p := range route {
		pts[i] = p.Position
	}
	return route[nextOnRoute(pos, pts):]
}

// nextOnRoute is the index of the point of pts pos is heading for.
func nextOnRoute(pos airport.LatLon, pts []airport.LatLon) int {
	nm := func(a, b airport.LatLon) float64 { return calc.HaversineNM(a.Lat, a.Lon, b.Lat, b.Lon) }
	// The leg it is on: the one it is least off (the detour via pos is
	// shortest); before the first leg, it flies to the first point.
	next, best := 0, math.Inf(1)
	for i := 0; i+1 < len(pts); i++ {
		excess := nm(pts[i], pos) + nm(pos, pts[i+1]) - nm(pts[i], pts[i+1])
		if excess < best {
			best, next = excess, i+1
		}
	}
	if next == 1 && nm(pos, pts[1]) > nm(pts[0], pts[1]) {
		next = 0 // not at the route yet: to its first point
	}
	return next
}

// DistanceToGo is the track distance in NM from pos along route (the
// points still to fly, in order) to the threshold: from pos to the point
// of the route it is heading for — the one after the leg it is nearest —
// then on along the route and to the threshold.
func DistanceToGo(pos airport.LatLon, route []airport.LatLon, threshold airport.LatLon) float64 {
	nm := func(a, b airport.LatLon) float64 { return calc.HaversineNM(a.Lat, a.Lon, b.Lat, b.Lon) }
	pts := append(append([]airport.LatLon(nil), route...), threshold)
	next := nextOnRoute(pos, pts)
	d := nm(pos, pts[next])
	for i := next; i+1 < len(pts); i++ {
		d += nm(pts[i], pts[i+1])
	}
	return d
}

// Compression buffer (ApproachSequencer.gap): CompressionNMPer30Kts of
// extra spacing per 30 kt a follower is faster on final than its leader,
// at most DefaultCompressionMaxNM (SequencerOptions.CompressionMaxNM).
const (
	CompressionNMPer30Kts   = 1.0
	DefaultCompressionMaxNM = 2.0
)

// DefaultMergeSpacingNM is the spacing at a merge point: the 5 NM radar
// minimum away from the terminal area (ConflictOptions.MinNM) and a mile
// for the turns onto the common route.
const DefaultMergeSpacingNM = 6.0

// mergeKts is the least speed a time to a merge point is flown at.
const mergeKts = 150.0

// mergeDelay is the delay follow must lose before the first fix its route
// shares with lead, so it passes it MergeSpacingNM behind: lead at its
// speed now, late by leadDelay (absorbed on the way). A fix on the final
// is the final's spacing, and one follow reaches first plainly ahead is
// no merge it trails in.
func (s *ApproachSequencer) mergeDelay(lead ApproachAircraft, leadDelay time.Duration, follow ApproachAircraft) time.Duration {
	sep := s.opts.MergeSpacingNM
	if sep <= 0 || lead.Runway != follow.Runway {
		return 0
	}
	// Every fix they share outside the final, not only the first: a faster
	// one behind closes all along the common route (live, LKPR: RYR270 at
	// 210 kt 20 NM behind OKZWR, a PC-12 at 170, on LOMK8S).
	kl, kf := mergeSpeed(lead), mergeSpeed(follow)
	var need time.Duration
	first := true
	for _, ff := range follow.Fixes {
		if follow.DistanceToGoNM-ff.NM <= s.opts.FinalNM {
			break // on the final from here on
		}
		for _, lf := range lead.Fixes {
			if lf.Name != ff.Name {
				continue
			}
			tl := time.Duration(lf.NM/kl*float64(time.Hour)) + max(0, leadDelay)
			tf := time.Duration(ff.NM / kf * float64(time.Hour))
			if first && tf+SeparationTime(sep, kf) <= tl {
				return 0 // at the merge well before it: not in trail behind it
			}
			first = false
			need = max(need, tl+SeparationTime(sep, kl)-tf)
			break
		}
	}
	return need
}

// firstMerge is the time a and b take to the first fix their routes share
// outside the final (finalNM): false when they share none.
func firstMerge(a, b ApproachAircraft, finalNM float64) (time.Duration, time.Duration, bool) {
	ka, kb := mergeSpeed(a), mergeSpeed(b)
	for _, fa := range a.Fixes {
		if a.DistanceToGoNM-fa.NM <= finalNM {
			return 0, 0, false
		}
		for _, fb := range b.Fixes {
			if fb.Name == fa.Name && b.DistanceToGoNM-fb.NM > finalNM {
				return time.Duration(fa.NM / ka * float64(time.Hour)), time.Duration(fb.NM / kb * float64(time.Hour)), true
			}
		}
	}
	return 0, 0, false
}

// mergeSpeed is a's speed to a merge point: its ground speed now, at
// least mergeKts (TerminalKts before it reports one).
func mergeSpeed(a ApproachAircraft) float64 {
	if a.GroundKts < 1 {
		return TerminalKts
	}
	return max(mergeKts, a.GroundKts)
}

// finalKtsOf is a's approach speed on final (140 when not given).
func finalKtsOf(a ApproachAircraft) float64 {
	if a.FinalKts > 0 {
		return a.FinalKts
	}
	return 140
}

// smoothETA is an arrival's smoothed prediction.
type smoothETA struct {
	eta, at time.Time
}

// Predictions are smoothed over etaSmoothing: a turn, a gust or a speed
// change moves a prediction made from the speed now by tens of seconds and
// back, and the delays with it (live, LKPR: BAW1182 behind the same leader
// at 45s, 80s, 47s, 16s within a minute). A jump of etaSnap or more (a
// route changed) is taken at once.
const (
	etaSmoothing = 30 * time.Second
	etaSnap      = 2 * time.Minute
)

// smoothed is raw, callsign's prediction now, smoothed. s.mu not held.
func (s *ApproachSequencer) smoothed(now time.Time, callsign string, raw time.Time) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.smooth == nil {
		s.smooth = map[string]smoothETA{}
	}
	p, ok := s.smooth[callsign]
	if !ok || absDuration(raw.Sub(p.eta)) >= etaSnap || !now.After(p.at) {
		if !ok || !now.Before(p.at) {
			s.smooth[callsign] = smoothETA{raw, now}
		}
		if ok && !now.After(p.at) && absDuration(raw.Sub(p.eta)) < etaSnap {
			return p.eta
		}
		return raw
	}
	k := math.Min(1, float64(now.Sub(p.at))/float64(etaSmoothing))
	eta := p.eta.Add(time.Duration(float64(raw.Sub(p.eta)) * k))
	s.smooth[callsign] = smoothETA{eta, now}
	return eta
}

// gapAbsorbNM: an arrival this close to its final (FinalNM) is given a new
// departure gap only when it can lose the delay with speed and its path
// (PlanAbsorption); farther out, approach has the time and room.
const gapAbsorbNM = 25.0

// occupancy is how long a lands and keeps the runway: its wake's
// RunwayOccupancyIn on surface, or its own RunwayOccupancy when longer.
func (a ApproachAircraft) occupancy(surface RunwaySurface) time.Duration {
	return max(RunwayOccupancyIn(a.Wake, true, surface), a.RunwayOccupancy)
}

// CanOpenGap reports whether arrival a can still lose a departure gap
// opened in front of it: not established, and at least gapAbsorbNM to fly
// before its final (#1780: a gap refused while one could is approach's).
func (s *ApproachSequencer) CanOpenGap(a ApproachAircraft) bool {
	return !a.Fixed && a.DistanceToGoNM-s.opts.FinalNM >= gapAbsorbNM
}
