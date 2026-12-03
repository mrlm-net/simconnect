package world

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// GET /api/sequence?icao=&kind=departure (VECTOR.PRO ask #96): each
// runway's departure order as the tower last decided it, numbered, behind
// whom and why, then ours still taxiing to it, the nearest first; the
// landing sequence without kind as before.
func TestDepartureSequenceRoute(t *testing.T) {
	w := New(Options{DataDir: t.TempDir()})
	cc := newControlCenter(nil, w.st.core)
	g, err := airport.BuildGraph(lkprLayout(t))
	if err != nil {
		t.Fatal(err)
	}
	cc.graph = func(string) (*airport.Graph, error) { return g, nil }
	tw := newTowers(cc, nil)
	w.st.control, w.st.towers = cc, tw

	// The tower decides on 06/24: two at the holding point, a heavy first.
	rc := traffic.NewRunwayController(traffic.RunwayControllerOptions{})
	t0 := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	heavy := traffic.RunwayUser{Callsign: "QTR2", Wake: traffic.WakeFor("B77W"), Phase: traffic.RunwayHoldingShort, Route: "ARTU6M", End: "24"}
	medium := traffic.RunwayUser{Callsign: "TVS3", Wake: traffic.WakeFor("B738"), Phase: traffic.RunwayHoldingShort, Route: "VENO5A", End: "24"}
	rc.Decide(t0, []traffic.RunwayUser{heavy})
	c := rc.Decide(t0.Add(5*time.Second), []traffic.RunwayUser{heavy, medium})
	tw.deps = map[string][]traffic.DepartureSlot{"LKPR 06/24": c.Departures, "EDDM 08R/26L": {{Callsign: "DLH1", Number: 1}}}
	for i, tail := range []string{"CSA9", "CSA8"} {
		it := &controlled{ID: i + 1, Tail: tail, ICAO: "LKPR", Kind: "departure", cc: cc, dep: &askDep{}, removed: make(chan struct{})}
		it.view = ControlView{ID: i + 1, Tail: tail, ICAO: "LKPR", Kind: "departure", Runway: "24", State: traffic.TaxiTaxiing.String(), TaxiRemainingM: float64(1500 - 1000*i)}
		cc.items[i+1] = it
	}
	mux := http.NewServeMux()
	registerSequence(mux, w.st)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/sequence?icao=LKPR&kind=departure", nil))
	var got []departureSequenceView
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if len(got) != 1 || got[0].Runway != "06/24" {
		t.Fatalf("runways %+v, want LKPR 06/24 only", got)
	}
	d := got[0].Departures
	if len(d) != 2 || d[0].Callsign != "QTR2" || d[1].Callsign != "TVS3" || d[1].Number != 2 || d[1].Behind != "QTR2" || d[1].GapFor != "wake" {
		t.Errorf("order %+v", d)
	}
	if tx := got[0].Taxiing; len(tx) != 2 || tx[0].Callsign != "CSA8" || tx[1].Callsign != "CSA9" {
		t.Errorf("taxiing %+v, want CSA8 (500 m) then CSA9", tx)
	}
	t.Logf("%s", rec.Body)

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/sequence?icao=LKPR", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "[]\n" && rec.Body.String() != "[]" {
		t.Errorf("landing sequence without kind: %d %q", rec.Code, rec.Body)
	}
}
