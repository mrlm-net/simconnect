package world

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/mrlm-net/simconnect/pkg/airport"
)

// lowiSim is a LOWI-like layout as the simulator gives it: 08/26 and
// 08L/26R, no turning pads.
func lowiSim() airport.RawAirport {
	return airport.RawAirport{
		ICAO: "LOWI", Latitude: 47.2602, Longitude: 11.3443, Altitude: 581,
		Runways: []airport.RawRunway{
			{Latitude: 47.26023819297552, Longitude: 11.344278305768967, Altitude: 581, Heading: 80.9999, Length: 1953.0073, Width: 43.54,
				PrimaryNumber: 8, SecondaryNumber: 26},
			{Latitude: 47.261564545333385, Longitude: 11.339779794216156, Altitude: 581, Heading: 81.629265, Length: 339.64133, Width: 40.870724,
				PrimaryNumber: 8, PrimaryDesignator: 1, SecondaryNumber: 26, SecondaryDesignator: 2},
		},
	}
}

// writeOverlay writes an overlay root with LOWI's data: 08 and 26 with a
// pad each, 26R a pad refused (no depth), and 17/35, a runway the live
// layout lacks, with one. It returns the root.
func writeOverlay(t *testing.T) string {
	t.Helper()
	data := lowiSim()
	data.Runways[0].PrimaryTurnPad = &airport.TurnPad{Side: airport.TurnPadRight, StartM: 0, EndM: 60, DepthM: 20}
	data.Runways[0].SecondaryTurnPad = &airport.TurnPad{Side: airport.TurnPadLeft, StartM: 10, EndM: 80, DepthM: 25}
	data.Runways[1].SecondaryTurnPad = &airport.TurnPad{Side: airport.TurnPadBoth, StartM: 0, EndM: 30}
	data.Runways = append(data.Runways, airport.RawRunway{Latitude: 47.25, Longitude: 11.35, Heading: 170, Length: 1000, Width: 30,
		PrimaryNumber: 17, SecondaryNumber: 35, PrimaryTurnPad: &airport.TurnPad{Side: airport.TurnPadRight, EndM: 40, DepthM: 15}})
	root := t.TempDir()
	writeOverlayJSON(t, filepath.Join(root, "LOWI", dumpLayout), data)
	return root
}

