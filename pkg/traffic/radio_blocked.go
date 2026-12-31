package traffic

import (
	"math/rand/v2"
	"time"
)

// Blocked transmissions (UK CAA CAP 413 §2.79–2.81): "simultaneous
// transmissions ... effectively block all or part of intended messages",
// and whoever hears it says "blocked". Two cases are carried:
//
//   - two crews at once (§2.80): a crew calls while another crew's call is
//     still being said on the frequency. Its call goes out over the other
//     (Transmission.Blocked), the controller says "Transmission blocked, say
//     again", and both crews call again in turn.
//   - a clearance blocked for its crew (§2.81): the crew says
//     "Transmission blocked, Ruzyne Tower say again, CSA1" instead of its
//     readback, and the controller says the clearance again, read back
//     then. The station that blocked it is not heard (estimate: a carrier
//     or a call from outside the traffic).
//
// Opt-in (Radio.SetBlocking): with none, or shares of 0, the radio is as
// without it.

// RadioBlocking sets the blocked transmissions of a Radio.
type RadioBlocking struct {
	// Seed: the same seed and the same traffic block the same.
	Seed uint64
	// Crews is the share of crew calls made over another crew's call that
	// block (§2.80), at airport; nil none.
	Crews func(airport string) float64
	// Controller is the share of clearances read back that are blocked for
	// their crew (§2.81), at airport; nil none.
	Controller func(airport string) float64
	// StationOf is the station's name the crew says (§2.81), "" none.
	StationOf func(airport string, pos Position) string
	// Skip: nothing blocked for callsign on pos at airport (a station a
	// player works, an emergency).
	Skip func(airport string, pos Position, callsign string) bool
}

// SetBlocking sets the blocked transmissions (nil: none).
func (r *Radio) SetBlocking(b *RadioBlocking) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.blocking, r.blockRng = b, nil
	if b != nil {
		r.blockRng = rand.New(rand.NewPCG(b.Seed, 0x279))
	}
}

// crewCalls are the calls a crew starts an exchange with: those that can
// be blocked by, or block, another crew's (§2.80).
var crewCalls = map[Intent]bool{
	IntentCheckIn: true, IntentRequestClearance: true, IntentRequestStartUp: true, IntentRequestPushback: true,
	IntentRequestTaxi: true, IntentReadyDeparture: true, IntentHoldingShort: true, IntentVacated: true,
	IntentVFRForLanding: true, IntentRequestWeather: true, IntentRequestDirect: true, IntentRequestDescent: true,
	IntentRequestClimb: true, IntentRequestApproach: true, IntentEstablished: true, IntentCircuitReport: true,
	IntentRequestVisual: true,
}

// crewCall reports whether t is a crew's call starting an exchange, not
// said again.
func crewCall(t Transmission) bool {
	return t.Pilot && t.Callsign != "" && !t.verbatim && t.Params[ParamRepeat] == "" && crewCalls[t.Intent]
}

// blockShares are the shares for t at its airport, outside r.mu (the
// callbacks are the host's); 0, 0 when nothing may be blocked for it.
func (r *Radio) blockShares(t Transmission) (crews, controller float64) {
	r.mu.Lock()
	b := r.blocking
	r.mu.Unlock()
	if b == nil || t.Frequency == "" || t.Callsign == "" {
		return 0, 0
	}
	if r.opts.Uncontrolled != nil {
		if _, ok := r.opts.Uncontrolled(t.Airport); ok {
			return 0, 0 // no controller to say it: crews announce themselves
		}
	}
	if b.Skip != nil && b.Skip(t.Airport, t.Position, t.Callsign) {
		return 0, 0
	}
	if b.Crews != nil && crewCall(t) {
		crews = b.Crews(t.Airport)
	}
	if b.Controller != nil && !t.Pilot {
		controller = b.Controller(t.Airport)
	}
	return crews, controller
}

// overCrew reports whether crew call t, asked for at at, comes over
// another crew's call still being said on its frequency with nothing after
// it, and is blocked (share crews): that call, true. r.mu held.
func (r *Radio) overCrew(t Transmission, at time.Time, crews float64) (Transmission, bool) {
	if crews <= 0 || r.blockRng == nil {
		return Transmission{}, false
	}
	key := t.Airport + " " + t.Frequency
	last, ok := r.last[key]
	if !ok || !crewCall(last) || last.Blocked || last.Callsign == t.Callsign {
		return Transmission{}, false
	}
	end := last.At.Add(last.SpeakingTime())
	if at.Before(last.At) || !at.Before(end) || !r.busy[key].Equal(end.Add(time.Second)) {
		return Transmission{}, false
	}
	if until := r.busy["aircraft "+t.Airport+" "+t.Callsign]; at.Before(until) {
		return Transmission{}, false // the crew itself still talking
	}
	if r.blockRng.Float64() >= crews {
		return Transmission{}, false
	}
	return last, true
}

// afterBlocked follows crew call t, said over other (§2.80): the
// controller's "Transmission blocked, say again", then other's crew and
// t's call again, in turn, as said before.
func (r *Radio) afterBlocked(airport string, t, other Transmission) {
	b := TransmissionBlocked(t.Position, "")
	b.Airport, b.Frequency = t.Airport, t.Frequency
	r.transmit(airport, b, false)
	for _, again := range []Transmission{other, t} {
		again.At, again.Blocked, again.verbatim = time.Time{}, false, true
		again.Params = cloneParams(again.Params, ParamRepeat, "1")
		r.transmit(airport, again, false)
	}
}

// blockedForCrew reports whether controller's clearance t is blocked for
// its crew (§2.81, share controller): not one said again, nor a
// correction.
func (r *Radio) blockedForCrew(t Transmission, controller float64) bool {
	if controller <= 0 || t.Params[ParamRepeat] != "" || t.Params[ParamNoSlip] != "" || t.Intent == IntentCorrection {
		return false
	}
	if _, ok := Readback(t); !ok {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.blockRng != nil && r.blockRng.Float64() < controller
}

// crewBlocked is t's crew saying it was blocked (§2.81), then t again,
// read back in its turn.
func (r *Radio) crewBlocked(airport string, t Transmission) {
	station := ""
	r.mu.Lock()
	b := r.blocking
	r.mu.Unlock()
	if b != nil && b.StationOf != nil {
		station = b.StationOf(t.Airport, t.Position)
	}
	sa := PilotTransmissionBlocked(t.Position, station, t.Callsign)
	sa.Airport, sa.Frequency = t.Airport, t.Frequency
	r.transmit(airport, sa, false)
	again := t
	again.At = time.Time{}
	again.Params = cloneParams(t.Params, ParamRepeat, "1")
	r.Transmit(airport, again)
}
