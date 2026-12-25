package world

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// Openings in the arrival stream for departures (#1780). Approach makes
// room for departures held on their stands by itself (SetDepartureReady);
// tower can also ask approach for a gap (POST /api/control/gap). An AI
// approach answers on its next sequencing pass with the gap it made, or
// why it cannot; a player working approach gets the request as an
// incoming coordination call (GET /api/control/gaps) and answers it
// (POST /api/control/gap/answer). The wording is the engine's own: no
// published phraseology for this coordination was read.

// Gap request states (GapRequestView.State).
const (
	GapAsked  = "asked"  // waiting for approach's answer
	GapOpen   = "open"   // approach opened it (Behind, Expect)
	GapUnable = "unable" // approach cannot (Why)
	GapUsed   = "used"   // its departures went
	GapUnused = "unused" // the arrival behind it landed with its departures still waiting
)

// GapRequestView is tower's request to approach for a gap in a runway's
// arrivals, and approach's answer.
type GapRequestView struct {
	ID     int      `json:"id"`
	ICAO   string   `json:"icao"`
	Runway string   `json:"runway"`
	Count  int      `json:"count"`
	For    []string `json:"for,omitempty"` // the departures it is for
	// By: the position that asked through the API (a player); "" the AI.
	By    string    `json:"by,omitempty"`
	At    time.Time `json:"at"`
	State string    `json:"state"`
	// Behind: the arrival the gap opens behind, landing at Expect: the
	// departure lines up behind it. Follow: the arrival after the gap.
	Behind string     `json:"behind,omitempty"`
	Follow string     `json:"follow,omitempty"`
	Expect *time.Time `json:"expect,omitempty"`
	Why    string     `json:"why,omitempty"`
	// ApproachPlayer: a player works approach and answers it.
	ApproachPlayer bool `json:"approachPlayer,omitempty"`
	until          time.Time
}

// DepartureGapView is the gap in its runway's arrivals approach opened for
// a departure (ControlView.Gap): it lines up behind Behind, landing at
// Expect, and is gone before Follow.
type DepartureGapView struct {
	Runway string    `json:"runway"`
	Behind string    `json:"behind"`
	Follow string    `json:"follow,omitempty"`
	Expect time.Time `json:"expect"`
}

// gapDesk keeps the gap requests and the gaps opened, under its own lock
// (views read it with cc.mu held).
type gapDesk struct {
	mu     sync.Mutex
	next   int
	reqs   []*GapRequestView
	forDep map[string]DepartureGapView // by departure call sign
}

// gapKeep: an answered request is listed this long after it was used,
// left unused or refused.
const gapKeep = 5 * time.Minute

func (d *gapDesk) ask(r GapRequestView) GapRequestView {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.next++
	r.ID, r.State = d.next, GapAsked
	d.reqs = append(d.reqs, &r)
	return r
}

func (d *gapDesk) list(icao string, now time.Time) []GapRequestView {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := []GapRequestView{}
	d.reqs = slices.DeleteFunc(d.reqs, func(r *GapRequestView) bool {
		return r.State != GapAsked && r.State != GapOpen && !r.until.IsZero() && now.Sub(r.until) > gapKeep
	})
	for _, r := range d.reqs {
		if icao == "" || r.ICAO == icao {
			out = append(out, *r)
		}
	}
	return out
}

func (d *gapDesk) departure(icao, tail string) *DepartureGapView {
	d.mu.Lock()
	defer d.mu.Unlock()
	if g, ok := d.forDep[icao+" "+tail]; ok {
		return &g
	}
	return nil
}

// open is the request for icao runway rwy still asked or open, nil none.
// d.mu held.
func (d *gapDesk) open(icao, rwy string) *GapRequestView {
	for _, r := range d.reqs {
		if r.ICAO == icao && r.Runway == rwy && (r.State == GapAsked || r.State == GapOpen) {
			return r
		}
	}
	return nil
}

// requested is how many gaps an open request on icao rwy asks for beyond
// have, the departures approach already makes room for.
func (d *gapDesk) requested(icao, rwy string, have int) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	r := d.open(icao, rwy)
	if r == nil || r.ApproachPlayer {
		return 0
	}
	return max(0, r.Count-have)
}

// gapPass is one sequencing pass of a runway, for the desk: its sequence,
// the arrivals sequenced, the departures waiting there in order, and
// whether a departure has gone (by call sign).
type gapPass struct {
	icao, rwy string
	seq       []traffic.SequenceEntry
	list      []traffic.ApproachAircraft
	waiting   []string
	gone      func(tail string) bool
}

