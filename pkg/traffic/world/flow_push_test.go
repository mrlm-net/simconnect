package world

import (
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// TestPushHeldPhraseWithFlow: a push held for an arrival taxiing behind it
// (TestDepartHeldNotStale's bed) is told so in CAP 413 §4.11's words with
// flow operations in force, "negative. Expect … delay due B738 taxiing
// behind", and as before without them, "standby, traffic passing behind".
func TestPushHeldPhraseWithFlow(t *testing.T) {
	for _, flow := range []bool{false, true} {
		b := newJWBed(t)
		var said []string
		b.cc.radio = traffic.NewRadio(traffic.RadioOptions{Now: b.cc.clock.Now, OnTransmission: func(x traffic.Transmission) { said = append(said, x.Text) }})
		if flow {
			x := b.cc.core.flowOps()
			x.cfg, x.flights, x.regFrom = &FlowOps{Mode: traffic.FlowScripted}, map[string]*flowFlight{}, map[string]time.Time{}
		}
		c26, err := b.g.Layout.ParkingIndex("C26")
		if err != nil {
			t.Fatal(err)
		}
		c27, err := b.g.Layout.ParkingIndex("C27")
		if err != nil {
			t.Fatal(err)
		}
		st := b.g.Layout.Parking[c26]
		end := airport.LatLon{Lat: 50.10439, Lon: 14.26463}
		var area []airport.LatLon
		for f := 0.0; f <= 1; f += 0.1 {
			area = append(area, airport.LatLon{Lat: st.Position.Lat + f*(end.Lat-st.Position.Lat), Lon: st.Position.Lon + f*(end.Lon-st.Position.Lon)})
		}
		dep := b.park(1, "CSA1889", "BCS3", c26, 7001, false)
		dep.dep = &passDep{area: airport.Occupied{Points: area, HalfSpan: 17.5}}
		lat, lon := calc.DisplaceByHeading(50.10476, 14.26380, 305, 250)
		n, ok := b.g.NearestNode(airport.LatLon{Lat: lat, Lon: lon}, 250)
		if !ok {
			t.Fatal("no node up H1")
		}
		r, err := b.g.RouteToParking(n, c27, airport.RouteOptions{})
		if err != nil {
			t.Fatal(err)
		}
		arr := b.park(2, "TVS1832", "B738", c27, 7002, true)
		arr.arr = &passArr{state: traffic.ArrivalTaxiing, plan: &traffic.ArrivalPlan{Route: r}}
		arr.view.Position = r.Points[0]
		dep.mu.Lock()
		dep.request, dep.delivered = "pushback", true
		dep.mu.Unlock()
		dep.answer("pushback")
		got := strings.Join(said, " | ")
		want := "CSA1889, standby, traffic passing behind"
		if flow {
			want = " delay due B738 taxiing behind"
			if !strings.Contains(got, "CSA1889, negative. Expect ") {
				t.Errorf("flow ops: said %q", got)
			}
		}
		if !strings.Contains(got, want) {
			t.Errorf("flow ops %v: said %q, want %q", flow, got, want)
		}
	}
}

func TestPushDelayMin(t *testing.T) {
	for _, c := range []struct {
		by   time.Duration
		ok   bool
		want int
	}{{0, false, 1}, {40 * time.Second, true, 1}, {61 * time.Second, true, 2}, {3 * time.Minute, true, 3}} {
		if got := pushDelayMin(c.by, c.ok); got != c.want {
			t.Errorf("%v %v: %d, want %d", c.by, c.ok, got, c.want)
		}
	}
}
