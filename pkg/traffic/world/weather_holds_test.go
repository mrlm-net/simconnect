package world

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/nav"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// TestWxOnFinalCells: a cell on runway 24's final holds the arrivals to
// 24, not those to 06; one over the field every landing end.
func TestWxOnFinalCells(t *testing.T) {
	l := lkprLayout(t)
	_, e24, ok := l.RunwayEnd("24")
	if !ok {
		t.Fatal("no 24")
	}
	thr := e24.LandingThreshold()
	lat, lon := calc.DisplaceByHeading(thr.Lat, thr.Lon, math.Mod(e24.Heading+180, 360), 9*1852)
	got := wxOnFinalCells(l, []traffic.WxCell{{ID: "CB1", Center: airport.LatLon{Lat: lat, Lon: lon}, RadiusNM: 1}})
	if got["24"] != "CB1" || got["06"] != "" {
		t.Errorf("a cell 9 NM out on 24's final: %v", got)
	}
	// Far off the field: nothing.
	lat, lon = calc.DisplaceByHeading(l.Latitude, l.Longitude, 0, 40*1852)
	if got := wxOnFinalCells(l, []traffic.WxCell{{ID: "CB2", Center: airport.LatLon{Lat: lat, Lon: lon}, RadiusNM: 3}}); len(got) != 0 {
		t.Errorf("a cell 40 NM north: %v", got)
	}
	got = wxOnFinalCells(l, []traffic.WxCell{{ID: "CB3", Center: airport.LatLon{Lat: l.Latitude, Lon: l.Longitude}, RadiusNM: 2}})
	for _, r := range l.Runways {
		for _, e := range []airport.RunwayEnd{r.Primary, r.Secondary} {
			if e.ForLanding() && got[e.Name] != "CB3" {
				t.Errorf("a cell over the field: %s %q", e.Name, got[e.Name])
			}
		}
	}
}

// TestWxWindOut: within the hold limits on some runway end, no hold; 45 kt
// across 06/24 with 12/30 closed, held; no weather, never.
func TestWxWindOut(t *testing.T) {
	l := lkprLayout(t)
	calm := nav.StaticWeather(240, 10, 9999, 10, 5, 1013)
	if wxWindOut(l, &calm, nil) {
		t.Error("240/10: out")
	}
	cross := nav.StaticWeather(150, 45, 9999, 10, 5, 1013)
	if wxWindOut(l, &cross, nil) {
		t.Error("150/45 with 12/30 open: out")
	}
	if !wxWindOut(l, &cross, []string{"12/30"}) {
		t.Error("150/45 across 06/24, 12/30 closed: not out")
	}
	if wxWindOut(l, nil, nil) {
		t.Error("no weather: out")
	}
}

