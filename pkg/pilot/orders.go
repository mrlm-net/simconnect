//go:build windows

package pilot

import (
	"errors"
	"fmt"
	"math"

	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/systems"
)

// Intent is what an order asks of the pilot flying (the player's or the
// crew's words, as a speech grammar gives them: its intent, heading, turn,
// altitude or flight level, climb or descend). The values are the crew
// grammar's intent strings, so Intent(result.Intent) converts.
type Intent string

const (
	OrderHeading  Intent = "heading"       // fly Order.Heading, turning Order.Turn
	OrderAltitude Intent = "altitude"      // climb or descend to Order.AltitudeFt or Order.FL
	OrderLevelOff Intent = "level_off"     // hold the altitude now
	OrderAPOn     Intent = "autopilot_on"  // the autopilot on: the copilot flies on it
	OrderAPOff    Intent = "autopilot_off" // the autopilot off: the controls go back to the pilot
)

// Turn is the way a heading order turns: TurnLeft, TurnRight, or "" the
// shorter way.
type Turn string

const (
	TurnLeft  Turn = "left"
	TurnRight Turn = "right"
)

// Vertical is the way an altitude order goes: VerticalClimb,
// VerticalDescend, or "" either.
type Vertical string

const (
	VerticalClimb   Vertical = "climb"
	VerticalDescend Vertical = "descend"
)

// Order is an order to the pilot flying (Engine.Order). Heading is
// magnetic, 1–360; AltitudeFt feet, or FL a flight level (FL × 100 ft)
// when AltitudeFt is 0.
type Order struct {
	Intent     Intent
	Heading    float64
	Turn       Turn
	AltitudeFt float64
	FL         int
	Vertical   Vertical
}

// ErrBadOrder: an order without what it needs (a heading 1–360, an
// altitude above 0), a turn or way not known, or a climb to below the
// altitude now (a descent to above it).
var ErrBadOrder = errors.New("pilot: bad order")

// orders are the orders in force: they go over ATC's clearance (a heading
// or altitude ordered wins over the cleared one until ATC's changes).
type orders struct {
	hdg     float64
	turn    Turn
	haveHdg bool
	alt     float64
	haveAlt bool
	// levelOff: hold the altitude of the next Update; ap: +1 on, −1 off,
	// for the next Update.
	levelOff bool
	ap       int
	// atc: the clearance the orders were given over; a new one from ATC
	// ends them.
	atcHdg, atcAlt float64
}

// Order gives the pilot flying an order, applied at the next Update: in a
// light aircraft (ClassGA) through the autopilot's heading, altitude and
// vertical speed; in an airliner as its heading and altitude clearance
// (the turn's way led by the heading bug). A heading or altitude from ATC
// that changes after the order replaces it.
func (e *Engine) Order(o Order) error {
	switch o.Intent {
	case OrderHeading:
		if o.Heading <= 0 || o.Heading > 360 {
			return fmt.Errorf("%w: heading %v", ErrBadOrder, o.Heading)
		}
		if o.Turn != "" && o.Turn != TurnLeft && o.Turn != TurnRight {
			return fmt.Errorf("%w: turn %q", ErrBadOrder, o.Turn)
		}
		e.ord.hdg, e.ord.turn, e.ord.haveHdg = o.Heading, o.Turn, true
		e.ord.atcHdg = e.lastATC.HeadingDeg
	case OrderAltitude:
		alt := o.AltitudeFt
		if alt == 0 {
			alt = float64(o.FL) * 100
		}
		if alt <= 0 {
			return fmt.Errorf("%w: no altitude", ErrBadOrder)
		}
		switch o.Vertical {
		case "":
		case VerticalClimb:
			if e.haveAlt && alt < e.lastAltFt-100 {
				return fmt.Errorf("%w: climb to %.0f ft from %.0f ft", ErrBadOrder, alt, e.lastAltFt)
			}
		case VerticalDescend:
			if e.haveAlt && alt > e.lastAltFt+100 {
				return fmt.Errorf("%w: descend to %.0f ft from %.0f ft", ErrBadOrder, alt, e.lastAltFt)
			}
		default:
			return fmt.Errorf("%w: vertical %q", ErrBadOrder, o.Vertical)
		}
		e.ord.alt, e.ord.haveAlt, e.ord.levelOff = alt, true, false
		e.ord.atcAlt = e.lastATC.AltitudeFt
	case OrderLevelOff:
		e.ord.levelOff = true
		e.ord.atcAlt = e.lastATC.AltitudeFt
	case OrderAPOn:
		e.ord.ap = 1
	case OrderAPOff:
		e.ord.ap = -1
	default:
		return fmt.Errorf("%w: intent %q", ErrBadOrder, o.Intent)
	}
	return nil
}