// note records the gaps the pass opened (departure gap for X) and answers
// and settles the runway's request: an AI approach answers it with the
// first gap, or why there is none; an open one is used once its
// departures went, unused once the arrival after it landed without them.
// Returns the request settled unused, for the score.
func (d *gapDesk) note(now time.Time, p gapPass) *GapRequestView {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.forDep == nil {
		d.forDep = map[string]DepartureGapView{}
	}
	for tail, g := range d.forDep {
		if g.Runway == p.rwy && strings.HasPrefix(tail, p.icao+" ") {
			delete(d.forDep, tail)
		}
	}
	first := -1 // the first departure gap in the sequence
	for i, e := range p.seq {
		if !strings.HasPrefix(e.SpacingWhy, "departure gap") || e.Leader == "" || i == 0 {
			continue
		}
		if first < 0 {
			first = i
		}
		if dep, ok := strings.CutPrefix(e.SpacingWhy, "departure gap for "); ok {
			d.forDep[p.icao+" "+dep] = DepartureGapView{Runway: p.rwy, Behind: e.Leader, Follow: e.Callsign, Expect: p.seq[i-1].Landing}
		}
	}
	r := d.open(p.icao, p.rwy)
	if r == nil {
		return nil
	}
	if len(r.For) == 0 && len(p.waiting) > 0 {
		r.For = slices.Clone(p.waiting[:min(r.Count, len(p.waiting))])
	}
	for _, dep := range r.For {
		if g, ok := d.forDep[p.icao+" "+dep]; ok && r.State == GapOpen {
			r.Behind, r.Follow, r.Expect = g.Behind, g.Follow, &g.Expect
		}
	}
	gone := len(r.For) > 0
	for _, dep := range r.For {
		if !p.gone(dep) {
			gone = false
		}
	}
	if gone {
		r.State, r.until = GapUsed, now
		return nil
	}
	switch r.State {
	case GapAsked:
		if r.ApproachPlayer {
			return nil // the player answers it
		}
		if first < 0 {
			r.State, r.until = GapUnable, now
			r.Why = "unable: no arrival can lose the time"
			if len(p.list) == 0 {
				r.State, r.until, r.Why = GapOpen, time.Time{}, "no arrivals: the runway is free"
			}
			return nil
		}
		e := p.seq[first]
		at := p.seq[first-1].Landing
		r.State, r.Behind, r.Follow, r.Expect = GapOpen, e.Leader, e.Callsign, &at
		if first > 1 {
			r.Why = fmt.Sprintf("after %d arrivals", first)
		}
	case GapOpen:
		if r.Follow == "" {
			return nil
		}
		landed := true
		for _, e := range p.seq {
			if e.Callsign == r.Follow {
				landed = false
			}
		}
		if landed {
			r.State, r.until = GapUnused, now
			c := *r
			return &c
		}
	}
	return nil
}

// answer is a player approach's answer to the request id: "open" (it makes
// the gap by its own sequencing) or "unable". A refusal while an arrival
// could still lose the time is returned for the score.
func (d *gapDesk) answer(id int, what, why string, canLose bool, now time.Time) (GapRequestView, bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, r := range d.reqs {
		if r.ID != id {
			continue
		}
		if r.State != GapAsked {
			return *r, false, fmt.Errorf("gap request %d is %s, not asked", id, r.State)
		}
		switch what {
		case "open":
			r.State = GapOpen
		case "unable":
			r.State, r.until, r.Why = GapUnable, now, why
			return *r, canLose, nil
		default:
			return *r, false, fmt.Errorf("answer %q: open or unable", what)
		}
		return *r, false, nil
	}
	return GapRequestView{}, false, fmt.Errorf("no gap request %d", id)
}

// gapRequestBody is POST /api/control/gap.
type gapRequestBody struct {
	ICAO   string   `json:"icao"`
	Runway string   `json:"runway"`
	Count  int      `json:"count"`
	For    []string `json:"for"`
}

// gapAnswerBody is POST /api/control/gap/answer.
type gapAnswerBody struct {
	ID     int    `json:"id"`
	Answer string `json:"answer"`
	Why    string `json:"why"`
}