// TestWeatherOpsHoldsConfig: capabilities parsed and keyed upper case, a
// category not known or a negative holding fuel refused, DivertIn's
// defaults; the capability by call sign, model, type and "*".
func TestWeatherOpsHoldsConfig(t *testing.T) {
	c, err := (&WeatherOps{Mode: traffic.WxScripted, Capabilities: map[string]traffic.ApproachCat{"a320": "cat 1", "*": "III"},
		HoldingFuelMin: map[string]float64{"csa1": 12}, DivertIn: &WxDivertIn{From: []string{" lkkv "}}}).normalized()
	if err != nil {
		t.Fatal(err)
	}
	if c.Capabilities["A320"] != traffic.CatI || c.Capabilities["*"] != traffic.CatIIIB || c.HoldingFuelMin["CSA1"] != 12 {
		t.Errorf("%+v %+v", c.Capabilities, c.HoldingFuelMin)
	}
	if d := c.DivertIn; d.From[0] != "LKKV" || d.Count != 3 || d.WindowMin != 30 {
		t.Errorf("divertIn %+v", d)
	}
	x := &wxOps{cfg: c}
	if got := x.capability("DLH1", "A320"); got != traffic.CatI {
		t.Errorf("A320: %s", got)
	}
	if got := x.capability("DLH1", "B738"); got != traffic.CatIIIB {
		t.Errorf("B738 (*): %s", got)
	}
	if got := (&wxOps{cfg: &WeatherOps{Mode: traffic.WxScripted}}).capability("DLH1", "A320"); got != traffic.CatIIIC {
		t.Errorf("none set: %s, want IIIC", got)
	}
	if v := x.fuelFor("CSA1", "A320"); v != 12 {
		t.Errorf("CSA1's fuel: %v", v)
	}
	for _, bad := range []*WeatherOps{
		{Mode: traffic.WxScripted, Capabilities: map[string]traffic.ApproachCat{"A320": "IV"}},
		{Mode: traffic.WxScripted, HoldingFuelMin: map[string]float64{"*": -1}},
		{Mode: traffic.WxScripted, DivertIn: &WxDivertIn{}},
		{Mode: traffic.WxScripted, DivertIn: &WxDivertIn{From: []string{"LKKV"}, Count: -1}},
	} {
		if _, err := bad.normalized(); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
}

// TestPlanDivertIn: the same plan for the same seed, spread over the
// window from two minutes on, round the airports and types.
func TestPlanDivertIn(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	d := WxDivertIn{From: []string{"LKKV", "LKMT"}, Count: 4, WindowMin: 20}
	a, b := planDivertIn(now, 9, d, "LKPR"), planDivertIn(now, 9, d, "LKPR")
	if len(a) != 4 {
		t.Fatalf("%d flights", len(a))
	}
	for i := range a {
		if *a[i] != *b[i] {
			t.Errorf("%d: %+v then %+v", i, *a[i], *b[i])
		}
		if want := now.Add(2*time.Minute + time.Duration(i)*5*time.Minute); !a[i].due.Equal(want) {
			t.Errorf("%d due %s, want %s", i, a[i].due, want)
		}
		if a[i].to != "LKPR" || a[i].from != d.From[i%2] {
			t.Errorf("%d: %+v", i, *a[i])
		}
	}
}

// TestWeatherOpsHoldsAPI: PUT takes capabilities, holding fuel and
// divertIn (a bad category refused); GET has holds and divertIns (empty,
// not null); POST /api/weather-ops/divert-in refused with weather
// operations off or no airport, taken with them, its From unlandable.
func TestWeatherOpsHoldsAPI(t *testing.T) {
	w := New(Options{})
	mux := http.NewServeMux()
	registerWeatherOps(mux, w)
	do := func(method, path, body string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, httptest.NewRequest(method, path, strings.NewReader(body)))
		return rr
	}
	if rr := do("POST", "/api/weather-ops/divert-in", `{"to": "LKPR", "from": "LKKV"}`); rr.Code != http.StatusBadRequest {
		t.Errorf("divert-in with weather ops off: %d", rr.Code)
	}
	rr := do("PUT", "/api/weather-ops", `{"mode": "scripted", "capabilities": {"a320": "I", "*": "IIIB"}, "holdingFuelMin": {"*": 40}}`)
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"holds":[]`) || !strings.Contains(rr.Body.String(), `"divertIns":[]`) {
		t.Fatalf("PUT %d %s", rr.Code, rr.Body)
	}
	if rr := do("PUT", "/api/weather-ops", `{"mode": "scripted", "capabilities": {"A320": "CAT IV"}}`); rr.Code != http.StatusBadRequest {
		t.Errorf("CAT IV: %d", rr.Code)
	}
	if rr := do("POST", "/api/weather-ops/divert-in", `{"from": "LKKV"}`); rr.Code != http.StatusBadRequest {
		t.Errorf("divert-in to nowhere: %d", rr.Code)
	}
	rr = do("POST", "/api/weather-ops/divert-in", `{"to": "lkpr", "from": "lkkv", "count": 2, "windowMin": 10}`)
	if rr.Code != 200 {
		t.Fatalf("divert-in: %d %s", rr.Code, rr.Body)
	}
	var v WeatherOpsView
	if err := json.Unmarshal(rr.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	if len(v.DivertIns) != 2 || v.DivertIns[0].To != "LKPR" || v.DivertIns[0].From != "LKKV" {
		t.Errorf("after divert-in: %+v", v.DivertIns)
	}
	// A new config keeps them.
	if rr := do("PUT", "/api/weather-ops", `{"mode": "scripted", "rvr": {"24": 300}}`); rr.Code != 200 || !strings.Contains(rr.Body.String(), `"from":"LKKV"`) {
		t.Errorf("PUT after divert-in: %d %s", rr.Code, rr.Body)
	}
	x := w.st.core.wxOps()
	x.mu.Lock()
	un := x.unlandable("LKKV") && !x.unlandable("LKTB")
	x.mu.Unlock()
	if !un {
		t.Error("LKKV landable after its diversions, or LKTB not")
	}
}
