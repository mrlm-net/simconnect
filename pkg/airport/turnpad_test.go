package airport

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"os"
	"reflect"
	"testing"
)

// lowiRawPads reads the LOWI pads measured in the simulator
// (testdata/LOWI-turnpads.json) by end name.
func lowiRawPads(t *testing.T) map[string]TurnPad {
	t.Helper()
	b, err := os.ReadFile("testdata/LOWI-turnpads.json")
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	out := map[string]TurnPad{}
	for _, e := range []string{"08", "26"} {
		var p TurnPad
		if err := json.Unmarshal(raw[e], &p); err != nil {
			t.Fatal(err)
		}
		out[e] = p
	}
	return out
}

// lowiRunway is LOWI 08/26 as the simulator's facility data gives it
// (simconnect-data LOWI/layout.json).
func lowiRunway() RawRunway {
	return RawRunway{Latitude: 47.26023819297552, Longitude: 11.344278305768967, Altitude: 576.3, Heading: 80.9999,
		Length: 1953.0073, Width: 43.54, PrimaryNumber: 8, SecondaryNumber: 26}
}

// The JSON the data repos fill: a raw runway's turning pads (outline and
// guide line) become its ends' TurnPad, a layout writes and reads them
// back, and the guide is ordered toward the end.
func TestTurnPadJSONToLayout(t *testing.T) {
	pads := lowiRawPads(t)
	p08, p26 := pads["08"], pads["26"]
	r := lowiRunway()
	r.PrimaryTurnPad, r.SecondaryTurnPad = &p08, &p26
	raw := RawAirport{ICAO: "LOWI", Runways: []RawRunway{r}}
	if errs := CheckTurnPads(raw); len(errs) != 0 {
		t.Fatalf("refused: %v", errs)
	}
	l, err := BuildLayout(raw)
	if err != nil {
		t.Fatal(err)
	}
	rw := l.Runways[0]
	if !reflect.DeepEqual(rw.Primary.TurnPad, &p08) || !reflect.DeepEqual(rw.Secondary.TurnPad, &p26) {
		t.Fatalf("pads %+v / %+v", rw.Primary.TurnPad, rw.Secondary.TurnPad)
	}
	for _, e := range []RunwayEnd{rw.Primary, rw.Secondary} {
		if polys := e.PadPolygon(rw.Width); len(polys) != 1 || len(polys[0]) != 7 {
			t.Errorf("%s: outline %v", e.Name, polys)
		}
		g := e.GuideLine()
		x0, _ := endXY(e, g[0])
		x1, y1 := endXY(e, g[len(g)-1])
		t.Logf("%s guide from %.1f m in to %.1f m in, %.1f m off", e.Name, x0, x1, y1)
		if x0 <= x1 {
			t.Errorf("%s: guide from %.1f m in to %.1f: not toward the end first", e.Name, x0, x1)
		}
	}
	b, err := json.Marshal(l)
	if err != nil {
		t.Fatal(err)
	}
	var back Layout
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back.Runways[0].Primary.TurnPad, rw.Primary.TurnPad) || !reflect.DeepEqual(back.Runways[0].Secondary.TurnPad, rw.Secondary.TurnPad) {
		t.Errorf("layout JSON read back %+v / %+v", back.Runways[0].Primary.TurnPad, back.Runways[0].Secondary.TurnPad)
	}
}

// The rectangle shorthand's outline: beside the runway on its side,
// overlapping it by padOverlapM, StartM to EndM in, DepthM beyond the
// edge; both sides two outlines.
func TestTurnPadRectangle(t *testing.T) {
	l, err := BuildLayout(RawAirport{ICAO: "LOWI", Runways: []RawRunway{lowiRunway()}})
	if err != nil {
		t.Fatal(err)
	}
	rw := l.Runways[0]
	e := rw.Primary
	e.TurnPad = &TurnPad{Side: TurnPadRight, StartM: 10, EndM: 80, DepthM: 15}
	polys := e.PadPolygon(rw.Width)
	if len(polys) != 1 || len(polys[0]) != 4 {
		t.Fatalf("outline %v", polys)
	}
	want := [][2]float64{{10, rw.Width/2 - padOverlapM}, {80, rw.Width/2 - padOverlapM}, {80, rw.Width/2 + 15}, {10, rw.Width/2 + 15}}
	for i, q := range polys[0] {
		if x, y := endXY(e, q); math.Abs(x-want[i][0]) > 0.01 || math.Abs(y-want[i][1]) > 0.01 {
			t.Errorf("corner %d at %.2f, %.2f, want %v", i, x, y, want[i])
		}
	}
	e.TurnPad.Side = TurnPadBoth
	if len(e.PadPolygon(rw.Width)) != 2 {
		t.Error("both sides: not two outlines")
	}
	if !e.TurnPad.Left() || !e.TurnPad.Right() {
		t.Error("both sides")
	}
}

// Without a pad the layout has none and its JSON no "turnPad".
func TestNoTurnPadNoField(t *testing.T) {
	l, err := BuildLayout(rawLKPR(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range l.Runways {
		if r.Primary.TurnPad != nil || r.Secondary.TurnPad != nil {
			t.Fatalf("runway %s has a pad", r.Name())
		}
	}
	b, err := json.Marshal(l)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte("turnPad")) {
		t.Error("layout JSON has turnPad without one set")
	}
}

// A pad the layout cannot take is left out and reported.
func TestTurnPadRefused(t *testing.T) {
	g := lowiRawPads(t)["08"].Guide
	off := []LatLon{{Lat: 47.25, Lon: 11.33}, g[len(g)-1]}
	// on the centreline 20 m short of 08's pavement end (past the slack)
	short := []LatLon{g[0], {Lat: 47.2588360, Lon: 11.3312737}}
	for _, p := range []TurnPad{
		{},
		{Polygon: []LatLon{{Lat: 47.26, Lon: 11.33}, {Lat: 47.26, Lon: 11.34}}},
		{Guide: g[:1]},
		{Guide: off},
		{Guide: short},
		{Side: "middle", StartM: 0, EndM: 70, DepthM: 15},
		{Side: TurnPadLeft, StartM: -5, EndM: 70, DepthM: 15},
		{Side: TurnPadLeft, StartM: 70, EndM: 70, DepthM: 15},
		{Side: TurnPadLeft, StartM: 0, EndM: 1e6, DepthM: 15},
		{Side: TurnPadLeft, StartM: 0, EndM: 70, DepthM: 0},
	} {
		r := lowiRunway()
		r.PrimaryTurnPad = &p
		raw := RawAirport{ICAO: "LOWI", Runways: []RawRunway{r}}
		errs := CheckTurnPads(raw)
		if len(errs) != 1 || !errors.Is(errs[0], ErrBadTurnPad) {
			t.Errorf("%+v: %v", p, errs)
		}
		l, err := BuildLayout(raw)
		if err != nil {
			t.Fatal(err)
		}
		if l.Runways[0].Primary.TurnPad != nil {
			t.Errorf("%+v taken", p)
		}
	}
}
