package world

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/nav"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// Runway closures (traffic ideas: works, a NOTAM). A closed runway is never
// chosen for departures or arrivals (nav.RunwayLimits.Closed): the traffic,
// its ATC, the ATIS and the host's player runway follow, and flights on it
// change runway as with a wind change. With none open at an airport, no new
// flights are started there until one opens.

type closures struct {
	mu sync.Mutex
	by map[string][]string // ICAO → runway names closed
	// use: ICAO → the runway end made the runway in use (UseRunway).
	use map[string]string
	// held: ICAO → runways held for a while (HoldRunway): no clearances on
	// them, the runway in use kept.
	held map[string][]string
}

// HoldRunway holds runway (its name "06/24", or an end "24") at icao for a
// while, or releases it (held false): no line-up, take-off or landing on it
// (ours on a short final go around), as when closed, but it stays the
// runway in use: no runway change for a few minutes' stop, as the rescue
// vehicles on it after an emergency landing.
func (w *World) HoldRunway(icao, runway string, held bool) {
	icao, runway = strings.ToUpper(strings.TrimSpace(icao)), strings.ToUpper(strings.TrimSpace(runway))
	c := w.st.core.closures()
	c.mu.Lock()
	if c.held == nil {
		c.held = map[string][]string{}
	}
	list := slices.DeleteFunc(c.held[icao], func(s string) bool { return s == runway })
	if held {
		list = append(list, runway)
	}
	if len(list) == 0 {
		delete(c.held, icao)
	} else {
		c.held[icao] = list
	}
	c.mu.Unlock()
	state := "released"
	if held {
		state = "held: no clearances on it"
	}
	w.st.core.log.printf("%s: runway %s %s", icao, runway, state)
}

// shut is icao's runways closed or held: no clearances on them.
func (k *core) shut(icao string) []string {
	c := k.closures()
	c.mu.Lock()
	defer c.mu.Unlock()
	icao = strings.ToUpper(icao)
	return append(slices.Clone(c.by[icao]), c.held[icao]...)
}

// UseRunway makes runway end ("24") the runway in use at icao, for
// departures and arrivals, whatever the wind ("" gives it back to the
// wind): a supervisor's choice, as a scenario sets it. It changes as any
// runway change, planned (the departures under way finish on the old one).
func (w *World) UseRunway(icao, end string) {
	icao, end = strings.ToUpper(strings.TrimSpace(icao)), strings.ToUpper(strings.TrimSpace(end))
	c := w.st.core.closures()
	c.mu.Lock()
	if c.use == nil {
		c.use = map[string]string{}
	}
	if end == "" {
		delete(c.use, icao)
	} else {
		c.use[icao] = end
	}
	c.mu.Unlock()
	if end == "" {
		w.st.core.log.printf("%s: runway in use by the wind again", icao)
	} else {
		w.st.core.log.printf("%s: runway %s made the runway in use", icao, end)
	}
}

// ErrRunwayClosed: a runway made the runway in use (SetRunwayInUse) is
// closed; ErrNoSuchRunway: the airport has no such runway end.
var (
	ErrRunwayClosed = errors.New("runway closed")
	ErrNoSuchRunway = errors.New("no such runway")
)

// SetRunwayInUse is UseRunway refusing what the airport could not use:
// ErrNoSuchRunway for an end its layout (when loaded) has not, ErrRunwayClosed
// for one closed (CloseRunway), nothing changed (VECTOR.PRO ask #94: a closed
// end was kept and answered, while the field used another). "" gives the
// runway in use back to the wind.
func (w *World) SetRunwayInUse(icao, end string) error {
	icao, end = strings.ToUpper(strings.TrimSpace(icao)), strings.ToUpper(strings.TrimSpace(end))
	if end != "" {
		lim := nav.RunwayLimits{Closed: w.st.core.closed(icao)}
		// Closed by either end: the runway is (nav: closedRunway).
		name, closed := end, lim.ClosedEnd(end)
		if l, ok := w.st.cache.Layout(icao); ok && l != nil {
			r, _, ok := l.RunwayEnd(end)
			if !ok {
				return fmt.Errorf("%w: %s has no runway %s", ErrNoSuchRunway, icao, end)
			}
			name = r.Primary.Name + "/" + r.Secondary.Name
			closed = lim.ClosedEnd(r.Primary.Name) || lim.ClosedEnd(r.Secondary.Name)
		}
		if closed {
			return fmt.Errorf("%w: runway %s at %s is closed", ErrRunwayClosed, name, icao)
		}
	}
	w.UseRunway(icao, end)
	return nil
}

