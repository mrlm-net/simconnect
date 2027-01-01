//go:build windows

package facility

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airspace"
	"github.com/mrlm-net/simconnect/pkg/insim"
	"github.com/mrlm-net/simconnect/pkg/insim/insimtest"
)

// The handlers' answers as the script gives them (canned, the shapes of
// facility.js; values made up).
const (
	cannedAirport = `{"icao":"LKPR","name":"Vaclav Havel Airport Prague","city":"Prague","lat":50.1008,"lon":14.26,"altitude":380,"region":"LK","iata":"PRG","towered":true,"transitionAlt":1524,"transitionLevel":1524,
"magvar":4.5,"magvarFrom":"ils",
"runways":[{"designation":"06-24","direction":243.9,"latitude":50.1,"longitude":14.25,"elevation":370,"length":3715,"width":45,"surface":4,"primaryILS":{"name":"IRP","freqMHz":110.55,"magvar":4.5,"icao":"IRP"}}],
"frequencies":[{"name":"RUZYNE TOWER","freqMHz":118.31,"type":6,"icao":"LKPR"}]}`
	cannedMagVar    = `{"icao":"EDDM","magvar":3.4,"from":"ils"}`
	cannedBoundries = `{"boundaries":[
{"id":4294967297,"name":"PRAHA CTR","designation":"","type":5,"minAlt":0,"maxAlt":1524,"minAltType":2,"maxAltType":1,"topLeft":{"lat":50.3,"long":14.0},"bottomRight":{"lat":49.9,"long":14.6},
 "vectors":[{"type":1,"originId":0,"lat":50.3,"lon":14.0,"radius":0},{"type":2,"originId":0,"lat":50.3,"lon":14.6,"radius":0},{"type":2,"originId":0,"lat":49.9,"lon":14.6,"radius":0},{"type":2,"originId":0,"lat":49.9,"lon":14.0,"radius":0}]},
{"id":4294967298,"name":"LKR1","designation":"R1","type":15,"minAlt":0,"maxAlt":3000,"minAltType":1,"maxAltType":1,"topLeft":{"lat":50.2,"long":14.1},"bottomRight":{"lat":50.0,"long":14.3},
 "vectors":[{"type":3,"originId":0,"lat":50.1,"lon":14.2,"radius":0},{"type":6,"originId":0,"lat":0,"lon":0,"radius":5000}]}]}`
)

func newTest(t *testing.T) (Facility, *insimtest.Script, *[]string) {
	t.Helper()
	s := insimtest.New()
	t.Cleanup(s.Close)
	c := insim.New(s, 0x7C20, insim.Options{Timeout: 300 * time.Millisecond, Resend: 60 * time.Millisecond, Backoff: time.Hour})
	s.Attach(c, 0x7C20)
	var asked []string
	canned := func(name, res string) {
		s.Register(name, Version, func(req json.RawMessage) (any, error) {
			asked = append(asked, name+" "+string(req))
			if strings.Contains(string(req), "XXXX") {
				return nil, errors.New("no airport XXXX")
			}
			return json.RawMessage(res), nil
		})
	}
	canned(AirportHandler, cannedAirport)
	canned(MagVarHandler, cannedMagVar)
	canned(BoundariesHandler, cannedBoundries)
	return New(c), s, &asked
}

// TestAirport: the facility data decoded, runways, ILS and frequencies
// included; a missing airport is the sim's refusal.
func TestAirport(t *testing.T) {
	f, _, asked := newTest(t)
	ctx := context.Background()
	a, err := f.Airport(ctx, "LKPR")
	if err != nil {
		t.Fatal(err)
	}
	if a.ICAO != "LKPR" || a.City != "Prague" || a.IATA != "PRG" || !a.Towered || a.MagVar != 4.5 || a.MagVarFrom != "ils" || a.Lat != 50.1008 {
		t.Fatalf("airport %+v", a)
	}
	if len(a.Runways) != 1 || a.Runways[0].Designation != "06-24" || a.Runways[0].Length != 3715 || a.Runways[0].PrimaryILS == nil || a.Runways[0].PrimaryILS.FreqMHz != 110.55 || a.Runways[0].SecondaryILS != nil {
		t.Fatalf("runways %+v", a.Runways)
	}
	if len(a.Frequencies) != 1 || a.Frequencies[0].Name != "RUZYNE TOWER" || a.Frequencies[0].FreqMHz != 118.31 {
		t.Fatalf("frequencies %+v", a.Frequencies)
	}
	if _, err := f.Airport(ctx, "XXXX"); !errors.Is(err, insim.ErrFailed) {
		t.Fatalf("missing: %v", err)
	}
	if _, err := f.Airport(ctx, ""); err == nil {
		t.Fatal("no airport asked")
	}
	if want := `airport {"icao":"LKPR"}`; (*asked)[0] != want {
		t.Fatalf("asked %v", *asked)
	}
}

