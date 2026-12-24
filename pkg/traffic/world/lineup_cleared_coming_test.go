package world

import (
	"testing"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// clearedDep is a departure cleared for take-off (rolling through its
// holding point) or not.
type clearedDep struct {
	departureCtl
	takeoff bool
}

func (d *clearedDep) Cleared(action string) bool { return d.takeoff && action == "takeoff" }

// TestEnteringNowClearedComing (#1762 e): a departure cleared onto the
// runway and still taxiing to it holds the runway: no second is lined up.
func TestEnteringNowClearedComing(t *testing.T) {
	l := &airport.Layout{Runways: []airport.Runway{{Primary: airport.RunwayEnd{Name: "10"}, Secondary: airport.RunwayEnd{Name: "28"}}}}
	mk := func(tail string, takeoff bool) *controlled {
		it := &controlled{Tail: tail, dep: &clearedDep{takeoff: takeoff}}
		it.view.State, it.view.Runway = traffic.TaxiTaxiing.String(), "10"
		return it
	}
	first := mk("WIA970", true)
	second := mk("WIA520", false)
	rwy, _ := runwayOf(l, "10")
	if got := enteringNow([]*controlled{first, second}, l, rwy.Name(), "WIA520"); got != "WIA970" {
		t.Errorf("WIA970 cleared and taxiing onto it: held for %q", got)
	}
	first.dep = &clearedDep{}
	if got := enteringNow([]*controlled{first, second}, l, rwy.Name(), "WIA520"); got != "" {
		t.Errorf("WIA970 taxiing, not cleared: held for %q", got)
	}
}