// usedRunway is the runway end made the runway in use at icao ("" none).
func (k *core) usedRunway(icao string) string {
	c := k.closures()
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.use[strings.ToUpper(icao)]
}

func (k *core) closures() *closures {
	k.closedOnce.Do(func() { k.runwaysClosed = &closures{by: map[string][]string{}} })
	return k.runwaysClosed
}

// closed is icao's closed runways.
func (k *core) closed(icao string) []string {
	c := k.closures()
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.by[strings.ToUpper(icao)])
}

// CloseRunway closes runway (its name "06/24", or an end "24") at icao, or
// opens it again (closed false).
func (w *World) CloseRunway(icao, runway string, closed bool) {
	w.st.core.setClosed(icao, runway, closed)
}

// setClosed is CloseRunway (the weather operations close a runway by its
// surface the same way).
func (k *core) setClosed(icao, runway string, closed bool) {
	icao, runway = strings.ToUpper(strings.TrimSpace(icao)), strings.ToUpper(strings.TrimSpace(runway))
	c := k.closures()
	c.mu.Lock()
	list := slices.DeleteFunc(c.by[icao], func(s string) bool { return s == runway })
	if closed {
		list = append(list, runway)
	}
	if len(list) == 0 {
		delete(c.by, icao)
	} else {
		c.by[icao] = list
	}
	c.mu.Unlock()
	state := "open again"
	if closed {
		state = "closed"
	}
	k.log.printf("%s: runway %s %s", icao, runway, state)
}

// ClosedRunways are the runways closed at icao.
func (w *World) ClosedRunways(icao string) []string { return w.st.core.closed(icao) }

// allClosed reports whether every runway of l is closed.
func (k *core) allClosed(l *airport.Layout) bool {
	if l == nil || len(l.Runways) == 0 {
		return false
	}
	lim := nav.RunwayLimits{Closed: k.closed(l.ICAO)}
	for _, r := range l.Runways {
		if !lim.ClosedEnd(r.Primary.Name) && !lim.ClosedEnd(r.Secondary.Name) {
			return false
		}
	}
	return true
}