// TestMagVar: the variation and where it came from.
func TestMagVar(t *testing.T) {
	f, _, asked := newTest(t)
	m, err := f.MagVar(context.Background(), "EDDM")
	if err != nil || m.MagVar != 3.4 || m.From != "ils" || m.ICAO != "EDDM" {
		t.Fatalf("%v %+v", err, m)
	}
	if (*asked)[0] != `magvar {"icao":"EDDM"}` {
		t.Fatalf("asked %v", *asked)
	}
}

// TestBoundaries: the airspaces as pkg/airspace records: class and kind,
// floor and ceiling, an outline that Shape closes (a polygon, a circle);
// the radius sent, the default when 0.
func TestBoundaries(t *testing.T) {
	f, _, asked := newTest(t)
	ctx := context.Background()
	bs, err := f.Boundaries(ctx, 50.1, 14.26, 0)
	if err != nil || len(bs) != 2 {
		t.Fatalf("%v %d", err, len(bs))
	}
	ctr, r1 := bs[0], bs[1]
	if ctr.Type != airspace.ClassD || !ctr.Type.IsClass() || ctr.Name != "PRAHA CTR" || ctr.MaxAlt != 1524 || ctr.MinAltType != airspace.AltAGL {
		t.Fatalf("CTR %+v", ctr)
	}
	if r1.Type != airspace.Restricted || r1.Designation != "R1" {
		t.Fatalf("R1 %+v", r1)
	}
	for _, b := range bs {
		sh, err := b.Shape()
		if err != nil || len(sh.Rings) != 1 || !sh.Inside(50.1, 14.2) {
			t.Fatalf("%s: shape %v %+v", b.Name, err, sh)
		}
	}
	if _, err := f.Boundaries(ctx, 50.1, 14.26, 5000); err != nil {
		t.Fatal(err)
	}
	want := []string{
		fmt.Sprintf(`boundaries {"lat":50.1,"lon":14.26,"radius":%d}`, DefaultRadiusM),
		`boundaries {"lat":50.1,"lon":14.26,"radius":5000}`,
	}
	if strings.Join(*asked, "|") != strings.Join(want, "|") {
		t.Fatalf("asked %v", *asked)
	}
	if _, err := f.Boundaries(ctx, 95, 0, 0); err == nil {
		t.Fatal("latitude 95 asked")
	}
}

// cannedRounded is a boundaries answer as facility.js gives it now:
// positions to 5 decimals, empty fields (originId 0, radius 0,
// designation "", minAlt 0) left out, no "__Type".
const cannedRounded = `{"boundaries":[
{"id":26980986648976,"name":"INNSBRUCK CTR","type":5,"maxAlt":3048.000244140625,"minAltType":2,"maxAltType":1,"topLeft":{"lat":47.3,"long":11.2},"bottomRight":{"lat":47.2,"long":11.5},
 "vectors":[{"type":1,"lat":47.3,"lon":11.2},{"type":2,"lat":47.3,"lon":11.5},{"type":2,"lat":47.2,"lon":11.5},{"type":2,"lat":47.2,"lon":11.2}]},
{"id":26980986648977,"name":"LOR1","designation":"R1","type":15,"maxAlt":3000,"minAltType":1,"maxAltType":1,"topLeft":{"lat":47.3,"long":11.3},"bottomRight":{"lat":47.2,"long":11.4},
 "vectors":[{"type":3,"lat":47.26012,"lon":11.34389},{"type":6,"radius":5000}]}]}`

// TestRoundedBoundariesDecode: the rounded answer with its empty fields
// left out decodes to the same records: zero where left out, outlines
// that close.
func TestRoundedBoundariesDecode(t *testing.T) {
	var res struct {
		Boundaries []airspace.Airspace `json:"boundaries"`
	}
	if err := json.Unmarshal([]byte(cannedRounded), &res); err != nil || len(res.Boundaries) != 2 {
		t.Fatalf("%v %d", err, len(res.Boundaries))
	}
	ctr, r1 := res.Boundaries[0], res.Boundaries[1]
	if ctr.Type != airspace.ClassD || ctr.MinAlt != 0 || ctr.Designation != "" || ctr.TopLeft.Long != 11.2 || ctr.Vectors[1].OriginID != 0 || ctr.Vectors[1].Radius != 0 {
		t.Fatalf("CTR %+v", ctr)
	}
	if r1.Designation != "R1" || r1.Vectors[0].Lat != 47.26012 || r1.Vectors[1].Radius != 5000 || r1.Vectors[1].Lat != 0 {
		t.Fatalf("R1 %+v", r1)
	}
	for _, b := range res.Boundaries {
		if sh, err := b.Shape(); err != nil || len(sh.Rings) != 1 || !sh.Inside(47.26, 11.34) {
			t.Fatalf("%s: shape %v %+v", b.Name, err, sh)
		}
	}
}