// withOrders is in with the orders in force over its clearance: the
// heading ordered (as the bug to set, leading a turn the long way round)
// and the altitude. A clearance from ATC that changed since an order ends
// that order. With no orders in is unchanged.
func (e *Engine) withOrders(in Input) Input {
	o := &e.ord
	if o.haveHdg && in.ATC.HeadingDeg != o.atcHdg {
		o.haveHdg, o.turn = false, ""
	}
	if (o.haveAlt || o.levelOff) && in.ATC.AltitudeFt != o.atcAlt {
		o.haveAlt, o.levelOff = false, false
	}
	if o.levelOff {
		o.alt, o.haveAlt, o.levelOff = math.Round(in.Air.AltFt/100)*100, true, false
	}
	if o.haveHdg {
		cur := calc.TrueToMagnetic(in.Air.Heading, in.MagVar)
		in.ATC.HeadingDeg = e.turnBug(cur, o.hdg)
	}
	if o.haveAlt {
		in.ATC.AltitudeFt = o.alt
	}
	return in
}

// turnBug is the heading bug for turning from cur to target (magnetic)
// the way ordered: the target itself the shorter way; the long way round
// a bug 90° ahead in the turn's direction until the target is within
// 150° that way (the autopilot turns the shorter way to a bug). The turn's
// way is forgotten once within 30° of the target.
func (e *Engine) turnBug(cur, target float64) float64 {
	d := angleDiff(cur, target) // right positive
	if math.Abs(d) < 30 {
		e.ord.turn = ""
	}
	switch e.ord.turn {
	case TurnRight:
		if d < 0 {
			d += 360
		}
	case TurnLeft:
		if d > 0 {
			d -= 360
		}
	}
	if math.Abs(d) > 150 {
		return norm360(cur + math.Copysign(90, d))
	}
	return target
}

// norm360 is h in (0, 360]: a heading as set (360, not 0).
func norm360(h float64) float64 {
	h = math.Mod(h, 360)
	if h <= 0 {
		h += 360
	}
	return h
}

// autopilotOrder acts on an autopilot order (OrderAPOn, OrderAPOff), once;
// true: this tick is done. Off: the autopilot off, the controls back to
// the pilot (ReasonAPOff; "Autopilot off, your controls" when the engine
// was flying), no take-over until TakeControl or an OrderAPOn. On: handed
// back or waiting, the engine takes the controls again (TakeControl:
// above the engage height on the autopilot); flying on it, the autopilot
// switched on if off; flying by hand (the take-off roll, the landing, a
// go-around) ignored.
func (e *Engine) autopilotOrder(in Input, out *Output) bool {
	switch e.ord.ap {
	case 0:
		return false
	case -1:
		e.ord.ap = 0
		e.act(in, out, set(systems.APMaster, false), true)
		if e.phase != PhaseTakeoff && e.phase != PhaseHandback {
			out.Say = append(out.Say, "Autopilot off", "Your controls")
		}
		e.handback(out, ReasonAPOff)
		return true
	}
	e.ord.ap = 0
	switch e.phase {
	case PhaseHandback, PhaseTakeoff:
		e.TakeControl()
	case PhaseClimb, PhaseCruise, PhaseDescent, PhaseApproach:
		if !in.State.AP.Master {
			e.act(in, out, set(systems.APMaster, true), true)
		}
	}
	return false
}
