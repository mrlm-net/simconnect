package nav

import (
	"bytes"
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/mrlm-net/simconnect/pkg/airport"
)

// Airports known only by where they are (no layout, procedures or
// reporting points in the shipped data: LKJI, LKKB), and two with the
// Czech VFR Manual's points (LKPR, LKTB).
var (
	vfrLKJI = AirportInfo{ICAO: "LKJI", Position: airport.LatLon{Lat: 49.4197, Lon: 15.6356}, ElevationM: 555}
	vfrLKKB = AirportInfo{ICAO: "LKKB", Position: airport.LatLon{Lat: 50.1214, Lon: 14.5436}, ElevationM: 285}
	vfrLKPR = AirportInfo{ICAO: "LKPR", Position: airport.LatLon{Lat: 50.1008, Lon: 14.26}, ElevationM: 380}
	vfrLKTB = AirportInfo{ICAO: "LKTB", Position: airport.LatLon{Lat: 49.1513, Lon: 16.6944}, ElevationM: 237}
)

func planVFRTest(t *testing.T, req FlightPlanRequest) *FlightPlan {
	t.Helper()
	req.Rules = RulesVFR
	fp, err := Plan(req, nil)
	if err != nil {
		t.Fatal(err)
	}
	return fp
}

// checkVFRPlan: a VFR plan has no procedure, airway or charted fix, and a
// .pln of type VFR without procedures or airways.
func checkVFRPlan(t *testing.T, fp *FlightPlan) {
	t.Helper()
	if fp.Rules != RulesVFR || fp.SID != "" || fp.STAR != "" || fp.Approach != "" {
		t.Errorf("rules %q, SID %q, STAR %q, approach %q", fp.Rules, fp.SID, fp.STAR, fp.Approach)
	}
	for _, w := range fp.Waypoints {
		switch w.Kind {
		case PointAirport, PointRunway, PointProfile, PointUser:
		default:
			t.Errorf("waypoint %s of kind %q in a VFR plan", w.Ident, w.Kind)
		}
		if w.Airway != "" && w.Airway != Direct {
			t.Errorf("waypoint %s by %s", w.Ident, w.Airway)
		}
	}
	b, err := fp.PLN()
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{"<FPType>VFR</FPType>", "<RouteType>Direct</RouteType>"} {
		if !strings.Contains(s, want) {
			t.Errorf("PLN without %s:\n%s", want, s)
		}
	}
	for _, not := range []string{"<DepartureFP>", "<ArrivalFP>", "<ApproachTypeFP>", "<ATCAirway>", "Intersection", "<FPType>IFR"} {
		if strings.Contains(s, not) {
			t.Errorf("PLN with %s:\n%s", not, s)
		}
	}
	p, err := ReadPLN(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if p.Rules != RulesVFR || p.CruiseFt != float64(fp.CruiseFL*100) {
		t.Errorf("read back: rules %q, cruise %.0f ft (planned %d)", p.Rules, p.CruiseFt, fp.CruiseFL*100)
	}
}

// TestPlanVFRDirect: LKJI → LKKB, airports without reporting points:
// direct, no SID or STAR, at the lowest VFR level of the westbound
// (magnetic track 180–359°: even thousands + 500 ft) above LKJI's 1,821 ft
// plus the 1,000 ft margin: 4,500 ft; the way back eastbound (odd + 500):
// 3,500 ft.
func TestPlanVFRDirect(t *testing.T) {
	for _, c := range []struct {
		dep, arr AirportInfo
		wantFt   int
		odd      bool
	}{{vfrLKJI, vfrLKKB, 4500, false}, {vfrLKKB, vfrLKJI, 3500, true}} {
		fp := planVFRTest(t, FlightPlanRequest{Departure: c.dep, Arrival: c.arr, Type: "C172"})
		checkVFRPlan(t, fp)
		if fp.Route != Direct || len(fp.Waypoints) < 2 || fp.Waypoints[0].Ident != c.dep.ICAO || fp.Waypoints[len(fp.Waypoints)-1].Ident != c.arr.ICAO {
			t.Errorf("%s-%s: route %q, %d waypoints", c.dep.ICAO, c.arr.ICAO, fp.Route, len(fp.Waypoints))
		}
		if fp.CruiseFL*100 != c.wantFt {
			t.Errorf("%s-%s (track %03.0f°): cruise %d ft, want %d", c.dep.ICAO, c.arr.ICAO, fp.MagneticTrack, fp.CruiseFL*100, c.wantFt)
		}
		fl := fp.CruiseFL
		if fl%10 != 5 || ((fl/10)%2 == 1) != c.odd || !(LevelRule{}).Valid(fl, fp.MagneticTrack, true) {
			t.Errorf("%s-%s (track %03.0f°): FL%03d not a VFR level", c.dep.ICAO, c.arr.ICAO, fp.MagneticTrack, fl)
		}
		if float64(fl*100) < 555/0.3048+DefaultVFRTerrainMarginFt {
			t.Errorf("FL%03d below the higher airport plus the margin", fl)
		}
		if fp.DistanceNM < 40 || fp.ETE <= 0 || fp.Fuel.Total <= 0 {
			t.Errorf("%.0f NM, %s, %.0f kg", fp.DistanceNM, fp.ETE, fp.Fuel.Total)
		}
	}
}

// TestPlanVFRReportingPoints: LKPR → LKTB leaves through LKPR's entry
// point nearest LKTB and joins through LKTB's nearest LKPR (Czech VFR
// Manual points), written to the .pln as user waypoints; NoReportingPoints
// flies direct.
func TestPlanVFRReportingPoints(t *testing.T) {
	fp := planVFRTest(t, FlightPlanRequest{Departure: vfrLKPR, Arrival: vfrLKTB})
	checkVFRPlan(t, fp)
	pr, _ := airport.VFRFor("LKPR")
	tb, _ := airport.VFRFor("LKTB")
	out, _ := pr.EntryNearest(vfrLKTB.Position)
	in, _ := tb.EntryNearest(vfrLKPR.Position)
	want := "DCT " + out.Name + " DCT " + in.Name
	if fp.Route != want {
		t.Errorf("route %q, want %q", fp.Route, want)
	}
	t.Logf("LKPR-LKTB: %s, %d ft", fp.Route, fp.CruiseFL*100)
	var users []string
	for _, w := range fp.Waypoints {
		if w.Kind == PointUser {
			users = append(users, w.Ident)
		}
	}
	if strings.Join(users, " ") != out.Name+" "+in.Name {
		t.Errorf("user points %v", users)
	}
	b, _ := fp.PLN()
	p, err := ReadPLN(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, w := range p.Waypoints {
		ids = append(ids, w.ID+"/"+w.Type)
	}
	if got := strings.Join(ids, " "); got != "LKPR/Airport "+out.Name+"/User "+in.Name+"/User LKTB/Airport" {
		t.Errorf("PLN waypoints %s", got)
	}
	direct := planVFRTest(t, FlightPlanRequest{Departure: vfrLKPR, Arrival: vfrLKTB, VFR: VFROptions{NoReportingPoints: true}})
	if direct.Route != Direct || direct.DistanceNM >= fp.DistanceNM {
		t.Errorf("no points: route %q, %.1f NM (via points %.1f)", direct.Route, direct.DistanceNM, fp.DistanceNM)
	}
}

// TestPlanVFRLevels: the terrain given and the margin raise the level;
// a controlled airspace's base above the safe altitude lowers it off the
// rule, one below it keeps the safe level with a note; LevelRuleFromAGLFt
// flies a low hop at the safe altitude; the player's level is kept, noted
// when it is not a VFR level.
func TestPlanVFRLevels(t *testing.T) {
	base := FlightPlanRequest{Departure: vfrLKJI, Arrival: vfrLKKB}
	for _, c := range []struct {
		name   string
		o      VFROptions
		fl     int
		wantFt int
		note   string
	}{
		{"terrain 3000", VFROptions{TerrainFt: 3000}, 0, 4500, ""},
		{"terrain 3600", VFROptions{TerrainFt: 3600}, 0, 6500, ""},
		{"margin 500", VFROptions{MarginFt: 500}, 0, 2500, ""},
		{"ceiling 4000", VFROptions{CeilingFt: 4000, CeilingName: "PRAHA TMA"}, 0, 3500, "below PRAHA TMA"},
		{"ceiling 3000", VFROptions{CeilingFt: 3000, CeilingName: "PRAHA TMA"}, 0, 4500, "clearance"},
		{"ceiling 6000", VFROptions{CeilingFt: 6000}, 0, 4500, ""},
		{"rule from 3000 AGL", VFROptions{LevelRuleFromAGLFt: 3000}, 0, 3000, "level rule not applied"},
		{"player FL55", VFROptions{}, 55, 5500, "not a VFR cruising level"},
		{"player FL65", VFROptions{}, 65, 6500, ""},
	} {
		req := base
		req.VFR, req.CruiseFL = c.o, c.fl
		fp := planVFRTest(t, req)
		notes := strings.Join(fp.Notes, "; ")
		if fp.CruiseFL*100 != c.wantFt || (c.note == "") != (notes == "") || !strings.Contains(notes, c.note) {
			t.Errorf("%s: cruise %d ft, want %d; notes %q, want %q", c.name, fp.CruiseFL*100, c.wantFt, notes, c.note)
		}
		var peak float64
		for _, w := range fp.Waypoints {
			peak = math.Max(peak, w.AltFt)
		}
		if peak > float64(c.wantFt) {
			t.Errorf("%s: a waypoint at %.0f ft above the cruise", c.name, peak)
		}
	}
	// The procedures asked for are not flown.
	req := base
	req.SID, req.STAR, req.Route = "ABC1A", "DEF2B", "VLM UL86 KEPAD"
	if fp := planVFRTest(t, req); fp.SID != "" || fp.STAR != "" || len(fp.Notes) != 3 {
		t.Errorf("SID %q, STAR %q, notes %q", fp.SID, fp.STAR, fp.Notes)
	}
}

// TestPlanIFRRulesUnchanged: Rules "IFR" plans what "" did, and an IFR
// plan's JSON and .pln carry nothing of VFR.
func TestPlanIFRRulesUnchanged(t *testing.T) {
	req := FlightPlanRequest{Departure: vfrLKPR, Arrival: vfrLKTB, Type: "A320"}
	a, err := Plan(req, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Rules = RulesIFR
	b, err := Plan(req, nil)
	if err != nil {
		t.Fatal(err)
	}
	b.Request.Rules = ""
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	if string(ja) != string(jb) {
		t.Errorf("IFR differs from \"\":\n%s\n%s", ja, jb)
	}
	if strings.Contains(string(ja), `"rules"`) || strings.Contains(string(ja), `"vfr"`) || a.CruiseFL%10 != 0 {
		t.Errorf("IFR plan: %s", ja)
	}
	p, _ := a.PLN()
	if !strings.Contains(string(p), "<FPType>IFR</FPType>") {
		t.Errorf("IFR PLN:\n%s", p)
	}
}
