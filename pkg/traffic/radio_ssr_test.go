package traffic

import "testing"

// The SSR instructions and "continue present heading" (Doc 4444 12.4.3,
// 12.4.1.3; JO 7110.65 5-3-3, 5-6-2), said and read back; an SSR code must
// be read back right.
func TestSquawkIdentPresentHeading(t *testing.T) {
	for _, c := range []struct {
		tx       Transmission
		said, rb string
	}{
		{Squawk(PosApproach, "CSA1", "4521"), "CSA1, squawk 4521", "Squawk 4521, CSA1"},
		{SquawkIdent(PosApproach, "CSA1"), "CSA1, squawk ident", "Squawk ident, CSA1"},
		{PresentHeading(PosDeparture, "CSA1", "247"), "CSA1, continue present heading", "Continue present heading, CSA1"},
	} {
		if c.tx.Text != c.said {
			t.Errorf("said %q, want %q", c.tx.Text, c.said)
		}
		rb, ok := Readback(c.tx)
		if !ok || rb.Text != c.rb {
			t.Errorf("%s: readback %q %v, want %q", c.tx.Intent, rb.Text, ok, c.rb)
		}
	}
	if tx := PresentHeading(PosDeparture, "CSA1", "247"); tx.Params[ParamHeading] != "247" {
		t.Errorf("present heading: ParamHeading %q, want the heading flown", tx.Params[ParamHeading])
	}
	// The FAA's words.
	for _, c := range []struct {
		in   Intent
		said string
	}{
		{IntentSquawk, "AAL1, squawk 4521"},
		{IntentSquawkIdent, "AAL1, ident"},
		{IntentPresentHeading, "AAL1, fly present heading"},
	} {
		tx := Say(Transmission{Phraseology: PhraseologyFAA, Callsign: "AAL1", Intent: c.in, Params: map[string]string{ParamSquawk: "4521", ParamHeading: "247"}})
		if tx.Text != c.said {
			t.Errorf("FAA %s: %q, want %q", c.in, tx.Text, c.said)
		}
	}
	// A wrong code read back is corrected.
	sq := Squawk(PosApproach, "CSA1", "4521")
	if c, ok := CheckReadback(sq, map[string]string{ParamSquawk: "4531"}); ok || c.Text != "CSA1, negative, squawk 4521" {
		t.Errorf("wrong code read back: %q %v", c.Text, ok)
	}
	if _, ok := CheckReadback(sq, map[string]string{ParamSquawk: "4521"}); !ok {
		t.Error("right code read back: corrected")
	}
}
