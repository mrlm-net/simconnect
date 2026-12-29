package world

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/nav"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// TestWeatherOpsAPI: PUT /api/weather-ops sets the weather operations (keys
// tidied), GET gives them back with what they make of each airport; a mode,
// level or runway code not known is refused and nothing changes; mode off or
// null, none.
func TestWeatherOpsAPI(t *testing.T) {
	w := New(Options{})
	mux := http.NewServeMux()
	registerWeatherOps(mux, w)
	do := func(method, body string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, httptest.NewRequest(method, "/api/weather-ops", strings.NewReader(body)))
		return rr
	}
	if rr := do("GET", ""); rr.Code != 200 || !strings.Contains(rr.Body.String(), `"mode":"off"`) {
		t.Fatalf("GET with none: %d %s", rr.Code, rr.Body)
	}
	rr := do("PUT", `{"mode": "scripted", "rvr": {"lkpr  24": 350}, "runwayState": {"24": {"rwycc": [5, 5, 3]}}, "cells": [{"center": {"lat": 50, "lon": 14.5}, "radiusNM": 4}], "arrivalRate": 20}`)
	if rr.Code != 200 {
		t.Fatalf("PUT %d %s", rr.Code, rr.Body)
	}
	var v WeatherOpsView
	if err := json.Unmarshal(rr.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	if v.Mode != traffic.WxScripted || v.Level != traffic.WxStandard || v.LVP != traffic.LVPAuto || v.RVR["LKPR 24"] != 350 ||
		len(v.CellsNow) != 1 || v.CellsNow[0].ID != "CELL1" || v.ArrivalRate != 20 {
		t.Errorf("PUT gave %+v", v)
	}
	for _, bad := range []string{`{"mode": "storm"}`, `{"mode": "random", "level": "hard"}`, `{"mode": "scripted", "lvp": "maybe"}`,
		`{"mode": "scripted", "runwayState": {"24": {"rwycc": [7, 5, 5]}}}`, `{"mode": "scripted", "cells": [{"radiusNM": 0}]}`, `{"mode": "scripted", "rvr": {"24": -1}}`} {
		if rr := do("PUT", bad); rr.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, rr.Code)
		}
	}
	if got := w.WeatherOps(); got == nil || got.Mode != traffic.WxScripted {
		t.Errorf("refused PUTs changed it: %+v", got)
	}
	if rr := do("PUT", `{"mode": "off", "rvr": {"24": 300}}`); rr.Code != 200 || w.WeatherOps() != nil {
		t.Errorf("off: %d %+v", rr.Code, w.WeatherOps())
	}
	if err := w.SetWeatherOps(&WeatherOps{Mode: traffic.WxFromSim}); err != nil || w.WeatherOps() == nil {
		t.Fatal(err)
	}
	if rr := do("PUT", `null`); rr.Code != 200 || w.WeatherOps() != nil {
		t.Errorf("null: %d %+v", rr.Code, w.WeatherOps())
	}
}

// TestWeatherOpsNilSameConditions: without weather operations the
// conditions, LVP and surface are exactly as before (opt-in); with them,
// LVP is the declaration (CAAP 44), not the 550 m threshold.
func TestWeatherOpsNilSameConditions(t *testing.T) {
	end := airport.RunwayEnd{Name: "24", Heading: 245}
	wx := nav.StaticWeather(240, 10, 500, 5, 4, 1013)
	wx.Precip = nav.PrecipRain
	var bare controlCenter // no core: no weather operations
	if got, want := bare.conditionsAt("LKPR", end, wx), traffic.ConditionsFrom(wx, end.Heading); got != want {
		t.Errorf("bare centre: %+v, want %+v", got, want)
	}
	k := &core{}
	cc := &controlCenter{core: k}
	if got, want := cc.conditionsAt("LKPR", end, wx), traffic.ConditionsFrom(wx, end.Heading); got != want || !got.LowVisibility() {
		t.Errorf("none set: %+v, want %+v", got, want)
	}
	x := k.wxOps()
	x.mu.Lock()
	x.cfg = &WeatherOps{Mode: traffic.WxScripted}
	x.air = map[string]*wxAirport{"LKPR": {rvr: map[string]float64{"24": 500}, state: map[string]traffic.RunwayState{"24": {RWYCC: [3]int{3, 3, 3}}}}}
	x.mu.Unlock()
	c := cc.conditionsAt("LKPR", end, wx)
	if !c.LVPDeclared || c.LowVisibility() || c.Surface != traffic.RunwayContaminated {
		t.Errorf("set, not yet declared: %+v", c)
	}
	x.mu.Lock()
	x.air["LKPR"].lvp.Set(traffic.LVPInForce)
	x.mu.Unlock()
	if c := cc.conditionsAt("LKPR", end, wx); !c.LowVisibility() {
		t.Errorf("in force: %+v", c)
	}
	if p, ok := x.phase("LKPR"); !ok || p != traffic.LVPInForce {
		t.Errorf("phase %s %v", p, ok)
	}
	o := x.atisOps("LKPR")
	if !o.LVP {
		t.Errorf("ATIS ops %+v", o)
	}
	x.mu.Lock()
	x.air["LKPR"].inUse = []string{"24"}
	x.mu.Unlock()
	if o := x.atisOps("LKPR"); len(o.RVR) != 1 || o.RVR[0].M != 500 || len(o.Runway) != 1 || o.Runway[0].Surface != "slippery wet" || o.Runway[0].Braking != "medium" {
		t.Errorf("ATIS ops in use %+v", o)
	}
}
