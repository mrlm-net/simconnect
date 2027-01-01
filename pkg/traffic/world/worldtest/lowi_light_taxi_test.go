package worldtest

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/nav"
	"github.com/mrlm-net/simconnect/pkg/traffic"
	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

// TestLOWILightAircraftTaxi replays OKLUX at LOWI (live): a C172 VFR
// departure on GA stand 14, facing 088 with its taxilane behind, called
// "request pushback and start up", was approved "facing west" and pushed
// round on the spot. A light aircraft never gets a pushback (CAP 413
// 4.11-4.12): its first call to ground is "stand 14, request taxi", ground
// answers with a taxi clearance and no pushback or start-up, and it taxis
// out under its own power, never in the pushback state.
func TestLOWILightAircraftTaxi(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the World")
	}
	const tail, model = "OKLUX", "Asobo PassiveAircraft C172"
	log := &lockedBuf{}
	o := Options{DataDir: lowiData(t), ICAO: "LOWI", Manual: true, FrameRate: 10, AircraftTitles: []string{model}}
	o.World.Output = log
	h, err := Start(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	defer func() {
		if t.Failed() {
			_ = os.WriteFile(filepath.Join(os.TempDir(), "lowi-light-taxi.log"), []byte(log.String()), 0o644)
		}
	}()
	wx := nav.StaticWeather(270, 3, 9999, 8, 0, 1018)
	h.World.SetWeather(&wx)
	if _, err := h.World.Do(http.MethodPost, "/api/runway-use", map[string]string{"icao": "LOWI", "runway": "26"}); err != nil {
		t.Fatalf("runway-use 26: %v", err)
	}
	stand := -1
	for i, p := range h.Layout.Parking {
		if p.Label() == "14" && p.Radius < 20 {
			stand = i
		}
	}
	if stand < 0 {
		t.Fatal("no GA stand 14")
	}
	if _, err := h.World.Do(http.MethodPost, "/api/control", world.SpawnRequest{Kind: "departure", ICAO: "LOWI", Tail: tail, Model: model,
		Stand: stand, Runway: "26", Circuit: true, PushInMin: 1}); err != nil {
		t.Fatalf("spawn: %v", err)
	}
	var states []string
	taxiing := h.Until(20*time.Minute, func() bool {
		v, ok := h.Aircraft(tail)
		if ok && (len(states) == 0 || states[len(states)-1] != v.State) {
			states = append(states, v.State)
		}
		return ok && v.State == traffic.TaxiTaxiing.String()
	})
	var radio []string
	var first *traffic.Transmission
	cleared := false
	for _, tx := range h.Heard() {
		if tx.Callsign != tail {
			continue
		}
		radio = append(radio, tx.At.Format("15:04:05")+" "+tx.Text)
		if tx.Position != traffic.PosGround {
			continue
		}
		if tx.Pilot && first == nil {
			c := tx
			first = &c
		}
		low := strings.ToLower(tx.Text)
		switch {
		case tx.Intent == traffic.IntentRequestPushback || tx.Intent == traffic.IntentRequestStartUp ||
			tx.Intent == traffic.IntentPushback || tx.Intent == traffic.IntentStartUp ||
			strings.Contains(low, "pushback") || strings.Contains(low, "start up"):
			t.Errorf("a light aircraft's push or start-up: %q", tx.Text)
		case !tx.Pilot && tx.Intent == traffic.IntentTaxi:
			cleared = true
		}
	}
	t.Logf("states %v\nradio:\n%s", states, strings.Join(radio, "\n"))
	if !taxiing {
		t.Fatalf("%s not taxiing after 20 minutes: %v", tail, states)
	}
	for _, s := range states {
		if s == traffic.TaxiPushback.String() {
			t.Errorf("pushed back: %v", states)
		}
	}
	if first == nil || first.Intent != traffic.IntentRequestTaxi || !strings.Contains(first.Text, "stand 14") {
		t.Errorf("first call to ground %+v, want its taxi request from stand 14", first)
	}
	if !cleared {
		t.Error("no taxi clearance from ground")
	}
}
