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

// The controller's squawk and squawk ident (POST /api/control/{id}/squawk,
// /ident): the code is the one the engine reports from then on, read back;
// the identification pulse shows for identPulse, in the air only; an
// invalid or emergency code, and a new code in an emergency, are refused.
func TestSquawkAndIdent(t *testing.T) {
	w := New(Options{DataDir: t.TempDir()})
	cc := newControlCenter(nil, w.st.core)
	var said []string
	cc.radio = traffic.NewRadio(traffic.RadioOptions{Now: cc.clock.Now, ReadBack: true, OnTransmission: func(x traffic.Transmission) {
		said = append(said, x.Text)
	}})
	it := &controlled{ID: 1, Tail: "CSA1", ICAO: "LKPR", Kind: "arrival", cc: cc, atc: traffic.PosApproach, spoken: map[string]bool{}, removed: make(chan struct{})}
	it.view = ControlView{ID: 1, Tail: "CSA1", ICAO: "LKPR", Kind: "arrival"}
	cc.items[1] = it
	w.st.control = cc
	mux := http.NewServeMux()
	registerControl(mux, w.st)
	post := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("POST", path, nil))
		return rec
	}
	view := func() ControlView {
		for _, v := range cc.views() {
			if v.ID == 1 {
				return v
			}
		}
		t.Fatal("no view")
		return ControlView{}
	}

	// What it would say, asked first (GET …/phrase), as a client shows it.
	phrase := func(path string) ClearancePhrase {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		var p ClearancePhrase
		if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
		return p
	}
	if p := phrase("/api/control/1/squawk/phrase?code=4521"); p.Controller.Text != "CSA1, squawk 4521" || p.Readback == nil || p.Readback.Text != "Squawk 4521, CSA1" {
		t.Errorf("squawk 4521 phrase: %+v", p)
	}
	if p := phrase("/api/control/1/squawk/phrase"); p.Controller.Text != "" {
		t.Errorf("squawk with no code phrased %q", p.Controller.Text)
	}
	if p := phrase("/api/control/1/ident/phrase"); p.Controller.Text != "CSA1, squawk ident" {
		t.Errorf("ident phrase: %+v", p)
	}
	if rec := post("/api/control/1/squawk?code=4521"); rec.Code != http.StatusNoContent {
		t.Fatalf("squawk 4521: %d %s", rec.Code, rec.Body)
	}
	if v := view(); v.Squawk != "4521" {
		t.Errorf("squawk 4521: the engine reports %q", v.Squawk)
	}
	if !contains(said, "CSA1, squawk 4521") {
		t.Errorf("squawk 4521 not said: %q", said)
	}
	for _, bad := range []string{"4581", "452", "7700", "7500", ""} {
		if rec := post("/api/control/1/squawk?code=" + bad); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("squawk %q: %d, want refused", bad, rec.Code)
		}
	}
	if v := view(); v.Squawk != "4521" {
		t.Errorf("after refused codes: %q, want 4521 still", v.Squawk)
	}
	// In an emergency its code is the crew's.
	it.mu.Lock()
	it.emergencyLevel, it.view.Squawk = "mayday", traffic.EmergencySquawk
	it.mu.Unlock()
	if rec := post("/api/control/1/squawk?code=4522"); rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "emergency") {
		t.Errorf("squawk in an emergency: %d %s", rec.Code, rec.Body)
	}
	it.mu.Lock()
	it.emergencyLevel, it.view.Squawk = "", "4521"
	it.mu.Unlock()

	// Ident: not on the ground.
	it.mu.Lock()
	it.view.OnGround = true
	it.mu.Unlock()
	if rec := post("/api/control/1/ident"); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("ident on the ground: %d, want refused", rec.Code)
	}
	if view().Ident {
		t.Error("ident on the ground: shown")
	}
	it.mu.Lock()
	it.view.OnGround = false
	it.mu.Unlock()
	if rec := post("/api/control/1/ident"); rec.Code != http.StatusNoContent {
		t.Fatalf("ident: %d %s", rec.Code, rec.Body)
	}
	if !view().Ident {
		t.Error("ident: not shown")
	}
	if !contains(said, "CSA1, squawk ident") {
		t.Errorf("squawk ident not said: %q", said)
	}
	it.mu.Lock()
	left := it.identUntil.Sub(cc.clock.Now())
	it.identUntil = cc.clock.Now().Add(-time.Millisecond) // the pulse over
	it.mu.Unlock()
	if left <= identPulse-time.Second || left > identPulse {
		t.Errorf("ident shows %s more, want %s", left, identPulse)
	}
	if view().Ident {
		t.Error("ident still shown after the pulse")
	}
	// Squawk and ident leave the aircraft's control as it was.
	if it.gates.Load() {
		t.Error("squawk or ident took the aircraft over")
	}
}

// Direct to a fix by name for a departure (POST
// /api/control/{id}/direct?fix=): only one handed over.
func TestDirectFixDepartureNotHandedOver(t *testing.T) {
	w := New(Options{DataDir: t.TempDir()})
	cc := newControlCenter(nil, w.st.core)
	it := &controlled{ID: 1, Tail: "CSA1", ICAO: "LKPR", Kind: "departure", cc: cc, dep: (*traffic.TaxiController)(nil), spoken: map[string]bool{}, removed: make(chan struct{})}
	it.view = ControlView{ID: 1, Tail: "CSA1", ICAO: "LKPR", Kind: "departure", State: traffic.TaxiTaxiing.String()}
	cc.items[1] = it
	w.st.control = cc
	mux := http.NewServeMux()
	registerControl(mux, w.st)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/control/1/direct?fix=GOLOP", nil))
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "not airborne") {
		t.Errorf("direct taxiing: %d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/control/1/heading?present=1", nil))
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "not airborne") {
		t.Errorf("present heading taxiing: %d %s", rec.Code, rec.Body)
	}
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}
