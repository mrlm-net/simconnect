package world

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrlm-net/simconnect/pkg/airport"
)

// TestArrivalSTARIntoRunwayLOWI: at LOWI the "B" STARs end at ELMEM, where
// only the approaches to 08 begin (flown to 26 they made a 30-minute
// detour round the valley). An arrival to 26 given a STAR at random never
// gets one of them; to 08 they are still given. Real LOWI data, where
// present (a subtest).
func TestArrivalSTARIntoRunwayLOWI(t *testing.T) {
	t.Run("LOWI", func(t *testing.T) {
		d := os.Getenv("SIMCONNECT_DATA")
		lb, err1 := os.ReadFile(filepath.Join(d, "LOWI", "layout.json"))
		pb, err2 := os.ReadFile(filepath.Join(d, "LOWI", "procedures.json"))
		if d == "" || err1 != nil || err2 != nil {
			t.Skip("no LOWI data (SIMCONNECT_DATA)")
		}
		var raw airport.RawAirport
		var p airport.Procedures
		if err := json.Unmarshal(lb, &raw); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(pb, &p); err != nil {
			t.Fatal(err)
		}
		l, err := airport.BuildLayout(raw)
		if err != nil {
			t.Fatal(err)
		}
		g, err := airport.BuildGraph(l)
		if err != nil {
			t.Fatal(err)
		}
		endsB := func(name string) bool { return strings.HasSuffix(strings.ToUpper(name), "B") }
		hasB := false
		for _, s := range p.STARsFor("26") {
			hasB = hasB || endsB(s.Name)
		}
		if !hasB {
			t.Fatal("fixture: no B STAR listed for 26 (STARsFor)")
		}
		cc := &controlCenter{procedures: func(icao string) (airport.Procedures, bool) { return p, icao == "LOWI" }}
		got := map[string]map[string]int{"26": {}, "08": {}}
		for rwy := range got {
			for i := 0; i < 200; i++ {
				_, name, _, err := cc.procedureFor(g, SpawnRequest{Kind: "arrival", ICAO: "LOWI", Runway: rwy})
				if err != nil {
					t.Fatalf("%s: %v", rwy, err)
				}
				got[rwy][name]++
			}
		}
		t.Logf("STARs picked: %v", got)
		for name, n := range got["26"] {
			if endsB(name) {
				t.Errorf("arrival to 26 given %s (%d of 200): it ends at ELMEM, 08's approaches only", name, n)
			}
		}
		b08 := false
		for name := range got["08"] {
			b08 = b08 || endsB(name)
		}
		if !b08 {
			t.Errorf("no B STAR given to 08 in 200: %v", got["08"])
		}
	})
}