// registerClosures serves GET /api/closures?icao= (the closed runways) and
// POST /api/closures {icao, runway, closed}.
func registerClosures(mux *http.ServeMux, w *World) {
	mux.HandleFunc("GET /api/closures", func(rw http.ResponseWriter, r *http.Request) {
		writeJSON(rw, map[string]any{"closed": w.ClosedRunways(strings.ToUpper(r.URL.Query().Get("icao")))})
	})
	mux.HandleFunc("POST /api/closures", func(rw http.ResponseWriter, r *http.Request) {
		var req struct {
			ICAO   string `json:"icao"`
			Runway string `json:"runway"`
			Closed bool   `json:"closed"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ICAO == "" || req.Runway == "" {
			http.Error(rw, "icao and runway needed", http.StatusBadRequest)
			return
		}
		w.CloseRunway(req.ICAO, req.Runway, req.Closed)
		writeJSON(rw, map[string]any{"closed": w.ClosedRunways(req.ICAO)})
	})
	// POST /api/runway-use {icao, runway}: the runway in use set ("" back
	// to the wind); a closed runway or one the airport has not is refused.
	mux.HandleFunc("POST /api/runway-use", func(rw http.ResponseWriter, r *http.Request) {
		var req struct {
			ICAO   string `json:"icao"`
			Runway string `json:"runway"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ICAO == "" {
			http.Error(rw, "icao needed", http.StatusBadRequest)
			return
		}
		// A closed runway, or one the airport has not, is refused, nothing
		// changed (409, 404), as the field would not use it (#94 VECTOR.PRO).
		if err := w.SetRunwayInUse(req.ICAO, req.Runway); err != nil {
			code := http.StatusConflict
			if errors.Is(err, ErrNoSuchRunway) {
				code = http.StatusNotFound
			}
			http.Error(rw, err.Error(), code)
			return
		}
		writeJSON(rw, map[string]any{"use": w.st.core.usedRunway(req.ICAO)})
	})
}

// closedGoAroundNM: ours on a final this close to a runway that closes go
// around; farther out they are re-sequenced (another runway) or held.
const closedGoAroundNM = 4.0

// An airport with every runway closed (closures.go): our arrivals still in
// the air hold at their STAR's fix ("all runways at LKPR are closed, expect
// holding"); a runway open again, the sequence releases them as from any
// hold. Held divertAfter, each diverts to the nearest other airport
// (the worldwide list, divertMinNM or more away): sent direct toward it and
// gone once divertAwayNM from the airport (or after divertGoneAfter).
const (
	divertAfter     = 20 * time.Minute
	divertMinNM     = 30.0
	divertAwayNM    = 25.0
	divertGoneAfter = 8 * time.Minute
	divertAheadNM   = 40.0 // the point it is sent direct to, toward the alternate
)

// closedHold is an arrival held for a closed airport.
type closedHold struct {
	icao      string
	since     time.Time
	to        string    // the alternate, once diverting
	divertsAt time.Time // when the diversion was given
	crew      bool      // the crew's own, not for a closure (#1411)
}

// alternate is the nearest airport to icao's position at least divertMinNM
// away with a four-letter ICAO code; "" none known.
func (q *sequences) alternate(icao string, at airport.LatLon) string {
	return q.alternateWhere(icao, at, nil)
}

// alternateWhere is alternate among the airports ok takes (nil: any): the
// weather's diversions never go to one unlandable (weather_holds.go).
func (q *sequences) alternateWhere(icao string, at airport.LatLon, ok func(string) bool) string {
	type cand struct {
		code string
		d    float64
	}
	var cands []cand
	st := q.s.st
	st.mu.Lock()
	for code, r := range st.airportRefs {
		if code == icao || len(code) != 4 || strings.IndexFunc(code, func(c rune) bool { return c < 'A' || c > 'Z' }) >= 0 {
			continue
		}
		if d := calc.HaversineNM(at.Lat, at.Lon, r.Position.Lat, r.Position.Lon); d >= divertMinNM {
			cands = append(cands, cand{code, d})
		}
	}
	st.mu.Unlock()
	// Nearest first (ties by code: the same every time); ok asked outside
	// the lock.
	slices.SortFunc(cands, func(a, b cand) int {
		if a.d != b.d {
			return cmp.Compare(a.d, b.d)
		}
		return strings.Compare(a.code, b.code)
	})
	for _, c := range cands {
		if ok == nil || ok(c.code) {
			return c.code
		}
	}
	return ""
}

// divertPoint is the point an arrival leaving field is sent direct to, toward
// its alternate.
func divertPoint(field, alternate airport.LatLon) airport.LatLon {
	brg := calc.BearingDegrees(field.Lat, field.Lon, alternate.Lat, alternate.Lon)
	lat, lon := calc.DisplaceByHeading(field.Lat, field.Lon, brg, divertAheadNM*1852)
	return airport.LatLon{Lat: lat, Lon: lon}
}

// divertGone removes a diverting arrival once it is out of the area: true
// when it did.
func (q *sequences) divertGone(now time.Time, it *controlled, cs string, ch *closedHold, field airport.LatLon) bool {
	it.mu.Lock()
	pos := it.view.Position
	it.mu.Unlock()
	if calc.HaversineNM(pos.Lat, pos.Lon, field.Lat, field.Lon) >= divertAwayNM || now.Sub(ch.divertsAt) >= divertGoneAfter {
		q.cc.log.printf("%-6s diverted to %s: out of the area", cs, ch.to)
		_ = q.cc.remove(it)
		q.mu.Lock()
		delete(q.closedHolds, cs)
		q.mu.Unlock()
		return true
	}
	return false
}

// crewDivert has tail's crew divert (#1411): the alternate's code, "" none
// known. Flown by flyDiversion, once its go-around lets it leave.
func (q *sequences) crewDivert(icao, tail string) string {
	g, err := q.cc.graph(icao)
	if err != nil {
		return ""
	}
	to := q.alternate(icao, airport.LatLon{Lat: g.Layout.Latitude, Lon: g.Layout.Longitude})
	if to == "" {
		return ""
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closedHolds == nil {
		q.closedHolds = map[string]*closedHold{}
	}
	q.closedHolds[tail] = &closedHold{icao: icao, to: to, crew: true}
	return to
}

// crewDiverting reports whether tail's crew has decided to divert.
func (q *sequences) crewDiverting(tail string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	ch := q.closedHolds[tail]
	return ch != nil && ch.crew
}

// flyDiversion flies a crew's diversion: true when tail has one, which leaves
// it out of the sequence. Direct toward the alternate as soon as its go-around
// allows, then gone once out of the area.
func (q *sequences) flyDiversion(now time.Time, icao string, it *controlled, e traffic.SequenceEntry) bool {
	q.mu.Lock()
	ch := q.closedHolds[e.Callsign]
	q.mu.Unlock()
	if ch == nil || !ch.crew {
		return false
	}
	g, err := q.cc.graph(icao)
	if err != nil {
		return true
	}
	field := airport.LatLon{Lat: g.Layout.Latitude, Lon: g.Layout.Longitude}
	if ch.divertsAt.IsZero() {
		st := q.s.st
		st.mu.Lock()
		r := st.airportRefs[ch.to]
		st.mu.Unlock()
		if q.cc.do(func() error { _, _, err := it.arr.DirectTo(divertPoint(field, r.Position)); return err }) == nil {
			ch.divertsAt = now
		}
		return true
	}
	q.divertGone(now, it, e.Callsign, ch, field)
	return true
}

// closedAirport handles arrival it at icao with every runway closed: true
// when it did (held, diverting or gone).
func (q *sequences) closedAirport(now time.Time, icao string, it *controlled, e traffic.SequenceEntry) bool {
	g, err := q.cc.graph(icao)
	if err != nil {
		return false
	}
	field := airport.LatLon{Lat: g.Layout.Latitude, Lon: g.Layout.Longitude}
	q.mu.Lock()
	if q.closedHolds == nil {
		q.closedHolds = map[string]*closedHold{}
	}
	ch := q.closedHolds[e.Callsign]
	q.mu.Unlock()
	if ch != nil && ch.to != "" {
		q.divertGone(now, it, e.Callsign, ch, field)
		return true
	}
	if _, _, holding := it.arr.Holding(); holding {
		if ch == nil {
			ch = &closedHold{icao: icao, since: now}
			q.mu.Lock()
			q.closedHolds[e.Callsign] = ch
			q.mu.Unlock()
		}
		if now.Sub(ch.since) < divertAfter {
			return true // kept holding while closed
		}
		to := q.alternate(icao, field)
		if to == "" {
			return true // nowhere known to go: holds on
		}
		if err := q.cc.do(it.arr.LeaveHold); err != nil {
			return true
		}
		st := q.s.st
		st.mu.Lock()
		r := st.airportRefs[to]
		st.mu.Unlock()
		_ = q.cc.do(func() error { _, _, err := it.arr.DirectTo(divertPoint(field, r.Position)); return err })
		ch.to, ch.divertsAt = to, now
		tx := traffic.Divert(e.Callsign, icao, to)
		it.call(traffic.PosApproach, prioApproach, func() { it.say(tx) })
		q.cc.log.printf("%-6s %s closed %s: diverting to %s", e.Callsign, icao, now.Sub(ch.since).Round(time.Minute), to)
		return true
	}
	if ch != nil {
		return false // told already, no fix to hold at: on as it goes
	}
	// Not holding yet: told once, then held at its STAR's fix.
	tx := traffic.AirportClosed(e.Callsign, icao)
	it.call(traffic.PosApproach, prioApproach, func() { it.say(tx) })
	q.mu.Lock()
	q.closedHolds[e.Callsign] = &closedHold{icao: icao, since: now}
	q.mu.Unlock()
	return q.enterHold(now, icao, it, e, divertAfter, q.cc.do) == nil
}

// openAgain forgets the closure holds at icao (a runway open again): the
// sequence releases them as from any hold.
func (q *sequences) openAgain(icao string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for cs, ch := range q.closedHolds {
		if ch.icao == icao && ch.to == "" {
			delete(q.closedHolds, cs)
		}
	}
}

// closedClearances is the tower's decision on a closed runway: no line-up,
// take-off or landing; ours on a final within closedGoAroundNM go around;
// crossing stays allowed.
func closedClearances(c *traffic.RunwayClearances, list []traffic.RunwayUser) {
	c.LineUp, c.Takeoff, c.Land, c.LineUpBehind, c.CrossBehind, c.LineUpBehindDeparting = nil, nil, nil, nil, nil, nil
	if c.Waiting == nil {
		c.Waiting = map[string]string{}
	}
	for _, u := range list {
		if u.Other {
			continue
		}
		if u.Arrival && u.Phase == traffic.RunwayFinal && u.DistanceNM <= closedGoAroundNM && !slices.Contains(c.GoAround, u.Callsign) {
			c.GoAround = append(c.GoAround, u.Callsign)
		}
		c.Waiting[u.Callsign] = "runway closed"
	}
}

// usedRunwayWindKts: the wind limits of a runway made the one in use
// (UseRunway), well past any wind it meets.
const usedRunwayWindKts = 99.0
