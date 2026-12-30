package world

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// TestGroundOpsAPI: PUT /api/ground-ops sets the ground disruptions (the
// events tidied, due from now), GET gives them back; a mode, level or kind
// not known, or a negative number, is refused and nothing changes; an
// event is taken only with them on; mode off or null, none.
func TestGroundOpsAPI(t *testing.T) {
	w := New(Options{})
	mux := http.NewServeMux()
	registerGroundOps(mux, w)
	do := func(method, path, body string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, httptest.NewRequest(method, path, strings.NewReader(body)))
		return rr
	}
	if rr := do("GET", "/api/ground-ops", ""); rr.Code != 200 || !strings.Contains(rr.Body.String(), `"mode":"off"`) {
		t.Fatalf("GET with none: %d %s", rr.Code, rr.Body)
	}
	if rr := do("POST", "/api/ground-ops/event", `{"kind": "birds", "icao": "LKPR"}`); rr.Code != http.StatusBadRequest {
		t.Errorf("event with none: %d", rr.Code)
	}
	rr := do("PUT", "/api/ground-ops", `{"mode": "scripted", "level": "simulation", "inspectionMin": 2, "events": [{"kind": "fod", "icao": " lkpr", "runway": "24", "atMin": 5}]}`)
	if rr.Code != 200 {
		t.Fatalf("PUT %d %s", rr.Code, rr.Body)
	}
	var v GroundOpsView
	if err := json.Unmarshal(rr.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	if v.Mode != traffic.GroundScripted || v.Level != traffic.WxSimulation || len(v.Pending) != 1 || v.Pending[0].Kind != traffic.GroundDebris ||
		v.Pending[0].ICAO != "LKPR" || v.Pending[0].At.Sub(w.Now()) < 4*time.Minute {
		t.Errorf("PUT gave %+v", v)
	}
	if n := w.GroundOps().numbers(); n.Inspection != 2*time.Minute || n.DebrisShare != traffic.GroundLevelOf(traffic.WxSimulation).DebrisShare {
		t.Errorf("numbers %+v", n)
	}
	for _, bad := range []string{`{"mode": "fromSim"}`, `{"mode": "random", "level": "hard"}`, `{"mode": "scripted", "inspectionMin": -1}`,
		`{"mode": "scripted", "debrisShare": 2}`, `{"mode": "scripted", "events": [{"kind": "deer", "icao": "LKPR"}]}`,
		`{"mode": "scripted", "events": [{"kind": "birds"}]}`} {
		if rr := do("PUT", "/api/ground-ops", bad); rr.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, rr.Code)
		}
	}
	if got := w.GroundOps(); got == nil || got.Mode != traffic.GroundScripted {
		t.Errorf("refused PUTs changed it: %+v", got)
	}
	if rr := do("POST", "/api/ground-ops/event", `{"kind": "birds", "icao": "lkpr", "side": "north"}`); rr.Code != 200 || len(w.GroundOpsNow().Pending) != 2 {
		t.Errorf("event: %d %s", rr.Code, rr.Body)
	}
	if rr := do("PUT", "/api/ground-ops", `{"mode": "off", "inspectionMin": 3}`); rr.Code != 200 || w.GroundOps() != nil || len(w.GroundOpsNow().Pending) != 0 {
		t.Errorf("off: %d %+v", rr.Code, w.GroundOps())
	}
	if err := w.SetGroundOps(&GroundOps{Mode: traffic.GroundRandom}); err != nil || w.GroundOps() == nil {
		t.Fatal(err)
	}
	if rr := do("PUT", "/api/ground-ops", `null`); rr.Code != 200 || w.GroundOps() != nil {
		t.Errorf("null: %d %+v", rr.Code, w.GroundOps())
	}
}

// TestGroundOpsOffNothing: without ground disruptions a rejected take-off
// queues no inspection and a take-off clearance gets no caution; with them
// (and AfterReject off) neither, the host's hold on a runway is never
// released by ours.
func TestGroundOpsOffNothing(t *testing.T) {
	w := New(Options{})
	k := w.st.core
	cc := &controlCenter{core: k, log: k.log, clock: traffic.NewSimClock(), items: map[int]*controlled{}}
	cc.groundRejected("LKPR", "24", "CSA1")
	if x := k.gndOps(); len(x.due) != 0 || x.active() {
		t.Errorf("off: %+v", x.due)
	}
	it := &controlled{cc: cc, Tail: "CSA1", ICAO: "LKPR"}
	if _, ok := it.groundBirdsSaid(traffic.ClearedTakeoff("CSA1", "24", "")); ok {
		t.Error("a caution with none set")
	}
	off := false
	x := k.gndOps()
	x.mu.Lock()
	x.cfg = &GroundOps{Mode: traffic.GroundScripted, AfterReject: &off}
	x.mu.Unlock()
	cc.groundRejected("LKPR", "24", "CSA1")
	if len(x.due) != 0 {
		t.Errorf("afterReject off: %+v", x.due)
	}
	x.mu.Lock()
	x.cfg = &GroundOps{Mode: traffic.GroundScripted}
	x.mu.Unlock()
	cc.groundRejected("LKPR", "24", "CSA1")
	if len(x.due) != 1 || x.due[0].ev.Kind != traffic.GroundInspection || x.due[0].why != "rejected take-off CSA1" {
		t.Errorf("on: %+v", x.due)
	}
	// The host's hold stays: ours neither takes it nor gives it back.
	k.holdForGround("LKPR", "06/24", true)
	x.mu.Lock()
	x.acquire(k, "LKPR 06/24")
	x.release(k, "LKPR 06/24")
	x.mu.Unlock()
	if !k.heldNow("LKPR", "06/24") {
		t.Error("the host's hold released")
	}
	k.holdForGround("LKPR", "06/24", false)
	x.mu.Lock()
	x.acquire(k, "LKPR 06/24")
	x.acquire(k, "LKPR 06/24")
	x.release(k, "LKPR 06/24")
	held := k.heldNow("LKPR", "06/24")
	x.release(k, "LKPR 06/24")
	x.mu.Unlock()
	if !held || k.heldNow("LKPR", "06/24") {
		t.Errorf("two reasons: held after one %v, after both %v", held, k.heldNow("LKPR", "06/24"))
	}
}
