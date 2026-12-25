package world

import (
	"strings"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// departureReady is when departure it, held on its stand by ground for an
// arrival of its runway (holdForWayIn: "landing traffic to pass") or
// taxiing out further than departureGapLeadM, can be at its runway ready to
// line up behind a landing, from now (#1780): on its stand pairLeadS (push
// and start) and its taxi as its mover drives it (taxiForecast, as
// holdPointArrival counts it); taxiing, what is left of its taxi at
// TaxiSpeedKts. false: neither.
func (it *controlled) departureReady(v ControlView) (time.Duration, bool) {
	if it.dep == nil || v.Done {
		return 0, false
	}
	if v.State == "taxiing" && v.TaxiRemainingM > departureGapLeadM {
		return time.Duration(v.TaxiRemainingM / (traffic.TaxiSpeedKts * 1852 / 3600) * float64(time.Second)), true
	}
	if !strings.HasPrefix(v.GroundHeld, "landing traffic to pass") {
		return 0, false
	}
	switch it.dep.State() {
	case traffic.TaxiAwaitingPushback, traffic.TaxiAwaitingTaxi:
	default:
		return 0, false
	}
	r := it.dep.Route()
	if r == nil || len(r.Points) < 2 {
		return 0, false
	}
	it.mu.Lock()
	taxi, ok := it.taxiFc[r]
	model := it.view.Model
	it.mu.Unlock()
	if !ok {
		taxi = taxiForecast(r, model)
		it.mu.Lock()
		it.taxiFc = map[*airport.Route]float64{r: taxi}
		it.mu.Unlock()
	}
	return time.Duration((pairLeadS + taxi) * float64(time.Second)), true
}
