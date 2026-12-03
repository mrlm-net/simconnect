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

// POST /api/flights (VECTOR.PRO ask #95): with the schedule off nothing
// would fly a flight added, so it is refused, unless queued for later
// (?queue=1); a call sign already on the timetable as the same kind of
// flight, or twice in one list, is refused (the manager kept the first and
// dropped the second, answered 200 all the same); an arrival may share a
// departure's call sign.
func TestAddFlightsRefusesUnflyable(t *testing.T) {
	w := New(Options{DataDir: t.TempDir()})
	w.st.cache.Put(lkprLayout(t))
	cc := newControlCenter(nil, w.st.core)
	s := newScheduler(w.st, cc)
	s.mgr.SetAirports("LKPR")
	w.st.schedule = s
	mux := http.NewServeMux()
	registerSchedule(mux, w.st)
	now := cc.clock.Now()
	post := func(path string, fs ...traffic.Flight) *httptest.ResponseRecorder {
		b, _ := json.Marshal(fs)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("POST", path, strings.NewReader(string(b))))
		return rec
	}
	dep := func(cs, to string) traffic.Flight {
		return traffic.Flight{Callsign: cs, Origin: "LKPR", Destination: to, Type: "A320", STD: now.Add(time.Hour), STA: now.Add(3 * time.Hour)}
	}

	rec := post("/api/flights", dep("CSA902", "EGLL"))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "schedule is off") {
		t.Errorf("schedule off: %d %s", rec.Code, rec.Body)
	}
	if n := len(s.mgr.Flights()); n != 0 {
		t.Errorf("refused, yet %d flights on the timetable", n)
	}
	if rec := post("/api/flights?queue=1", dep("CSA902", "EGLL")); rec.Code != http.StatusOK {
		t.Fatalf("queued: %d %s", rec.Code, rec.Body)
	}
	s.mgr.SetEnabled(true)
	rec = post("/api/flights", dep("CSA902", "LKKV"))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "CSA902 is already scheduled") {
		t.Errorf("CSA902 again: %d %s", rec.Code, rec.Body)
	}
	if rec := post("/api/flights", dep("CSA903", "EGLL"), dep("CSA903", "LKKV")); rec.Code != http.StatusConflict {
		t.Errorf("CSA903 twice in one list: %d %s", rec.Code, rec.Body)
	}
	arr := traffic.Flight{Callsign: "CSA902", Origin: "EGLL", Destination: "LKPR", Type: "A320", STD: now.Add(2 * time.Hour), STA: now.Add(4 * time.Hour)}
	if rec := post("/api/flights", arr); rec.Code != http.StatusOK {
		t.Errorf("arrival CSA902 beside the departure: %d %s", rec.Code, rec.Body)
	}
	if n := len(s.mgr.Flights()); n != 2 {
		t.Errorf("%d flights on the timetable, want the departure and the arrival CSA902", n)
	}
}