// registerGaps serves the gap requests (#1780): GET /api/control/gaps
// [?icao=], POST /api/control/gap (tower asks; as tower or the host) and
// POST /api/control/gap/answer (approach answers; as approach or the
// host). Asked through the API, a request is a player's: left unused, it
// is charged to the game (GameRules.GapUnused); a player approach's
// refusal while an arrival could still lose the time likewise
// (GapRefused).
func registerGaps(mux *http.ServeMux, center func(http.ResponseWriter) *controlCenter) {
	mux.HandleFunc("GET /api/control/gaps", func(w http.ResponseWriter, r *http.Request) {
		cc := center(w)
		if cc == nil {
			return
		}
		writeJSON(w, cc.gaps.list(strings.ToUpper(r.URL.Query().Get("icao")), cc.clock.Now()))
	})
	mux.HandleFunc("POST /api/control/gap", func(w http.ResponseWriter, r *http.Request) {
		cc := center(w)
		if cc == nil {
			return
		}
		as := positionOf(r)
		if as != "" && as != "all" && as != string(traffic.PosTower) {
			http.Error(w, "a gap is asked for by the tower", http.StatusForbidden)
			return
		}
		var b gapRequestBody
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		b.ICAO = strings.ToUpper(strings.TrimSpace(b.ICAO))
		if b.Count <= 0 {
			b.Count = max(1, len(b.For))
		}
		if b.ICAO == "" || b.Runway == "" {
			http.Error(w, "icao and runway", http.StatusBadRequest)
			return
		}
		if g, err := cc.graph(b.ICAO); err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		} else if _, _, ok := g.Layout.RunwayEnd(b.Runway); !ok {
			http.Error(w, fmt.Sprintf("no runway %s at %s", b.Runway, b.ICAO), http.StatusUnprocessableEntity)
			return
		}
		if len(cc.sequencesAt(b.ICAO)[b.Runway]) == 0 {
			// No arrivals: nothing to open, nothing to track or charge.
			writeJSON(w, GapRequestView{ICAO: b.ICAO, Runway: b.Runway, Count: b.Count, For: b.For, At: cc.clock.Now(), State: GapOpen, Why: "no arrivals: the runway is free"})
			return
		}
		cc.gaps.mu.Lock()
		busy := cc.gaps.open(b.ICAO, b.Runway) != nil
		cc.gaps.mu.Unlock()
		if busy {
			http.Error(w, fmt.Sprintf("a gap for %s %s is already asked for", b.ICAO, b.Runway), http.StatusConflict)
			return
		}
		by := as
		if by == "" {
			by = "all"
		}
		_, player := cc.core.staffedAt(b.ICAO, traffic.PosApproach, "")
		req := cc.gaps.ask(GapRequestView{ICAO: b.ICAO, Runway: b.Runway, Count: b.Count, For: b.For, By: by, At: cc.clock.Now(), ApproachPlayer: player})
		cc.log.printf("tower %s: gap asked of approach for %d departure(s) on %s %s", b.ICAO, b.Count, b.Runway, strings.Join(b.For, " "))
		writeJSON(w, req)
	})
	mux.HandleFunc("POST /api/control/gap/answer", func(w http.ResponseWriter, r *http.Request) {
		cc := center(w)
		if cc == nil {
			return
		}
		as := positionOf(r)
		if as != "" && as != "all" && as != string(traffic.PosApproach) {
			http.Error(w, "a gap is answered by approach", http.StatusForbidden)
			return
		}
		var b gapAnswerBody
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		canLose := false
		for _, req := range cc.gaps.list("", cc.clock.Now()) {
			if req.ID == b.ID && cc.canOpenGap != nil {
				canLose = cc.canOpenGap(req.ICAO, req.Runway)
			}
		}
		got, charge, err := cc.gaps.answer(b.ID, b.Answer, b.Why, canLose, cc.clock.Now())
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		if charge {
			cc.scoreGap(got, GameEventGapRefused)
		}
		writeJSON(w, got)
	})
}

// scoreGap charges a player's gap left unused (GapUnused) or refused while
// it could have been made (GapRefused) in a game at its airport.
func (cc *controlCenter) scoreGap(r GapRequestView, kind string) {
	g := cc.game
	if g == nil || r.By == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.On || g.ICAO != r.ICAO {
		return
	}
	if kind == GameEventGapRefused {
		g.event(cc.clock.Now(), kind, -g.Rules.GapRefused, tailsOf(r.For...), "approach refused a gap on %s while an arrival could lose the time", r.Runway)
		return
	}
	g.event(cc.clock.Now(), kind, -g.Rules.GapUnused, tailsOf(r.For...), "gap on %s behind %s asked for and not used", r.Runway, r.Behind)
}

// noteGaps hands a runway's sequencing pass to the gap desk (#1780) and
// keeps whether one of its arrivals could still lose a gap (canOpenGap).
func (q *sequences) noteGaps(now time.Time, icao, rwy string, s *traffic.ApproachSequencer, seq []traffic.SequenceEntry, list []traffic.ApproachAircraft, waiting []string, items []*controlled) {
	could := slices.ContainsFunc(list, s.CanOpenGap)
	q.mu.Lock()
	if q.gapCould == nil {
		q.gapCould = map[string]bool{}
	}
	q.gapCould[icao+" "+rwy] = could
	q.mu.Unlock()
	gone := func(tail string) bool {
		for _, it := range items {
			if it.Tail == tail && it.ICAO == icao && it.dep != nil {
				return it.dep.State() >= traffic.TaxiDeparting
			}
		}
		return true // removed: nothing left to wait for
	}
	unused := q.cc.gaps.note(now, gapPass{icao: icao, rwy: rwy, seq: seq, list: list, waiting: waiting, gone: gone})
	if unused != nil {
		q.cc.log.printf("tower %s: gap on %s behind %s not used (%s)", icao, rwy, unused.Behind, strings.Join(unused.For, " "))
		q.cc.scoreGap(*unused, GameEventGapUnused)
	}
}

// canOpenGap reports whether an arrival of icao rwy could still lose a
// gap at the last sequencing pass.
func (q *sequences) canOpenGap(icao, rwy string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.gapCould[icao+" "+rwy]
}
