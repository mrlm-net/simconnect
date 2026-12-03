package world

import (
	"errors"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// The controller's SSR instructions (Doc 4444 12.4.3) and direct to a fix
// by name: POST /api/control/{id}/squawk?code=4521, /ident, and
// /direct?fix=GOLOP for a departure handed over (an arrival's direct by
// name is /api/approach/{icao}/{callsign}/direct {"fix":"GOLOP"}).

// identPulse is how long the identification pulse (SPI) shows after "squawk
// ident": a Mode S transponder holds it 18 ± 1 s (ICAO Annex 10 Vol IV,
// the Mode S SPI; Mode A/C 15 to 30 s).
const identPulse = 18 * time.Second

// speaker is the position that says it: the one working it, else tower.
func (it *controlled) speaker() traffic.Position {
	it.mu.Lock()
	defer it.mu.Unlock()
	if it.atc != "" {
		return it.atc
	}
	return traffic.PosTower
}

// squawk gives it a new SSR code: four octal digits, never an emergency
// code (those are the crew's), and not while it squawks its emergency.
func (it *controlled) squawk(code string) error {
	if !validSquawk(code) {
		return fmt.Errorf("squawk %q: four octal digits (0–7), not 7500, 7600 or 7700", code)
	}
	it.mu.Lock()
	if it.emergencyLevel != "" {
		it.mu.Unlock()
		return fmt.Errorf("%s squawks %s: an emergency", it.Tail, traffic.EmergencySquawk)
	}
	it.view.Squawk = code
	it.mu.Unlock()
	it.say(traffic.Squawk(it.speaker(), it.Tail, code))
	it.cc.log.printf("%-6s squawk %s (the player)", it.Tail, code)
	it.cc.changed("control")
	return nil
}

// ident has its crew send the identification pulse: it shows (ControlView
// Ident) for identPulse. Only in the air: on the ground its transponder is
// not the radar's.
func (it *controlled) ident() error {
	it.mu.Lock()
	if it.view.OnGround {
		it.mu.Unlock()
		return errors.New("on the ground: squawk ident is for an aircraft in the air")
	}
	it.identUntil = it.cc.clock.Now().Add(identPulse)
	it.mu.Unlock()
	it.say(traffic.SquawkIdent(it.speaker(), it.Tail))
	it.cc.log.printf("%-6s squawk ident (the player)", it.Tail)
	it.cc.changed("control")
	return nil
}

// instructionSaid is what squawk, ident, a departure's direct ?fix=,
// heading ?present=1, heading ?heading=&turn= and climb ?level= would say (GET /api/control/{id}/{action}/phrase), with
// q their query; ok false for any other action. Nothing to say (no valid
// code, no fix) is an empty transmission.
func (it *controlled) instructionSaid(action string, q url.Values) (traffic.Transmission, bool) {
	switch {
	case action == "squawk":
		if code := q.Get("code"); validSquawk(code) {
			return traffic.Squawk(it.speaker(), it.Tail, code), true
		}
		return traffic.Transmission{}, true
	case action == "ident":
		return traffic.SquawkIdent(it.speaker(), it.Tail), true
	case action == "direct" && it.dep != nil && q.Has("fix"):
		if fix := strings.ToUpper(strings.TrimSpace(q.Get("fix"))); fix != "" {
			return traffic.ClearedDirectTo(traffic.PosDeparture, it.Tail, fix), true
		}
		return traffic.Transmission{}, true
	case action == "heading" && it.dep != nil && q.Get("present") == "1":
		return traffic.PresentHeading(traffic.PosDeparture, it.Tail, ""), true
	case action == "heading" && it.dep != nil && q.Has("heading"):
		// "turn left heading 270": the way told, else the shorter turn
		// from the heading it flies.
		hdg, err := strconv.ParseFloat(q.Get("heading"), 64)
		turn, terr := traffic.ParseTurn(q.Get("turn"))
		if err != nil || hdg < 1 || hdg > 360 || terr != nil {
			return traffic.Transmission{}, true
		}
		mv := it.cc.magVar(it.ICAO)
		trueDeg := math.Mod(hdg-mv+360, 360)
		if turn == "" {
			it.mu.Lock()
			now, id := it.view.Heading, it.objectID
			it.mu.Unlock()
			if it.cc.world != nil {
				for _, a := range it.cc.world.Aircraft() {
					if a.ObjectID == id && id != 0 {
						now = a.Heading
					}
				}
			}
			turn = traffic.TurnTo(now, trueDeg)
		}
		t := traffic.Vectored(it.Tail, traffic.Vector{HeadingDeg: trueDeg, Turn: turn}, mv)
		t.Position = traffic.PosDeparture
		return t, true
	case action == "climb" && it.dep != nil && q.Has("level"):
		ft, err := strconv.ParseFloat(q.Get("level"), 64)
		if err != nil || ft <= 0 {
			return traffic.Transmission{}, true
		}
		through, _ := strconv.ParseFloat(q.Get("through"), 64)
		ta := it.cc.taOf(it.ICAO)
		t := traffic.Climb(traffic.PosDeparture, it.Tail, ft, ta)
		if through > 0 || q.Get("expedite") == "1" {
			t = traffic.Expedited(t, throughSaid(through, ta))
		}
		return t, true
	}
	return traffic.Transmission{}, false
}

// directToFix clears a departure handed over direct to a fix of its SID
// ahead of it, by name ("proceed direct GOLOP"), and on along its route from
// there. A name not on its route, or behind it, is refused.
func (it *controlled) directToFix(name string) error {
	name = strings.ToUpper(strings.TrimSpace(name))
	if name == "" {
		return errors.New("direct: ?fix= a fix of its route")
	}
	it.mu.Lock()
	pos, alt, kts, id, fixes, done := it.view.Position, it.heightFt, it.view.GroundSpeed, it.objectID, it.fixes, it.dep != nil && it.view.State == traffic.TaxiComplete.String()
	it.mu.Unlock()
	if !done {
		return errors.New("not airborne and handed over yet")
	}
	if it.graph != nil {
		alt += it.graph.Layout.Altitude / 0.3048
	}
	for _, a := range it.cc.world.Aircraft() {
		if a.ObjectID == id && id != 0 {
			pos, alt, kts = a.Position, a.AltFt, a.GroundKts
		}
	}
	var fix *airFix
	for _, f := range fixesAhead(fixes, it.dep.ClimbRoute(pos)) {
		if f.Ident == name {
			fix = &f
			break
		}
	}
	if fix == nil {
		for _, f := range fixes {
			if f.Ident == name {
				return fmt.Errorf("%s: %w (passed)", name, traffic.ErrFixNotAhead)
			}
		}
		return fmt.Errorf("%s: %w", name, traffic.ErrFixNotAhead)
	}
	if err := it.cc.do(unlessRA(&it.tcasRA, func() error { return it.dep.DirectTo(pos, alt, kts, fix.LatLon) })); err != nil {
		return err
	}
	it.say(traffic.ClearedDirectTo(traffic.PosDeparture, it.Tail, fix.Ident))
	p := fix.LatLon
	it.mu.Lock()
	it.view.Instruction, it.view.InstructionAt = "direct "+fix.Ident, &p
	it.mu.Unlock()
	it.cc.log.printf("%-6s departure: direct %s (the player)", it.Tail, fix.Ident)
	return nil
}
