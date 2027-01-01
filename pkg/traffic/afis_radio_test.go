package traffic

import "testing"

// TestCheckInAnswered: a departure's check-in where nobody has radar is
// answered "roger" with the climb (CAP 413 6.2), not "identified", and the
// climb is read back as after an identification.
func TestCheckInAnswered(t *testing.T) {
	tx := CheckInAnswered(PosDeparture, "WIA412", "flight level 120")
	if tx.Text != "WIA412, roger, climb to flight level 120" {
		t.Errorf("text %q", tx.Text)
	}
	if tx.Intent != IntentIdentified {
		t.Errorf("intent %q, want %q", tx.Intent, IntentIdentified)
	}
	rb, ok := Readback(tx)
	if !ok || rb.Text != "Climb to flight level 120, WIA412" {
		t.Errorf("readback %q %v", rb.Text, ok)
	}
	if s := CheckInAnswered(PosDeparture, "WIA412", "").Text; s != "WIA412, roger" {
		t.Errorf("no level: %q", s)
	}
	faa := tx
	faa.Phraseology = PhraseologyFAA
	if s := Say(faa).Text; s != "WIA412, roger, climb and maintain flight level 120" {
		t.Errorf("FAA: %q", s)
	}
	if s := Identified(PosDeparture, "WIA412", "flight level 120").Text; s != "WIA412, identified, climb to flight level 120" {
		t.Errorf("Identified changed: %q", s)
	}
}

// TestFinalReport: with no instrument approach the crew reports its final
// (CAP 413 4.90), a long final farther out (4.80 note), never a localizer.
func TestFinalReport(t *testing.T) {
	if s := FinalReport("WIA527", "10", false).Text; s != "Final runway 10, WIA527" {
		t.Errorf("final: %q", s)
	}
	if s := FinalReport("WIA527", "10", true).Text; s != "Long final runway 10, WIA527" {
		t.Errorf("long final: %q", s)
	}
	if s := EstablishedReportFor("WIA527", "10", ApproachVisual).Text; s != "Final runway 10, WIA527" {
		t.Errorf("EstablishedReportFor visual: %q", s)
	}
	if tx := FinalReport("WIA527", "10", false); tx.Intent != IntentEstablished || !tx.Pilot {
		t.Errorf("intent %q pilot %v", tx.Intent, tx.Pilot)
	}
}