func writeOverlayJSON(t *testing.T, path string, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// pads is each runway end's turning pad by name.
func pads(l *airport.Layout) map[string]*airport.TurnPad {
	m := map[string]*airport.TurnPad{}
	for _, rw := range l.Runways {
		m[rw.Primary.Name], m[rw.Secondary.Name] = rw.Primary.TurnPad, rw.Secondary.TurnPad
	}
	return m
}

// wantLOWIPads: 08 and 26 have their pads, 08L none, 26R's refused one
// left out.
func wantLOWIPads(t *testing.T, l *airport.Layout) {
	t.Helper()
	p := pads(l)
	if p["08"] == nil || p["08"].Side != airport.TurnPadRight || p["08"].EndM != 60 {
		t.Errorf("08 pad %+v", p["08"])
	}
	if p["26"] == nil || p["26"].Side != airport.TurnPadLeft || p["26"].DepthM != 25 {
		t.Errorf("26 pad %+v", p["26"])
	}
	if p["08L"] != nil || p["26R"] != nil {
		t.Errorf("08L %+v, 26R %+v: want none (26R's refused)", p["08L"], p["26R"])
	}
	if len(l.Runways) != 2 {
		t.Errorf("%d runways: the overlay's 17/35 added", len(l.Runways))
	}
}

// A layout from the simulator, without pads, gets the overlay's on the
// ends of the same name; the one the loader put in the cache is replaced,
// and the simulator's own layout is left as it was.
func TestOverlaySimLayout(t *testing.T) {
	w := New(Options{DataDir: t.TempDir(), Overlay: writeOverlay(t)})
	sim, err := airport.BuildLayout(lowiSim())
	if err != nil {
		t.Fatal(err)
	}
	w.st.cache.Put(sim) // as the loader does
	got := w.st.loadedLayout(sim)
	wantLOWIPads(t, got)
	if c, _ := w.st.cache.Layout("LOWI"); c != got {
		t.Error("cache keeps the layout without the pads")
	}
	if p := pads(sim); p["08"] != nil || p["26"] != nil {
		t.Errorf("the simulator's layout changed: %+v", p)
	}
}

// No overlay: no pads, the same layout.
func TestOverlayNone(t *testing.T) {
	w := New(Options{DataDir: t.TempDir()})
	sim, err := airport.BuildLayout(lowiSim())
	if err != nil {
		t.Fatal(err)
	}
	if got := w.st.loadedLayout(sim); got != sim {
		t.Error("layout replaced without an overlay")
	}
	// An overlay root without the airport: the same.
	w = New(Options{DataDir: t.TempDir(), Overlay: t.TempDir()})
	if got := w.st.loadedLayout(sim); got != sim {
		t.Error("layout replaced without the airport's file")
	}
	for name, p := range pads(sim) {
		if p != nil {
			t.Errorf("%s pad %+v", name, p)
		}
	}
}

// The disk cache keeps the simulator's records: no pads in its file, the
// pads still on the layout read from it.
func TestOverlaySimCache(t *testing.T) {
	dataDir := t.TempDir()
	w := New(Options{DataDir: dataDir, Overlay: writeOverlay(t)})
	sc := newSimCache(dataDir, "s")
	sc.writeLayout(lowiSim())
	l, _, ok := w.st.keptLayout(newSimCache(dataDir, "s"), "LOWI")
	if !ok {
		t.Fatal("kept layout not read")
	}
	wantLOWIPads(t, l)
	b, err := os.ReadFile(sc.path("LOWI", dumpLayout))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte("TurnPad")) {
		t.Errorf("cache file has pads: %s", b)
	}
	// Read again: still applied, the file still without them.
	if l, _, _ := w.st.keptLayout(newSimCache(dataDir, "s"), "LOWI"); pads(l)["08"] == nil {
		t.Error("pads missing on the second cache hit")
	}
}

// A layout file (LoadFile, LoadAirportDir) gets them; one that has its own
// pad keeps it, not given the overlay's.
func TestOverlayLoadFile(t *testing.T) {
	root := writeOverlay(t)
	w := New(Options{DataDir: t.TempDir(), Overlay: root})
	dump := filepath.Join(t.TempDir(), "LOWI.json")
	own := lowiSim()
	own.Runways[0].SecondaryTurnPad = &airport.TurnPad{Side: airport.TurnPadRight, StartM: 5, EndM: 50, DepthM: 12}
	writeOverlayJSON(t, dump, own)
	if _, err := w.LoadFile(dump); err != nil {
		t.Fatal(err)
	}
	l, _ := w.st.cache.Layout("LOWI")
	p := pads(l)
	if p["08"] == nil || p["08"].EndM != 60 {
		t.Errorf("08 pad %+v", p["08"])
	}
	if p["26"] == nil || p["26"].DepthM != 12 {
		t.Errorf("26 pad %+v: want the file's own", p["26"])
	}
}

// A layout from an actuator (the director's wire feed) gets them too.
func TestOverlayWireFeed(t *testing.T) {
	sim, err := airport.BuildLayout(lowiSim())
	if err != nil {
		t.Fatal(err)
	}
	args := make([]json.RawMessage, 3)
	for i, v := range []any{"LOWI", sim, ""} {
		if args[i], err = json.Marshal(v); err != nil {
			t.Fatal(err)
		}
	}
	cache := airport.NewCache()
	if err := feedInOverlay(wireMsg{Kind: "feed", Method: "layout", Args: args}, &recFeed{}, cache, writeOverlay(t)); err != nil {
		t.Fatal(err)
	}
	l, ok := cache.Layout("LOWI")
	if !ok {
		t.Fatal("not cached")
	}
	wantLOWIPads(t, l)
}
