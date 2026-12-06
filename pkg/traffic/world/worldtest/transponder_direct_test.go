package worldtest

import (
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

// TestApproachDirectFixPresentHeadingSquawk: approach clears an arrival on
// its STAR direct to a fix of its route by name, then has it continue the
// heading it flies, gives it a code and has it ident. The engine says each,
// flies it and reports the code and the pulse; a fix not on its route, or
// behind it, is refused.
func TestApproachDirectFixPresentHeadingSquawk(t *testing.T) {
	h := startLKPR(t)
	no := false
	if err := h.World.SetSchedule(world.ScheduleSettings{Enabled: true, Airports: []string{"LKPR"}, Density: 3, MaxAircraft: 3, VFR: &no}); err != nil {
		t.Fatal(err)
	}
	var arr world.ControlView
	if !h.Until(20*time.Minute, func() bool {
		for _, v := range h.World.Snapshot().Aircraft {
			if v.Kind == "arrival" && v.State == "approaching" && v.AltFt > 9000 && len(v.AirFixes) >= 3 {
				arr = v
				return true
			}
		}
		return false
	}) {
		t.Fatal("no arrival on its STAR above 9000 ft with three fixes ahead")
	}
	do := func(action string, body map[string]any) error {
		_, err := h.World.Do(http.MethodPost, "/api/approach/LKPR/"+arr.Tail+"/"+action, body)
		return err
	}
	// In the landing sequence and flying its STAR a moment after it
	// appears; from then on a fix not on its route is refused for that.
	var err error
	if !h.Until(2*time.Minute, func() bool {
		err = do("direct", map[string]any{"fix": "NOSUCH"})
		return err != nil && strings.Contains(err.Error(), "no such fix ahead")
	}) {
		t.Fatalf("direct NOSUCH: %v", err)
	}
	v, _ := h.Aircraft(arr.Tail)
	if len(v.AirFixes) < 3 {
		t.Skipf("%s: %d fixes ahead now", v.Tail, len(v.AirFixes))
	}
	skipped, fix := v.AirFixes[0].Ident, v.AirFixes[1].Ident
	if err := do("direct", map[string]any{"fix": strings.ToLower(fix)}); err != nil {
		t.Fatalf("direct %s: %v", fix, err)
	}
	h.Advance(time.Second)
	if !h.Said(arr.Tail, "cleared direct to "+fix) {
		t.Errorf("direct %s not said", fix)
	}
	if v, _ := h.Aircraft(arr.Tail); v.Instruction != "direct "+fix {
		t.Errorf("its card says %q", v.Instruction)
	}
	if err := do("direct", map[string]any{"fix": skipped}); err == nil {
		t.Errorf("direct %s, behind it now, taken", skipped)
	}

	// Continue present heading: the one it flies, flown on.
	h.Advance(30 * time.Second)
	v, _ = h.Aircraft(arr.Tail)
	was := v.Heading
	if err := do("heading", map[string]any{"present": true}); err != nil {
		t.Fatalf("present heading: %v", err)
	}
	h.Advance(time.Second)
	if !h.Said(arr.Tail, "continue present heading") {
		t.Error("present heading not said")
	}
	h.Advance(90 * time.Second)
	v, _ = h.Aircraft(arr.Tail)
	if off := math.Abs(math.Mod(v.Heading-was+540, 360) - 180); off > 10 {
		t.Errorf("flying %.0f° 90 s after continue present heading at %.0f°", v.Heading, was)
	}
	if !strings.HasPrefix(v.Instruction, "present heading ") {
		t.Errorf("its card says %q", v.Instruction)
	}

	// Squawk and ident on the control route, as any aircraft of ours.
	if _, err := h.World.Do(http.MethodPost, fmt.Sprintf("/api/control/%d/squawk?code=4521", arr.ID), nil); err != nil {
		t.Fatalf("squawk: %v", err)
	}
	if _, err := h.World.Do(http.MethodPost, fmt.Sprintf("/api/control/%d/ident", arr.ID), nil); err != nil {
		t.Fatalf("ident: %v", err)
	}
	h.Advance(time.Second)
	v, _ = h.Aircraft(arr.Tail)
	if v.Squawk != "4521" || !v.Ident {
		t.Errorf("squawk %q ident %v, want 4521 and the pulse", v.Squawk, v.Ident)
	}
	if !h.Said(arr.Tail, "squawk 4521") || !h.Said(arr.Tail, "squawk ident") {
		t.Error("squawk or ident not said")
	}
	h.Advance(20 * time.Second)
	if v, _ := h.Aircraft(arr.Tail); v.Ident || v.Squawk != "4521" {
		t.Errorf("20 s on: ident %v squawk %q, want the pulse over and 4521 kept", v.Ident, v.Squawk)
	}
}

// TestStaffedDepartureDirectFixPresentHeading: the departure radar clears a
// departure handed over direct to a fix of its SID by name, said and flown;
// a name not on its route is refused; then continue present heading.
func TestStaffedDepartureDirectFixPresentHeading(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the World")
	}
	h, err := Start(Options{DataDir: dataDir(t), ICAO: "LKPR", Manual: true, FrameRate: 10})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	h.World.SetStaffed([]world.StaffedStation{{ICAO: "LKPR", Position: "departure", Mode: "silent"}})
	no := false
	if err := h.World.SetSchedule(world.ScheduleSettings{Enabled: true, Airports: []string{"LKPR"}, Density: 3, MaxAircraft: 3, VFR: &no}); err != nil {
		t.Fatal(err)
	}
	// Up to 90 min: with no flight plan (CI has LKPR's data only) a
	// departure's SID is drawn from the runway's, OMNI among them, which
	// has no fixes; nightly race run 47639648224 drew it for both departures
	// of 45 min, the third (1h13m) flew VENO5A.
	var dep world.ControlView
	if !h.Until(90*time.Minute, func() bool {
		for _, v := range h.World.Snapshot().Aircraft {
			if v.Kind == "departure" && slices.Contains(v.Actions, "heading") && len(v.AirFixes) >= 2 {
				dep = v
				return true
			}
		}
		return false
	}) {
		t.Fatal("no departure handed over with two fixes of its SID ahead")
	}
	post := func(q string) error {
		_, err := h.World.Do(http.MethodPost, fmt.Sprintf("/api/control/%d/%s", dep.ID, q), nil)
		return err
	}
	if err := post("direct?fix=NOSUCH"); err == nil {
		t.Error("direct to a fix not on its route taken")
	}
	fix := dep.AirFixes[len(dep.AirFixes)-1]
	if err := post("direct?fix=" + strings.ToLower(fix.Ident)); err != nil {
		t.Fatalf("direct %s: %v", fix.Ident, err)
	}
	h.Advance(time.Second)
	if !h.Said(dep.Tail, "cleared direct to "+fix.Ident) {
		t.Errorf("direct %s not said", fix.Ident)
	}
	// Its route ahead goes straight there: the fix is its next point (the
	// first, or the second after where it is), or, where it turns more than
	// 15° at the fix, the start of the fly-by arc round it (EnrouteStart's
	// roundCorners: nightly race 46729217737 drew a 0.28 NM arc at BALTU),
	// short of the fix on the track from where it is to the fix.
	v, _ := h.Aircraft(dep.Tail)
	next := false
	toFix := calc.BearingDegrees(v.Position.Lat, v.Position.Lon, fix.Lat, fix.Lon)
	for i := 0; i < len(v.AirRoute) && i < 2; i++ {
		p := v.AirRoute[i]
		next = next || math.Abs(p.Lat-fix.Lat) < 1e-6 && math.Abs(p.Lon-fix.Lon) < 1e-6
		toP := calc.BearingDegrees(v.Position.Lat, v.Position.Lon, p.Lat, p.Lon)
		arc := calc.HaversineNM(p.Lat, p.Lon, fix.Lat, fix.Lon) < 1 &&
			calc.HaversineNM(v.Position.Lat, v.Position.Lon, p.Lat, p.Lon) < calc.HaversineNM(v.Position.Lat, v.Position.Lon, fix.Lat, fix.Lon) &&
			math.Abs(math.Mod(toP-toFix+540, 360)-180) < 2
		next = next || arc
	}
	if !next {
		t.Errorf("its route after direct %s: %v", fix.Ident, v.AirRoute)
	}
	h.Advance(20 * time.Second)
	v, _ = h.Aircraft(dep.Tail)
	was := v.Heading
	if err := post("heading?present=1"); err != nil {
		t.Fatalf("present heading: %v", err)
	}
	h.Advance(time.Second)
	if !h.Said(dep.Tail, "continue present heading") {
		t.Error("present heading not said")
	}
	h.Advance(90 * time.Second)
	v, _ = h.Aircraft(dep.Tail)
	if off := math.Abs(math.Mod(v.Heading-was+540, 360) - 180); off > 10 {
		t.Errorf("flying %.0f° 90 s after continue present heading at %.0f°", v.Heading, was)
	}
}
