package world

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// askArrival is an arrival's controller that notes the climbs and headings
// it is given (VECTOR.PRO asks #91).
type askArrival struct {
	arrivalCtl
	climb []float64 // fromFt, altFt, throughFt, kts
	hdg   float64
	turn  string
}

func (a *askArrival) ClimbExpedited(fromFt, altFt, throughFt, kts float64) error {
	a.climb = []float64{fromFt, altFt, throughFt, kts}
	return nil
}
func (a *askArrival) FlyHeadingTurn(trueDeg float64, turn string) (traffic.Vector, error) {
	a.hdg, a.turn = trueDeg, turn
	if turn == "" {
		turn = traffic.TurnRight
	}
	return traffic.Vector{HeadingDeg: trueDeg, Turn: turn}, nil
}
func (a *askArrival) ProcedureRoute() []airport.LatLon { return nil }

// askDep is a departure's controller that is only asked for words.
type askDep struct{ departureCtl }

func (*askDep) Route() *airport.Route { return nil }

func lkprProcs(t *testing.T) airport.Procedures {
	t.Helper()
	b, err := os.ReadFile("../../airport/testdata/LKPR-procedures.json")
	if err != nil {
		t.Fatal(err)
	}
	var p airport.Procedures
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

// askBed is a control centre at LKPR with its procedures, a radio that
// notes what is said, the control and approach routes, and its command
// loop running.
func askBed(t *testing.T) (*controlCenter, *http.ServeMux, *[]string, *airport.Graph) {
	t.Helper()
	w := New(Options{DataDir: t.TempDir()})
	cc := newControlCenter(nil, w.st.core)
	procs := lkprProcs(t)
	cc.procedures = func(icao string) (airport.Procedures, bool) { return procs, icao == "LKPR" }
	said := &[]string{}
	cc.radio = traffic.NewRadio(traffic.RadioOptions{Now: cc.clock.Now, ReadBack: true, OnTransmission: func(x traffic.Transmission) {
		*said = append(*said, x.Text)
	}})
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go func() {
		for {
			select {
			case f := <-cc.cmds:
				f()
			case <-stop:
				return
			}
		}
	}()
	g, err := airport.BuildGraph(lkprLayout(t))
	if err != nil {
		t.Fatal(err)
	}
	w.st.control = cc
	w.st.sequences = &sequences{cc: cc, seq: map[string]*traffic.ApproachSequencer{}}
	mux := http.NewServeMux()
	registerControl(mux, w.st)
	registerApproach(mux, w.st)
	return cc, mux, said, g
}

func askServe(mux *http.ServeMux, method, path, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	var r *http.Request
	if body != "" {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	mux.ServeHTTP(rec, r)
	return rec
}

// Approach control climbs an arrival ("climb to 5000 feet", expedited
// through a level too) and turns it the way it is told ("turn left heading
// 270"); a way to turn that is neither left nor right is refused (VECTOR.PRO
// ask #91: `climb` answered "unknown action", no turn could be given).
func TestApproachClimbAndTurn(t *testing.T) {
	cc, mux, said, g := askBed(t)
	arr := &askArrival{}
	it := &controlled{ID: 1, Tail: "CSA1", ICAO: "LKPR", Kind: "arrival", cc: cc, arr: arr, graph: g, atc: traffic.PosApproach,
		spoken: map[string]bool{}, removed: make(chan struct{})}
	cc.items[1] = it
	ta := cc.taOf("LKPR")
	if ta <= 0 {
		t.Fatal("LKPR: no transition altitude")
	}

	if rec := askServe(mux, "POST", "/api/approach/LKPR/CSA1/climb", `{"ft":5000}`); rec.Code != http.StatusNoContent {
		t.Fatalf("climb 5000: %d %s", rec.Code, rec.Body)
	}
	if len(arr.climb) != 4 || arr.climb[1] != 5000 || arr.climb[2] != 0 {
		t.Errorf("climb 5000: controller given %v", arr.climb)
	}
	if !contains(*said, "CSA1, climb to 5000 feet") {
		t.Errorf("climb 5000 said %q", *said)
	}
	if v := it.view.Instruction; v != "climb to 5000 feet" {
		t.Errorf("its card: %q", v)
	}
	if rec := askServe(mux, "POST", "/api/approach/LKPR/CSA1/climb", `{"ft":5000,"throughFt":4500}`); rec.Code != http.StatusNoContent {
		t.Fatalf("climb 5000 expedite through 4500: %d %s", rec.Code, rec.Body)
	}
	if arr.climb[1] != 5000 || arr.climb[2] != 4500 {
		t.Errorf("expedited through 4500: controller given %v", arr.climb)
	}
	if last := (*said)[len(*said)-2]; last != "CSA1, climb to 5000 feet, expedite through 4500 feet" {
		t.Errorf("expedited climb said %q", last)
	}
	if rec := askServe(mux, "POST", "/api/approach/LKPR/CSA1/climb", `{}`); rec.Code != http.StatusConflict {
		t.Errorf("climb with no level: %d %s", rec.Code, rec.Body)
	}

	mv := cc.magVar("LKPR")
	if rec := askServe(mux, "POST", "/api/approach/LKPR/CSA1/heading", `{"heading":270,"turn":"left"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("turn left heading 270: %d %s", rec.Code, rec.Body)
	}
	if arr.turn != traffic.TurnLeft || arr.hdg != 270-mv {
		t.Errorf("turn left heading 270: controller given %.1f %q", arr.hdg, arr.turn)
	}
	if !contains(*said, "CSA1, turn left heading 270") {
		t.Errorf("turn left heading 270 said %q", *said)
	}
	if rec := askServe(mux, "POST", "/api/approach/LKPR/CSA1/heading", `{"heading":90}`); rec.Code != http.StatusNoContent || arr.turn != "" {
		t.Errorf("heading 090, no way told: %d, turn %q", rec.Code, arr.turn)
	}
	if rec := askServe(mux, "POST", "/api/approach/LKPR/CSA1/heading", `{"heading":90,"turn":"up"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("turn up: %d %s, want 400", rec.Code, rec.Body)
	}
}

// The phrase route words a departure clearance as amended (?runway=,
// ?sid=, ?level=, as POST takes them), and applies nothing (VECTOR.PRO
// ask #93: it said the clearance as filed); and a departure's heading with
// its turn and its climb as they would be said.
func TestPhraseAmendedClearance(t *testing.T) {
	cc, mux, _, g := askBed(t)
	it := &controlled{ID: 1, Tail: "TVS1255", ICAO: "LKPR", Kind: "departure", cc: cc, dep: &askDep{}, graph: g,
		atc: traffic.PosDelivery, spoken: map[string]bool{}, removed: make(chan struct{})}
	it.view = ControlView{ID: 1, Tail: "TVS1255", ICAO: "LKPR", Kind: "departure", Runway: "24", Procedure: "VENO5A"}
	filed := traffic.DepartureClearance{Destination: "LKTB", Runway: "24", SID: procedureSaid("VENO5A", nil), Level: "flight level 100", Squawk: "4521"}
	it.clearanceDue = &filed
	cc.items[1] = it
	phrase := func(path string) (int, ClearancePhrase) {
		rec := askServe(mux, "GET", path, "")
		var p ClearancePhrase
		if rec.Code == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
				t.Fatalf("%s: %s", path, rec.Body)
			}
		}
		return rec.Code, p
	}

	_, asFiled := phrase("/api/control/1/clearance/phrase")
	if !strings.Contains(asFiled.Controller.Text, "runway 24") {
		t.Fatalf("as filed: %q", asFiled.Controller.Text)
	}
	code, p := phrase("/api/control/1/clearance/phrase?runway=06&level=5000")
	text := p.Controller.Text
	if code != http.StatusOK || !strings.Contains(text, "runway 06") || !strings.Contains(text, "5000 feet") || !strings.Contains(text, "VENO") {
		t.Errorf("amended runway 06, 5000: %d %q", code, text)
	}
	if strings.Contains(text, "runway 24") || strings.Contains(text, "flight level 100") {
		t.Errorf("amended, yet as filed: %q", text)
	}
	if p.Readback == nil || !strings.Contains(p.Readback.Text, "06") {
		t.Errorf("amended: readback %+v", p.Readback)
	}
	t.Logf("as filed: %q", asFiled.Controller.Text)
	t.Logf("amended:  %q", text)
	// Asked, not given: the clearance due is still the one filed.
	if *it.clearanceDue != filed || it.view.Runway != "24" || it.view.Procedure != "VENO5A" {
		t.Errorf("the phrase applied the amendment: %+v, runway %s, %s", *it.clearanceDue, it.view.Runway, it.view.Procedure)
	}
	// Only the level: the filed SID, another climb.
	if _, p := phrase("/api/control/1/clearance/phrase?level=4000"); !strings.Contains(p.Controller.Text, "runway 24") || !strings.Contains(p.Controller.Text, "4000 feet") {
		t.Errorf("level 4000: %q", p.Controller.Text)
	}
	// A SID by name off the runway.
	if _, p := phrase("/api/control/1/clearance/phrase?runway=06&sid=VOZ4E"); !strings.Contains(p.Controller.Text, "VOZ") || !strings.Contains(p.Controller.Text, "runway 06") {
		t.Errorf("runway 06 SID VOZ4E: %q", p.Controller.Text)
	}
	// What POST would refuse, refused: no such SID off 06.
	if code, _ := phrase("/api/control/1/clearance/phrase?runway=06&sid=VENO5A"); code != http.StatusUnprocessableEntity {
		t.Errorf("VENO5A off 06: %d, want refused", code)
	}
	if code, _ := phrase("/api/control/1/clearance/phrase?level=x"); code != http.StatusBadRequest {
		t.Errorf("level x: %d", code)
	}

	// A departure's heading, the way it is told, and its climb.
	if _, p := phrase("/api/control/1/heading/phrase?heading=270&turn=left"); p.Controller.Text != "TVS1255, turn left heading 270" {
		t.Errorf("turn left heading 270: %q", p.Controller.Text)
	}
	if _, p := phrase("/api/control/1/climb/phrase?level=5000"); p.Controller.Text != "TVS1255, climb to 5000 feet" {
		t.Errorf("climb 5000: %q", p.Controller.Text)
	}
}
