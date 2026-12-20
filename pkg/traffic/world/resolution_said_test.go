package world

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// TestResolutionViewSaidSpeed (VECTOR.PRO #126): a speed resolution as
// GET /api/separation serves it carries the spoken instruction under
// "said" and the speed given (Mach or IAS) under "saidSpeed". Before,
// resolutionView's Said string shadowed traffic.Resolution.Said in JSON:
// the Mach was never sent.
func TestResolutionViewSaidSpeed(t *testing.T) {
	r := traffic.Resolution{Callsign: "OKEAE", Kind: traffic.ResolveSpeed, Kts: 450, Said: traffic.SaidSpeed{Mach: 0.78}}
	b, err := json.Marshal(resolutionView{At: time.Unix(0, 0).UTC(), Resolution: r, Said: "reduce speed to Mach 0.78", SaidSpeed: r.Said})
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Said      string            `json:"said"`
		SaidSpeed traffic.SaidSpeed `json:"saidSpeed"`
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.Said != "reduce speed to Mach 0.78" || got.SaidSpeed.Mach != 0.78 {
		t.Errorf("served %s: said %q, saidSpeed %+v", b, got.Said, got.SaidSpeed)
	}
	// A heading resolution has no speed given: no saidSpeed.
	b, _ = json.Marshal(resolutionView{Resolution: traffic.Resolution{Kind: traffic.ResolveHeading, HeadingDeg: 270}, Said: "turn left heading 270"})
	if strings.Contains(string(b), "saidSpeed") {
		t.Errorf("heading resolution served a saidSpeed: %s", b)
	}
}
