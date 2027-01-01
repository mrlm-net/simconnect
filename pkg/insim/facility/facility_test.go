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