// TestScriptRoundsBoundaries: facility.js rounds the positions (vectors and
// the box) to 5 decimals and leaves empty fields out (text check: CI has
// no node; TestCoreBoundariesInParts runs it where node is).
func TestScriptRoundsBoundaries(t *testing.T) {
	b, err := os.ReadFile("../package/" + insim.HandlersPath + "/facility.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"return num(x) === null ? null : Math.round(x * 1e5) / 1e5;",
		"if (v === null || v === undefined || v === 0 || v === '') return;",
		"put(o, 'lat', at5(p && p.lat));", "put(o, 'long', at5(p && p.long));",
		"put(w, 'lat', at5(v.lat));", "put(w, 'lon', at5(v.lon));",
		"put(w, 'originId', num(v.originId));", "put(w, 'radius', num(v.radius));",
		"o.topLeft = latLongOut(b.topLeft);", "o.bottomRight = latLongOut(b.bottomRight);",
		"return { boundaries: bs.map(boundaryOut) };",
	} {
		if !strings.Contains(string(b), want) {
			t.Errorf("facility.js lacks %q", want)
		}
	}
}

// TestLargeBoundariesInParts: 231 boundaries of 150 points each (the LOWI
// search's count), over the part size, arrive through parts and decode
// whole.
func TestLargeBoundariesInParts(t *testing.T) {
	f, s, _ := newTest(t)
	type vec struct {
		Type int     `json:"type"`
		Lat  float64 `json:"lat"`
		Lon  float64 `json:"lon"`
	}
	type rec struct {
		ID      uint64 `json:"id"`
		Name    string `json:"name"`
		Type    int    `json:"type"`
		Vectors []vec  `json:"vectors"`
	}
	var big []rec
	for i := range 231 {
		r := rec{ID: uint64(26980986648976 + i), Name: fmt.Sprintf("INNSBRUCK Ř %d", i), Type: 4}
		for k := range 150 {
			ty := 2
			if k == 0 {
				ty = 1
			}
			r.Vectors = append(r.Vectors, vec{ty, 47.26012 + float64(k)*1e-5, 11.34389 + float64(i)*1e-5})
		}
		big = append(big, r)
	}
	s.Register(BoundariesHandler, Version, func(json.RawMessage) (any, error) {
		return map[string]any{"boundaries": big}, nil
	})
	bs, err := f.Boundaries(context.Background(), 47.26, 11.34, 20000)
	if err != nil {
		t.Fatal(err)
	}
	if len(bs) != 231 || s.PartsSent() < 2 {
		t.Fatalf("%d boundaries, %d parts", len(bs), s.PartsSent())
	}
	for i, b := range bs {
		if b.ID != big[i].ID || b.Name != big[i].Name || len(b.Vectors) != 150 || b.Vectors[149].Lat != big[i].Vectors[149].Lat || b.Vectors[0].Lon != big[i].Vectors[0].Lon {
			t.Fatalf("boundary %d: %+v", i, b)
		}
	}
}

// TestOldPackage: a package without the facility handlers says "update
// the package", quickly.
func TestOldPackage(t *testing.T) {
	f, s, _ := newTest(t)
	for _, h := range []string{AirportHandler, MagVarHandler, BoundariesHandler} {
		s.Unregister(h)
	}
	s.Hello()
	time.Sleep(20 * time.Millisecond)
	ctx := context.Background()
	if _, err := f.Airport(ctx, "LKPR"); !errors.Is(err, insim.ErrUpdatePackage) {
		t.Fatalf("airport: %v", err)
	}
	if _, err := f.MagVar(ctx, "LKPR"); !errors.Is(err, insim.ErrUpdatePackage) {
		t.Fatalf("magvar: %v", err)
	}
	if _, err := f.Boundaries(ctx, 50, 14, 0); !errors.Is(err, insim.ErrUpdatePackage) {
		t.Fatalf("boundaries: %v", err)
	}
}

// TestScriptVersions: facility.js registers each handler at Version.
func TestScriptVersions(t *testing.T) {
	b, err := os.ReadFile("../package/" + insim.HandlersPath + "/facility.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{AirportHandler, MagVarHandler, BoundariesHandler} {
		if !strings.Contains(string(b), fmt.Sprintf("reg('%s', %d,", h, Version)) {
			t.Errorf("facility.js does not register %s at version %d", h, Version)
		}
	}
}
