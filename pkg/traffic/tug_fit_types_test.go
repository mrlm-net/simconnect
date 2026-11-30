package traffic

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"testing"

	"github.com/mrlm-net/simconnect/pkg/airport"
)

// The tugs' footprints are tugModelBox (tug_reach.go).

// tugNoCradle: tugs with no cradle or hook to judge: the MyCrew Tug is a
// plain car (its body over the nose wheel at TugAheadMeters).
var tugNoCradle = map[string]bool{"MyCrew Tug": true}

// tugKnownMisfit: picked tugs that miss the nose wheel, kept here until
// their numbers are set from a read source (the user's OK). The robots at
// TugAheadFor's +1.0 and +1.5 m stand with their whole model 3.1 m
// (8600MA) and 2.8 m (Spacer200) ahead of the wheel: the footprint
// (tugModelBox), and the live "head-on, but a gap to the nose" (#495,
// v0.160.10). The fix waits for a live side shot beside the nose wheel
// (the user, 2026-11-29: no number change before it).
var tugKnownMisfit = map[string]string{
	TugMediumTitle: "whole model ahead of the nose wheel (gap)",
	TugSmallTitle:  "whole model ahead of the nose wheel (gap)",
}

// tugAllTitles: every tug a request may ask for.
var tugAllTitles = []string{
	DefaultTugTitle, "FSDT_TPX_100_E", "FSDT_TPX_200", "FSDT_TPX_500_MTS",
	"FSDT_Pushback_Trepel_700", "FSDT_Pushback_Trepel_280", "FSDT_Pushback_TMX_150", "FSDT_Pushback_M1A",
	TugMediumTitle, TugSmallTitle, "MyCrew Tug",
}

// tugFitResult is one tug on one type through a push.
type tugFitResult struct {
	typ, title string
	// wheelOff: the hook (stick tugs: the model origin) or the cradle
	// (AheadMeters back from the origin along the tug's heading) from the
	// real nose wheel, worst over the push.
	wheelOff float64
	// wheelZ, wheelX: the nose wheel in the tug's frame at the push start.
	wheelZ, wheelX float64
	// inBox: the nose wheel inside the tug's footprint in every frame.
	inBox, haveBox bool
	// mainMargin: the main gear's distance behind the nose wheel less the
	// tug's furthest reach toward it, worst over the push (the gear taken
	// as a line across, its track not known).
	mainMargin float64
	// stickAhead: a stick tug's bar pivot ahead of the nose wheel, least
	// over the push.
	stickAhead float64
	stick      bool
	frames     int
}

// pushTypeTug pushes typ with tug title back 40 m and round a 90° corner
// (radius 25 m, turning by turn's sign) at PushbackSpeedKts, as the
// departure does: the tug on a copy of the aircraft's motion profile fitted
// to its real gear (fitTug), at TugAheadFor. The real nose wheel is g.NoseM
// ahead of the reference point the aircraft is placed by.
func pushTypeTug(t *testing.T, typ, title string, g gearGeom, turn, dt float64) tugFitResult {
	t.Helper()
	prof := MotionProfileFor(typ)
	prof.CruiseKts, prof.MinTurnKts = PushbackSpeedKts, 1
	gear := offset(lkpr, 0, -prof.RefAheadMeters)
	path, err := NewArcPath([]airport.LatLon{gear, offset(gear, 0, -40), offset(gear, turn, -40)}, prof, 25)
	if err != nil {
		t.Fatalf("%s: %v", typ, err)
	}
	m := NewPushbackMover(path, prof, 0)
	c := &stickClient{}
	inj := NewInjector(c)
	tug := NewSimObjectTug(c, inj, title, 9001, prof)
	if a, ok := TugAheadFor(title); ok {
		tug.AheadMeters = a
	}
	fitTug(tug, typ)
	if err := tug.Attach(m.Pose()); err != nil {
		t.Fatal(err)
	}
	tug.Handle(assignedMsg(9001, 55))
	inj.Handle(groundMsg(DefaultInjectRequestBase+1, 55, 1200, 3))
	box, haveBox := tugModelBox[title]
	r := tugFitResult{typ: typ, title: title, inBox: true, haveBox: haveBox, mainMargin: math.Inf(1), stickAhead: math.Inf(1), stick: tug.stick}
	wheelbase := g.NoseM + g.MainM
	frame := func(pose GroundPose) {
		p, ok := c.last[55]
		if !ok {
			t.Fatalf("%s/%s: tug not placed", typ, title)
		}
		o := airport.LatLon{Lat: p.Latitude, Lon: p.Longitude}
		h := p.Heading
		wheel := offsetHeading(pose.Position, pose.Heading, g.NoseM)
		at := o
		if !tug.stick {
			at = offsetHeading(o, h, tug.AheadMeters)
		}
		r.wheelOff = math.Max(r.wheelOff, localDist(at, wheel))
		z, x := alongHeading(o, h, wheel), alongHeading(o, h-90, wheel)
		if r.frames == 0 {
			r.wheelZ, r.wheelX = z, x
		}
		if haveBox {
			if z < box.zLo || z > box.zHi || x < box.xLo || x > box.xHi {
				r.inBox = false
			}
			for _, bz := range []float64{box.zLo, box.zHi} {
				for _, bx := range []float64{box.xLo, box.xHi} {
					q := offsetHeading(offsetHeading(o, h, bz), h-90, bx)
					back := -alongHeading(wheel, pose.Heading, q)
					r.mainMargin = math.Min(r.mainMargin, wheelbase-back)
				}
			}
		}
		if tug.stick {
			pivot := offsetHeading(tug.pose.Position, tug.pose.Heading, tug.rearAxle-tug.barLen)
			r.stickAhead = math.Min(r.stickAhead, alongHeading(wheel, pose.Heading, pivot))
		}
		r.frames++
	}
	pose := m.Pose()
	if err := tug.Update(pose, true, dt); err != nil {
		t.Fatal(err)
	}
	frame(pose)
	for i := 0; i < int(300/dt); i++ {
		pose = m.Step(dt)
		if err := tug.Update(pose, true, dt); err != nil {
			t.Fatal(err)
		}
		frame(pose)
		if pose.Arrived {
			break
		}
	}
	return r
}

