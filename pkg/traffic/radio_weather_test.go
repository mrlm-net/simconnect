package traffic

import (
	"strings"
	"testing"
)

// TestWeatherPhrases: the weather operations' words and their readbacks.
func TestWeatherPhrases(t *testing.T) {
	for _, c := range []struct {
		tx       Transmission
		text, rb string
	}{
		{LVPBroadcast(PosTower, "Ruzyne Tower", true), "All stations, Ruzyne Tower, low visibility procedures in operation", ""},
		{LVPBroadcast(PosApproach, "Praha Approach", false), "All stations, Praha Approach, low visibility procedures cancelled", ""},
		{RunwayConditionBroadcast(PosTower, "Ruzyne Tower", "24", "runway 24 condition code 5 5 5, wet, braking action good"), "All stations, Ruzyne Tower, runway 24 condition code 5 5 5, wet, braking action good", ""},
		{RequestDeviation(PosApproach, "CSA1", "left"), "CSA1, request deviation left of track for weather", ""},
		{RequestWeatherHeading(PosDeparture, "CSA1", "270"), "CSA1, request heading 270 for weather", ""},
		{DeviationApproved(PosApproach, "CSA1", "left", "OKLUK"), "CSA1, deviation left approved, when able proceed direct OKLUK", "Deviating left, when able direct OKLUK, CSA1"},
		{DeviationApproved(PosApproach, "CSA1", "right", ""), "CSA1, deviation right approved, advise clear of weather", "Deviating right, wilco, CSA1"},
		{DeviationUnable(PosApproach, "CSA1", "left", "right", "120"), "CSA1, unable deviation left due traffic, turn right heading 120, advise clear of weather", "Turn right heading 120, wilco, CSA1"},
		{WeatherHeading(PosDeparture, "CSA1", "left", "270"), "CSA1, turn left heading 270, advise clear of weather", "Turn left heading 270, wilco, CSA1"},
		{ClearOfWeather(PosApproach, "CSA1", "OKLUK"), "CSA1, clear of weather, proceeding direct OKLUK", ""},
		{ClearOfWeather(PosApproach, "CSA1", ""), "CSA1, clear of weather", ""},
		{WeatherDirect(PosApproach, "CSA1", "OKLUK"), "CSA1, proceed direct OKLUK", "Direct OKLUK, CSA1"},
	} {
		if c.tx.Text != c.text {
			t.Errorf("%q, want %q", c.tx.Text, c.text)
		}
		if strings.Contains(strings.ToLower(c.tx.Text), "contaminated") {
			t.Errorf("contaminated said: %q", c.tx.Text)
		}
		rb, ok := Readback(c.tx)
		if c.rb == "" {
			if ok && !c.tx.Pilot {
				t.Errorf("%q read back: %q", c.text, rb.Text)
			}
			continue
		}
		if !ok || rb.Text != c.rb {
			t.Errorf("%q read back %q (%v), want %q", c.text, rb.Text, ok, c.rb)
		}
	}
	if OtherSide("left") != "right" || OtherSide("right") != "left" {
		t.Error("other side")
	}
}
