//go:build windows

package weather

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/insim"
	"github.com/mrlm-net/simconnect/pkg/insim/insimtest"
)

// canned is the sim's preset list as the script would pass it on.
var canned = []Preset{{Index: 0, Name: "Live weather", Live: true}, {Index: 1, Name: "Clear skies"}, {Index: 4, Name: "Storm"}}

func newTest(t *testing.T) (Weather, *insimtest.Script, *[]string) {
	t.Helper()
	s := insimtest.New()
	t.Cleanup(s.Close)
	c := insim.New(s, 0x7C10, insim.Options{Timeout: 300 * time.Millisecond, Resend: 60 * time.Millisecond, Backoff: time.Hour})
	s.Attach(c, 0x7C10)
	var asked []string
	s.Register(Handler, Version, func(req json.RawMessage) (any, error) {
		asked = append(asked, string(req))
		var q struct {
			List   bool
			Preset string
		}
		_ = json.Unmarshal(req, &q)
		if q.List {
			return map[string]any{"presets": canned}, nil
		}
		for _, p := range canned {
			if q.Preset == Live && p.Live || q.Preset != Live && strings.Contains(strings.ToUpper(p.Name), strings.ToUpper(q.Preset)) {
				return map[string]any{"index": p.Index, "name": p.Name}, nil
			}
		}
		return nil, fmt.Errorf("no weather preset %s", q.Preset)
	})
	return New(c), s, &asked
}

// TestListAndSet: the list and a preset through the handler, the asks as
// the script reads them; a preset the sim lacks is the sim's refusal.
func TestListAndSet(t *testing.T) {
	w, _, asked := newTest(t)
	ctx := context.Background()
	list, err := w.List(ctx)
	if err != nil || len(list) != 3 || list[2] != canned[2] {
		t.Fatalf("list %v %+v", err, list)
	}
	p, err := w.Set(ctx, "clear")
	if err != nil || p.Index != 1 || p.Name != "Clear skies" || p.Live {
		t.Fatalf("set %v %+v", err, p)
	}
	if p, err := w.Set(ctx, Live); err != nil || p.Index != 0 || !p.Live {
		t.Fatalf("live %v %+v", err, p)
	}
	if _, err := w.Set(ctx, "hail"); !errors.Is(err, insim.ErrFailed) {
		t.Fatalf("missing preset: %v", err)
	}
	if _, err := w.Set(ctx, ""); err == nil {
		t.Fatal("empty preset accepted")
	}
	want := []string{`{"list":true}`, `{"preset":"clear"}`, `{"preset":"LIVE"}`, `{"preset":"hail"}`}
	if strings.Join(*asked, " ") != strings.Join(want, " ") {
		t.Fatalf("asked %v", *asked)
	}
}

// TestOldPackageWithoutWeather: a package without the handler, or with an
// older one, says "update the package" and does not hang.
func TestOldPackageWithoutWeather(t *testing.T) {
	w, s, _ := newTest(t)
	s.Unregister(Handler)
	t0 := time.Now()
	if _, err := w.Set(context.Background(), "clear"); !errors.Is(err, insim.ErrUpdatePackage) {
		t.Fatalf("no handler: %v", err)
	}
	s.Register(Handler, Version-1, func(json.RawMessage) (any, error) { return nil, nil })
	s.Hello()
	time.Sleep(20 * time.Millisecond)
	if _, err := w.List(context.Background()); !errors.Is(err, insim.ErrUpdatePackage) {
		t.Fatalf("old handler: %v", err)
	}
	if time.Since(t0) > time.Second {
		t.Fatalf("took %v", time.Since(t0))
	}
}

// TestScriptVersion: the script registers the handler at Version.
func TestScriptVersion(t *testing.T) {
	b, err := os.ReadFile("../package/" + insim.HandlersPath + "/weather.js")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), fmt.Sprintf("window.__mrlmInsim.register('%s', %d,", Handler, Version)) {
		t.Fatal("weather.js does not register its version")
	}
}

// cannedMetar is the metar handler's answer for LKPR, as the script
// decodes it: a variable wind has no direction, a value the METAR lacks
// is null.
const cannedMetar = `{"icao":"LKPR","raw":"LKPR 011200Z VRB03KT 9999 FEW030 M02/M05 Q1021","wx":{"windDir":null,"windKt":3,"gustKt":null,"visM":9999,"qnh":1021,"tempC":-2,"dewC":-5,"cavok":false}}`

// TestMetar: by station and by position, the asks as the script reads
// them, the decoding as given, nulls as nil; a station without a METAR is
// the sim's refusal.
func TestMetar(t *testing.T) {
	w, s, _ := newTest(t)
	var asked []string
	s.Register(MetarHandler, MetarVersion, func(req json.RawMessage) (any, error) {
		asked = append(asked, string(req))
		if strings.Contains(string(req), "XXXX") {
			return nil, errors.New("no METAR")
		}
		return json.RawMessage(cannedMetar), nil
	})
	ctx := context.Background()
	m, err := w.Metar(ctx, "LKPR")
	if err != nil || m.ICAO != "LKPR" || !strings.HasPrefix(m.Raw, "LKPR 011200Z") {
		t.Fatalf("%v %+v", err, m)
	}
	x := m.Wx
	if x.WindDir != nil || x.WindKt == nil || *x.WindKt != 3 || x.GustKt != nil || *x.QNH != 1021 || *x.TempC != -2 || *x.DewC != -5 || *x.VisM != 9999 || x.CAVOK {
		t.Fatalf("decoded %+v", x)
	}
	if _, err := w.MetarAt(ctx, 50.1, 14.26); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Metar(ctx, "XXXX"); !errors.Is(err, insim.ErrFailed) {
		t.Fatalf("no METAR: %v", err)
	}
	if _, err := w.MetarAt(ctx, 91, 0); err == nil {
		t.Fatal("latitude 91 asked")
	}
	if _, err := w.Metar(ctx, ""); err == nil {
		t.Fatal("no station asked")
	}
	want := []string{`{"icao":"LKPR"}`, `{"lat":50.1,"lon":14.26}`, `{"icao":"XXXX"}`}
	if strings.Join(asked, " ") != strings.Join(want, " ") {
		t.Fatalf("asked %v", asked)
	}
	s.Unregister(MetarHandler)
	s.Hello()
	time.Sleep(20 * time.Millisecond)
	if _, err := w.Metar(ctx, "LKPR"); !errors.Is(err, insim.ErrUpdatePackage) {
		t.Fatalf("old package: %v", err)
	}
}

// TestMetarScriptVersion: the script registers the handler at
// MetarVersion.
func TestMetarScriptVersion(t *testing.T) {
	b, err := os.ReadFile("../package/" + insim.HandlersPath + "/metar.js")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), fmt.Sprintf("window.__mrlmInsim.register('%s', %d,", MetarHandler, MetarVersion)) {
		t.Fatal("metar.js does not register its version")
	}
}
