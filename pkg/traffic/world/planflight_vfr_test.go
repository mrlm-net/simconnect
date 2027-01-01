package world

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrlm-net/simconnect/pkg/nav"
)

// vfrPlanWorld is a World with simconnect-data's airport list and LKJI and
// LKKB loaded (and its airways when airways is set); the test skips
// without the data.
func vfrPlanWorld(t *testing.T, airways bool, o Options) *World {
	t.Helper()
	root := os.Getenv("SIMCONNECT_DATA")
	if root == "" {
		root = filepath.Join("..", "..", "..", "..", "simconnect-data")
	}
	if _, err := os.Stat(filepath.Join(root, "airports.json")); err != nil {
		t.Skipf("no simconnect-data at %s (SIMCONNECT_DATA)", root)
	}
	if airways {
		g, err := nav.LoadAirwayGraph(filepath.Join(root, "airways.json"))
		if err != nil {
			t.Fatal(err)
		}
		o.Airways = g
	}
	o.DataDir = t.TempDir()
	w := New(o)
	if _, err := w.LoadAirportsFile(filepath.Join(root, "airports.json")); err != nil {
		t.Fatal(err)
	}
	for _, icao := range []string{"LKJI", "LKKB"} {
		w.st.mu.Lock()
		ref, ok := w.st.airportRefs[icao]
		w.st.mu.Unlock()
		if !ok {
			t.Fatalf("%s not in airports.json", icao)
		}
		if _, err := w.LoadAirportDir(AirportDataDir(root, ref)); err != nil {
			t.Fatal(err)
		}
	}
	return w
}

// TestPlanFlightVFR: LKJI → LKKB under VFR (both airports from
// simconnect-data; the shipped data has no reporting points for either):
// direct, no SID, STAR, approach or airway though LKKB has procedures, at
// a VFR level for the magnetic track above the higher airport plus the
// margin, a .pln of type VFR; eastbound back the other parity.
func TestPlanFlightVFR(t *testing.T) {
	w := vfrPlanWorld(t, true, Options{})
	ctx := context.Background()
	parity := map[bool]bool{}
	for _, c := range [][2]string{{"LKJI", "LKKB"}, {"LKKB", "LKJI"}} {
		fp, err := w.PlanFlight(ctx, PlanRequest{Departure: c[0], Arrival: c[1], Type: "C172", Rules: "vfr", NoRouteAirways: true})
		if err != nil {
			t.Fatal(err)
		}
		name := c[0] + "-" + c[1]
		if fp.Rules != nav.RulesVFR || fp.SID != "" || fp.STAR != "" || fp.Approach != "" || fp.Route != nav.Direct {
			t.Errorf("%s: rules %q SID %q STAR %q approach %q route %q", name, fp.Rules, fp.SID, fp.STAR, fp.Approach, fp.Route)
		}
		hi := 0.0
		for _, p := range fp.Waypoints {
			switch p.Kind {
			case nav.PointRunway, nav.PointAirport:
				hi = max(hi, p.AltFt)
			case nav.PointProfile, nav.PointUser:
			default:
				t.Errorf("%s: waypoint %s of kind %q (%s)", name, p.Ident, p.Kind, p.Phase)
			}
		}
		// The ground the plan knows: the ends and the World's highest
		// airport along the way.
		hi = max(hi, fp.Request.VFR.TerrainFt)
		fl := fp.CruiseFL
		odd := fp.MagneticTrack < 180
		if !(nav.LevelRule{}).Valid(fl, fp.MagneticTrack, true) || ((fl/10)%2 == 1) != odd {
			t.Errorf("%s: FL%03d not a VFR level for track %03.0f°", name, fl, fp.MagneticTrack)
		}
		if float64(fl*100) < hi+nav.DefaultVFRTerrainMarginFt || float64(fl*100) > hi+nav.DefaultVFRTerrainMarginFt+2000 {
			t.Errorf("%s: FL%03d, the higher end at %.0f ft", name, fl, hi)
		}
		parity[odd] = true
		b, err := fp.PLN()
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		if !strings.Contains(s, "<FPType>VFR</FPType>") || strings.Contains(s, "<ArrivalFP>") || strings.Contains(s, "<ApproachTypeFP>") || strings.Contains(s, "<ATCAirway>") {
			t.Errorf("%s PLN:\n%s", name, s)
		}
		t.Logf("%s: %s FL%03d track %03.0f° %.0f NM %s", name, fp.Route, fl, fp.MagneticTrack, fp.DistanceNM, fp.Notes)
	}
	if !parity[true] || !parity[false] {
		t.Errorf("both ways at the same parity: %v", parity)
	}
}