// tugFitTypes: every type traffic flies (the schedule's fleets), every
// type the profiles know and every type with a tug of its own.
func tugFitTypes() []string {
	seen := map[string]bool{}
	for _, al := range DefaultScheduleConfig().Airlines {
		for typ := range al.Fleet {
			seen[typ] = true
		}
	}
	for _, typ := range KnownTypes() {
		seen[typ] = true
	}
	for typ := range tugForType {
		seen[typ] = true
	}
	out := make([]string, 0, len(seen))
	for typ := range seen {
		out = append(out, typ)
	}
	sort.Strings(out)
	return out
}

// verdict is a result's misses, "" for none.
func (r tugFitResult) verdict(span float64) string {
	var miss []string
	if TugIsRobot(r.title) && (span <= 0 || span > TugSmallMaxSpanM) {
		miss = append(miss, "robot over 16 m")
	}
	if r.wheelOff > 0.05 {
		miss = append(miss, fmt.Sprintf("%.2f m off the wheel", r.wheelOff))
	}
	if r.haveBox && !tugNoCradle[r.title] && !r.inBox {
		miss = append(miss, "wheel outside the tug")
	}
	if r.haveBox && r.mainMargin <= 0 {
		miss = append(miss, fmt.Sprintf("%.2f m past the main gear", -r.mainMargin))
	}
	if r.stick && r.stickAhead <= 0 {
		miss = append(miss, "bar pivot behind the nose wheel")
	}
	return strings.Join(miss, "; ")
}

func (r tugFitResult) row(span float64, note string) string {
	main, stick := "-", "-"
	if r.haveBox {
		main = fmt.Sprintf("%.2f", r.mainMargin)
	}
	if r.stick {
		stick = fmt.Sprintf("%.2f", r.stickAhead)
	}
	v := r.verdict(span)
	if v == "" {
		v = "OK"
	} else {
		v = "MISS: " + v
	}
	return fmt.Sprintf("%-5s %-26s off %.3f  wheel z %6.2f x %5.2f  main %6s  pivot %6s  %s%s", r.typ, r.title, r.wheelOff, r.wheelZ, r.wheelX, main, stick, v, note)
}

// TestTugFitsEveryType (#495): for every type traffic flies, the tug it is
// given sits on its real nose wheel (tugGearFor: FSLTL [CONTACT_POINTS]) at the
// push start and through a push round a corner both ways: a stick tug's
// hook on the wheel and its bar pivot ahead of it; a one-piece tug's
// cradle on the wheel, the wheel inside its footprint and the footprint
// short of the main gear; no robot over TugSmallMaxSpanM. Types without
// gear geometry are listed, not judged. Every other tug a request may ask
// for is pushed too and logged (go test -v), not judged.
func TestTugFitsEveryType(t *testing.T) {
	const dt = 1.0 / 30
	var noGear []string
	knownSeen := map[string]bool{}
	for _, typ := range tugFitTypes() {
		span := ProfileFor(typ).WingspanM
		picked := TugTitleForModel("", typ, span)
		for _, robot := range []string{TugMediumTitle, TugSmallTitle, "MyCrew Tug"} {
			if got := TugTitleForModel(robot, typ, span); span > TugSmallMaxSpanM && TugIsRobot(got) {
				t.Errorf("%s (span %.1f m): asked %s, got robot %s", typ, span, robot, got)
			}
		}
		if TugIsRobot(picked) && span > TugSmallMaxSpanM {
			t.Errorf("%s (span %.1f m): picked robot %s", typ, span, picked)
		}
		g, ok := tugGearFor(typ)
		if !ok {
			noGear = append(noGear, fmt.Sprintf("%s (%s)", typ, picked))
			continue
		}
		for _, turn := range []float64{-50, 50} {
			r := pushTypeTug(t, typ, picked, g, turn, dt)
			if r.frames < 100 {
				t.Fatalf("%s/%s: pushed for only %d frames", typ, picked, r.frames)
			}
			v := r.verdict(span)
			if why, known := tugKnownMisfit[picked]; known {
				if v != "" {
					knownSeen[picked] = true
				}
				if turn > 0 {
					t.Logf("%s  [known misfit: %s]", r.row(span, ""), why)
				}
				continue
			}
			if v != "" {
				t.Errorf("%s/%s turn %+.0f: %s", typ, picked, turn, v)
			}
			if turn > 0 {
				t.Log(r.row(span, ""))
			}
		}
	}
	for title := range tugKnownMisfit {
		if !knownSeen[title] && tugPickedAnywhere(title) {
			t.Errorf("%s: listed as a known misfit but fits every type: take it off tugKnownMisfit", title)
		}
	}
	t.Logf("no gear geometry (not judged): %s", strings.Join(noGear, ", "))
}

