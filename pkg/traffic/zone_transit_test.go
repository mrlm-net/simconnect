package traffic

import "testing"

// TestZoneTransitPhrases: the CAP 413 6.71 exchange for a zone transit,
// with the readbacks.
func TestZoneTransitPhrases(t *testing.T) {
	for _, c := range []struct {
		tx   Transmission
		said string
	}{
		{RequestZoneTransit(PosApproach, "Greenfield Approach", "OKABC", TransitRequest{}), "Greenfield Approach, OKABC, request zone transit"},
		{RequestZoneTransit(PosApproach, "Greenfield Approach", "OKABC", TransitRequest{Service: "Traffic Service"}),
			"Greenfield Approach, OKABC, request Traffic Service and zone transit"},
		{RequestZoneTransit(PosApproach, "", "OKABC", TransitRequest{Type: "Cessna 172", From: "Seaton", To: "Borton", Position: "overhead Selden",
			Level: "altitude 2500 feet", Pressure: "Wessex 998 hectopascals", Estimate: "Hampton 03"}),
			"OKABC, Cessna 172, from Seaton to Borton, overhead Selden, altitude 2500 feet Wessex 998 hectopascals, VFR, estimating Hampton 03, request zone transit"},
		{RequestZoneTransit(PosTower, "Ruzyne Tower", "OKABC", TransitRequest{Type: "Cessna 172", Position: "10 miles north of Kladno",
			Level: "altitude 2500 feet", Via: []string{"NOVEMBER", "SIERRA"}}),
			"Ruzyne Tower, OKABC, Cessna 172, 10 miles north of Kladno, altitude 2500 feet, VFR, request zone transit via NOVEMBER and SIERRA"},
	} {
		if c.tx.Text != c.said || !c.tx.Pilot || c.tx.Intent != IntentPilotZoneTransit {
			t.Errorf("pilot said %q (pilot %v), want %q", c.tx.Text, c.tx.Pilot, c.said)
		}
		if _, ok := Readback(c.tx); ok {
			t.Errorf("%q: a request is not read back", c.said)
		}
	}
	if tx := PassYourMessage(PosApproach, "OKABC", "Greenfield Approach"); tx.Text != "OKABC, Greenfield Approach, pass your message" {
		t.Errorf("said %q", tx.Text)
	} else if _, ok := Readback(tx); ok {
		t.Errorf("pass your message is not read back")
	}
	for _, c := range []struct {
		tx       Transmission
		said, rb string
	}{
		{ZoneTransitClearance(PosApproach, "OKABC", ZoneTransit{Zone: "Greenfield Zone", Via: []string{"Hampton", "Littletown"}, MaxFt: 2500, QNHOf: "Greenfield", QNH: "1002"}),
			"OKABC, cleared to cross the Greenfield Zone, routing via Hampton and Littletown, VFR not above altitude 2500 feet, Greenfield QNH 1002",
			"Cleared to cross the Greenfield Zone, routing via Hampton and Littletown, VFR not above altitude 2500 feet, Greenfield QNH 1002, OKABC"},
		{ZoneTransitClearance(PosTower, "OKABC", ZoneTransit{Zone: "Ruzyne Zone", Via: []string{"NOVEMBER", "ALFA", "SIERRA"}, MaxFt: 2000, QNH: "1015", Squawk: "7001", ReportAt: "SIERRA"}),
			"OKABC, cleared to cross the Ruzyne Zone, routing via NOVEMBER, ALFA and SIERRA, VFR not above altitude 2000 feet, QNH 1015, squawk 7001, report at SIERRA",
			"Cleared to cross the Ruzyne Zone, routing via NOVEMBER, ALFA and SIERRA, VFR not above altitude 2000 feet, QNH 1015, squawk 7001, wilco, OKABC"},
		{ZoneTransitClearance(PosApproach, "OKABC", ZoneTransit{Zone: "Greenfield Zone", Track: "southerly", QNHOf: "Greenfield", QNH: "1002"}),
			"OKABC, cleared to cross the Greenfield Zone, on a southerly track, VFR, Greenfield QNH 1002",
			"Cleared to cross the Greenfield Zone, on a southerly track, VFR, Greenfield QNH 1002, OKABC"},
		{RemainOutside(PosApproach, "OKABC", "45", "40"), "OKABC, remain outside controlled airspace, expect joining clearance at 45, time is 40", "Wilco, OKABC"},
		{RemainOutside(PosApproach, "OKABC", "", ""), "OKABC, remain outside controlled airspace", "Wilco, OKABC"},
		{LeavingControlledAirspace(PosApproach, "OKABC", "Traffic Service", "Portland 1000"),
			"OKABC, roger, leaving controlled airspace, Traffic Service, Portland 1000", "Traffic Service, Portland 1000, OKABC"},
	} {
		if c.tx.Text != c.said || c.tx.Pilot {
			t.Errorf("said %q, want %q", c.tx.Text, c.said)
		}
		rb, ok := Readback(c.tx)
		if !ok || rb.Text != c.rb {
			t.Errorf("%q read back %q (%v), want %q", c.said, rb.Text, ok, c.rb)
		}
	}
	if tx := LeavingControlledAirspace(PosApproach, "OKABC", "", ""); tx.Text != "OKABC, roger, leaving controlled airspace" {
		t.Errorf("said %q", tx.Text)
	} else if _, ok := Readback(tx); ok {
		t.Errorf("nothing to read back")
	}
}

// TestZoneTransitCheckReadback: a transit read back with the wrong
// altitude or squawk gets the clearance again with "negative".
func TestZoneTransitCheckReadback(t *testing.T) {
	tx := ZoneTransitClearance(PosTower, "OKABC", ZoneTransit{Zone: "Ruzyne Zone", Via: []string{"NOVEMBER", "SIERRA"}, MaxFt: 2000, QNH: "1015", Squawk: "7001"})
	if _, ok := CheckReadback(tx, map[string]string{ParamLevel: "2000 feet", ParamQNH: "1015", ParamSquawk: "7001"}); !ok {
		t.Errorf("a right readback was refused")
	}
	c, ok := CheckReadback(tx, map[string]string{ParamLevel: "3000 feet", ParamQNH: "1015", ParamSquawk: "7001"})
	if ok || c.Text != "OKABC, negative, cleared to cross the Ruzyne Zone, routing via NOVEMBER and SIERRA, VFR not above altitude 2000 feet, QNH 1015, squawk 7001" {
		t.Errorf("wrong altitude: %q (%v)", c.Text, ok)
	}
	if _, ok := CheckReadback(tx, map[string]string{ParamLevel: "2000 feet", ParamQNH: "1015", ParamSquawk: "7010"}); ok {
		t.Errorf("a wrong squawk was taken")
	}
}
