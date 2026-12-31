package traffic

import (
	"slices"
	"strings"
	"time"
)

// Readback errors as violations (violations.go): a crew reads a clearance
// back wrong and the controller says "negative" and the right version (CAP
// 413 §2.71), or reads nothing back and the controller tells it to (§2.69:
// "If a readback is not received the pilot/driver will be instructed to do
// so"). Unlike the radio's variety (#721) each is reported (OnSlip), and on
// a station a player works the controller's part is left to the player.
// Opt-in (Radio.SetSlips): with none the radio is as without it.

// RadioSlips sets the readback errors of a Radio.
type RadioSlips struct {
	// Seed: the same seed and the same traffic slip the same.
	Seed uint64
	// Wrong and Missed are the shares of clearances read back that are
	// read back wrong, or not at all, for t; nil none.
	Wrong  func(t Transmission) float64
	Missed func(t Transmission) float64
	// Correct reports whether the controller of t corrects it (false: a
	// player works the station, theirs to catch); nil always.
	Correct func(t Transmission) bool
	// OnSlip is told of each slip: its kind, the clearance, what the crew
	// said (the wrong readback; empty for a missed one) and whether the
	// controller corrected it.
	OnSlip func(kind ViolationKind, t, said Transmission, corrected bool)
	// Silence: how long a crew is silent before the controller asks for a
	// missed readback (0: slipSilence, an estimate); Late: on a player's
	// station, before the crew reads it back on its own (0: slipLate, an
	// estimate).
	Silence, Late time.Duration
}

// The waits for a missed readback (estimates).
const (
	slipSilence = 8 * time.Second
	slipLate    = 20 * time.Second
)

// SetSlips sets the readback errors (nil: none).
func (r *Radio) SetSlips(s *RadioSlips) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.slips = s
	r.slipN = map[string]int{}
}

// slipOf is the slip of t, read back as rb, if any: ViolationReadback with
// the wrong readback and what the controller heard, ViolationMissedReadback,
// or "". r.mu held.
func (r *Radio) slipOf(t, rb Transmission) (ViolationKind, Transmission, map[string]string) {
	s := r.slips
	if s == nil || t.Pilot || t.Callsign == "" || t.Params[ParamRepeat] != "" || t.Params[ParamNoSlip] != "" || t.Intent == IntentCorrection || t.Params[ParamViolation] != "" {
		return "", Transmission{}, nil
	}
	if _, checked := readbackKeys[t.Intent]; !checked {
		return "", Transmission{}, nil // only what must be read back
	}
	n := r.slipN[t.Callsign]
	r.slipN[t.Callsign] = n + 1
	if s.Wrong != nil {
		if share := s.Wrong(t); ViolationRoll(s.Seed, ViolationReadback, t.Callsign, n, share) {
			if wrong, heard, ok := wrongReadbackOf(t, rb); ok {
				return ViolationReadback, wrong, heard
			}
		}
	}
	if s.Missed != nil {
		if share := s.Missed(t); ViolationRoll(s.Seed, ViolationMissedReadback, t.Callsign, n, share) {
			return ViolationMissedReadback, Transmission{}, nil
		}
	}
	return "", Transmission{}, nil
}

// wrongReadbackOf is wrongReadback with the first of t's numbers read
// back wrong (no draw: the slip's roll chose it), of those the
// controller checks (readbackKeys).
func wrongReadbackOf(t, rb Transmission) (Transmission, map[string]string, bool) {
	for _, k := range readbackErrorKeys {
		v := t.Params[k]
		if v == "" || wrongValue(k, v) == v || !strings.Contains(rb.Text, v) || !slices.Contains(readbackKeys[t.Intent], k) {
			continue
		}
		w := wrongValue(k, v)
		rb.Text = strings.Replace(rb.Text, v, w, 1)
		heard := map[string]string{}
		for a, b := range t.Params {
			heard[a] = b
		}
		heard[k] = w
		return rb, heard, true
	}
	return rb, nil, false
}

// sayReadbackSlip says the slip kind of t (read back as rb, wrong as
// wrong, heard so): the wrong readback, the controller's "negative" and
// the right one; or a silence, the controller's "read back" and the
// readback. On a player's station the controller says nothing: a wrong
// readback stands, a missed one comes late. at is when the crew answers.
func (r *Radio) sayReadbackSlip(airport string, kind ViolationKind, t, rb, wrong Transmission, heard map[string]string, at func() time.Time) {
	s := r.slips
	correct := s.Correct == nil || s.Correct(t)
	switch kind {
	case ViolationReadback:
		wrong.At = at()
		said := r.transmit(airport, wrong, false)
		if correct {
			if c, ok := CheckReadback(t, heard); !ok {
				c.At = time.Time{}
				c.Params = cloneParams(c.Params, ParamViolation, string(ViolationReadback))
				r.transmit(airport, c, false)
			}
			rb.At = at()
			r.transmit(airport, rb, false)
		}
		if s.OnSlip != nil {
			s.OnSlip(kind, t, said, correct)
		}
	case ViolationMissedReadback:
		wait := s.Silence
		if wait <= 0 {
			wait = slipSilence
		}
		if !correct {
			if wait = s.Late; wait <= 0 {
				wait = slipLate
			}
		}
		if correct {
			req := ReadBackRequest(t.Position, t.Callsign)
			req.Airport, req.Frequency, req.At = t.Airport, t.Frequency, r.ClearAt(t.Airport, t.Frequency).Add(wait)
			r.transmit(airport, req, false)
			rb.At = at()
		} else {
			rb.At = r.ClearAt(t.Airport, t.Frequency).Add(wait)
		}
		r.transmit(airport, rb, false)
		if s.OnSlip != nil {
			s.OnSlip(kind, t, Transmission{}, correct)
		}
	}
}