// tugPickedAnywhere reports that title is the automatic pick for some type
// with gear geometry.
func tugPickedAnywhere(title string) bool {
	for _, typ := range tugFitTypes() {
		if _, ok := tugGearFor(typ); ok && TugTitleForModel("", typ, ProfileFor(typ).WingspanM) == title {
			return true
		}
	}
	return false
}

// TestTugAlternativesFitEveryType pushes every tug a request may ask for
// (SpawnRequest.TugTitle) on every type with gear geometry, as
// TugTitleForModel gives it (a robot on a big aircraft and a tug reaching
// past the main gear swapped for the pick), through the same push turning
// both ways: none reaches past the main gear or is a robot over 16 m. The
// rest is logged (go test -v): the known misfits miss the wheel.
func TestTugAlternativesFitEveryType(t *testing.T) {
	const dt = 1.0 / 15
	for _, typ := range tugFitTypes() {
		g, ok := tugGearFor(typ)
		if !ok {
			continue
		}
		span := ProfileFor(typ).WingspanM
		for _, asked := range tugAllTitles {
			title := TugTitleForModel(asked, typ, span)
			for _, turn := range []float64{-50, 50} {
				r := pushTypeTug(t, typ, title, g, turn, dt)
				if TugIsRobot(title) && span > TugSmallMaxSpanM {
					t.Errorf("%s: asked %s, robot %s on %.1f m", typ, asked, title, span)
				}
				if r.haveBox && r.mainMargin <= 0 {
					t.Errorf("%s: asked %s, %s turning %+.0f reaches %.2f m past the main gear", typ, asked, title, turn, -r.mainMargin)
				}
			}
		}
	}
}

// The tug asked for is kept where it fits and swapped for the type's own
// pick where it reaches past the main gear (light aircraft); the aliased
// types (B38M, B39M, E175, E195, CRJ9) take their sibling's gear for the
// tug, the ground mover none.
func TestTugAskedSwapAndGearAlias(t *testing.T) {
	for _, c := range []struct{ asked, model, want string }{
		{"FSDT_TPX_200", "FSLTL_B738_RYR", "FSDT_TPX_200"},
		{"FSDT_TPX_500_MTS", "FSLTL_A332F_MAS", "FSDT_TPX_500_MTS"},
		{DefaultTugTitle, "FSLTL_FAIB_A320_SmartWings", DefaultTugTitle},
		{"FSDT_Pushback_Trepel_700", "C172", "FSDT_Pushback_Trepel_700"},
		{"FSDT_TPX_500_MTS", "LJ25", TugMediumTitle},
		{"FSDT_TPX_500_MTS", "SF34", TugLowTitle},
		{"FSDT_TPX_200", "B350", TugLowTitle},
		{DefaultTugTitle, "C172", TugMediumTitle},
		{"MyCrew Tug", "C172", TugMediumTitle},
	} {
		if got := TugTitleForModel(c.asked, c.model, ProfileFor(c.model).WingspanM); got != c.want {
			t.Errorf("TugTitleForModel(%q, %q) = %s, want %s", c.asked, c.model, got, c.want)
		}
	}
	for alias, sib := range tugGearAlias {
		for _, model := range []string{alias, "FSLTL_" + alias + "_XXX"} {
			g, ok := tugGearFor(model)
			if !ok || g != gearGeometry[sib] {
				t.Errorf("tugGearFor(%s) = %v %v, want %s's %v", model, g, ok, sib, gearGeometry[sib])
			}
			if _, ok := gearFor(model); ok {
				t.Errorf("gearFor(%s) found gear: the alias is for the tug only", model)
			}
		}
	}
	for _, typ := range []string{"CRJ1", "CRJ2", "CRJX", "E295"} {
		if _, ok := tugGearFor(typ); ok {
			t.Errorf("tugGearFor(%s) found gear: not an aliased type", typ)
		}
	}
}