// TestPlanFlightVFRAirspaces: with the real airspaces LKJI → LKKB finds
// a controlled airspace's base over the way (Prague's terminal area) and
// cruises below it, or says a clearance is needed.
func TestPlanFlightVFRAirspaces(t *testing.T) {
	s := airspaceStore(t)
	w := vfrPlanWorld(t, false, Options{Airspaces: s})
	fp, err := w.PlanFlight(context.Background(), PlanRequest{Departure: "LKJI", Arrival: "LKKB", Rules: "VFR", NoRouteAirways: true})
	if err != nil {
		t.Fatal(err)
	}
	o := fp.Request.VFR
	notes := strings.Join(fp.Notes, "; ")
	if o.CeilingFt <= 0 || o.CeilingName == "" {
		t.Fatalf("no controlled airspace base found over the way: %+v", o)
	}
	if float64(fp.CruiseFL*100) > o.CeilingFt-nav.VFRCeilingBufferFt && !strings.Contains(notes, "clearance") {
		t.Errorf("cruise %d ft under %s from %.0f ft; notes %q", fp.CruiseFL*100, o.CeilingName, o.CeilingFt, notes)
	}
	t.Logf("%s from %.0f ft; cruise %d ft; %s", o.CeilingName, o.CeilingFt, fp.CruiseFL*100, notes)
}

// TestPlanFlightVFRNoData: VFR to airports neither loaded nor reachable
// (no connection) is an error, as IFR.
func TestPlanFlightVFRNoData(t *testing.T) {
	w := New(Options{DataDir: t.TempDir()})
	if _, err := w.PlanFlight(context.Background(), PlanRequest{Departure: "LKJI", Arrival: "LKKB", Rules: "VFR"}); err == nil {
		t.Error("no data, no connection: planned")
	}
}

// TestPlanFlightIFRGolden: LKJI → LKKB with Rules "" and "IFR" plans
// exactly what v0.234.0 did (its JSON and .pln, testdata written by it).
func TestPlanFlightIFRGolden(t *testing.T) {
	w := vfrPlanWorld(t, true, Options{})
	wantJSON, err := os.ReadFile(filepath.Join("testdata", "planflight_ifr_lkji_lkkb.json"))
	if err != nil {
		t.Fatal(err)
	}
	wantPLN, err := os.ReadFile(filepath.Join("testdata", "planflight_ifr_lkji_lkkb.pln"))
	if err != nil {
		t.Fatal(err)
	}
	for _, rules := range []string{"", "IFR"} {
		fp, err := w.PlanFlight(context.Background(), PlanRequest{Departure: "LKJI", Arrival: "LKKB", Type: "C172", NoRouteAirways: true, Rules: rules})
		if err != nil {
			t.Fatal(err)
		}
		// An IFR plan's request goes to nav without rules, as in v0.234.0.
		if fp.Rules != "" || fp.Request.Rules != "" {
			t.Errorf("rules %q: plan's rules %q, request's %q", rules, fp.Rules, fp.Request.Rules)
		}
		j, _ := json.MarshalIndent(fp, "", " ")
		if norm(j) != norm(wantJSON) {
			t.Errorf("rules %q: JSON differs from v0.234.0's:\n%s", rules, j)
		}
		p, err := fp.PLN()
		if err != nil {
			t.Fatal(err)
		}
		if norm(p) != norm(wantPLN) {
			t.Errorf("rules %q: PLN differs from v0.234.0's:\n%s", rules, p)
		}
	}
}

// norm drops carriage returns (a checkout may give testdata CRLF).
func norm(b []byte) string { return strings.ReplaceAll(string(b), "\r", "") }
