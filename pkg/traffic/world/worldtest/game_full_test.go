package worldtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/dict"
	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

// TestGameFieldFullHoldsFlight (VECTOR.PRO #119): LKPR with every stand but
// two closed (stand rules), the game spawning a flight every 30 s. Once the
// two are taken, the next flight waits for a stand, said once ("full"), and
// no other flight is drawn meanwhile; freed, the same flight comes. Before,
// each refusal ("no free suitable stand") was tried again as a new flight,
// a stream of refused call signs (TFFJ: 158 in 4 sessions).
func TestGameFieldFullHoldsFlight(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the World")
	}
	h, err := Start(Options{DataDir: dataDir(t), ICAO: "LKPR", Manual: true, FrameRate: 10})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	defer dict.Reset("traffic.standRules")
	open := map[string]bool{"B10": true, "C22": true}
	var closed []map[string]any
	for _, p := range h.Layout.Parking {
		if !open[p.Label()] {
			closed = append(closed, map[string]any{"stand": "LKPR " + p.Label(), "closed": true})
		}
	}
	b, _ := json.Marshal(closed)
	if err := dict.Use("traffic.standRules", b); err != nil {
		t.Fatal(err)
	}
	if _, err := h.World.Do(http.MethodPost, "/api/game", map[string]any{"on": true, "icao": "LKPR", "intervalSec": 30}); err != nil {
		t.Fatal(err)
	}
	events := func() []string {
		var g struct {
			Events []string `json:"events"`
		}
		b, err := h.World.Do(http.MethodGet, "/api/game", nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, &g); err != nil {
			t.Fatal(err)
		}
		return g.Events
	}
	count := func(sub string) (n int) {
		for _, e := range events() {
			if strings.Contains(e, sub) {
				n++
			}
		}
		return n
	}
	// Two flights on the two stands, then full for 10 minutes.
	h.Until(12*time.Minute, func() bool { return false })
	if n := count("full: no free stand"); n != 1 {
		t.Errorf("%d \"full\" events in 10 minutes full, want 1: %q", n, events())
	}
	if n := count("no free suitable stand"); n > 0 {
		t.Errorf("%d flights refused \"no free suitable stand\", want none: %q", n, events())
	}
	held := ""
	for _, e := range events() {
		if i := strings.Index(e, "full: no free stand for "); i >= 0 {
			held = strings.Fields(e[i+len("full: no free stand for "):])[0]
		}
	}
	if held == "" {
		t.Fatal("no flight held for a stand")
	}
	// A stand freed: the held flight comes, the same call sign.
	var gone world.ControlView
	for _, v := range h.World.Snapshot().Aircraft {
		if !v.Done && (v.Stand == "B10" || v.Stand == "C22") {
			gone = v
		}
	}
	if gone.ID == 0 {
		t.Fatal("nobody on B10 or C22")
	}
	if _, err := h.World.Do(http.MethodPost, fmt.Sprintf("/api/control/%d/remove", gone.ID), nil); err != nil {
		t.Fatal(err)
	}
	if !h.Until(3*time.Minute, func() bool {
		_, ok := h.Aircraft(held)
		return ok
	}) {
		t.Errorf("%s not spawned once %s left %s: %q", held, gone.Tail, gone.Stand, events())
	}
}
