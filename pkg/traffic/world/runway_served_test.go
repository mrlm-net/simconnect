package world

import (
	"testing"

	"github.com/mrlm-net/simconnect/pkg/airport"
)

// TestRunwayLimitsServed: the runway limits carry the ends the airport's
// procedures serve, so the runway in use is one the traffic can fly
// (VECTOR.PRO #98: TNCM's procedures serve 10 only); a runway made the one
// in use is the supervisor's, whatever is published.
func TestRunwayLimitsServed(t *testing.T) {
	k := newCore(nil)
	l := &airport.Layout{ICAO: "TNCM"}
	if r := k.runwayLimits(&airport.Graph{Layout: l}, airport.Limits{}); r.Served != nil {
		t.Fatal("served ends before the procedures")
	}
	ten := []airport.Transition{{Runway: "10"}}
	k.setProcedures("TNCM", airport.Procedures{ICAO: "TNCM",
		Departures: []airport.Procedure{{Name: "PJM1", RunwayTransitions: ten}},
		Arrivals:   []airport.Procedure{{Name: "STAR1", RunwayTransitions: ten}},
		Approaches: []airport.Approach{{Name: "R10", Runway: "10"}}})
	r := k.runwayLimits(&airport.Graph{Layout: l}, airport.Limits{})
	if r.Served == nil || !r.Served("10") || r.Served("28") {
		t.Fatalf("served: want 10 and not 28")
	}
	if servedEnds(airport.Procedures{}) != nil {
		t.Error("an airport with no procedure serves every end")
	}
}
