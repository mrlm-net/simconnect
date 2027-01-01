package traffic

import (
	"fmt"
	"strings"
	"testing"
)

// One greeting per station: a crew greets on its first call to a station,
// not again on a later first-call kind of call to the same station on the
// same frequency (live, LOWI: DLH2EH "Innsbruck Tower, good morning" on
// its final, then "Innsbruck Tower, Lufthansa 2EH, morning, runway 26
// vacated at A").
func TestCrewGreetsOncePerStation(t *testing.T) {
	r, said := varietyRadio(&Variety{Seed: 3, SayAgain: -1, ReadbackError: -1})
	for i := range 60 {
		cs := fmt.Sprintf("DLH%d", i)
		r.Transmit("LOWI", CheckIn(PosTower, "Innsbruck Tower", cs, "final runway 26", ""))
		r.Transmit("LOWI", CheckIn(PosTower, "Innsbruck Tower", cs, "runway 26 vacated", ""))
	}
	words := []string{"morning", "afternoon", "evening", "good day", "hello"}
	first, again := 0, 0
	for _, s := range *said {
		if !s.Pilot || s.Intent != IntentCheckIn {
			continue
		}
		greeted := false
		for _, w := range words {
			if strings.Contains(strings.ToLower(s.Text), w) {
				greeted = true
			}
		}
		switch {
		case !greeted:
		case strings.Contains(s.Text, "vacated"):
			again++
			if again <= 3 {
				t.Errorf("greeted the same station again: %q", s.Text)
			}
		default:
			first++
		}
	}
	if first == 0 {
		t.Errorf("no first call greeted in 60")
	}
	if again > 0 {
		t.Errorf("%d of 60 greeted the same station twice", again)
	}
}
