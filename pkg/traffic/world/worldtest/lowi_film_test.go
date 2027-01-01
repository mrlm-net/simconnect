package worldtest

import (
	"fmt"
	"maps"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/nav"
	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

// The LOWI film (STREAMDECK's plan): a player C172 from stand N11 on the
// north apron flies a right-hand circuit on the grass 26R at 2500 ft at most,
// never on 08/26, beside at most three airliners of Austrian and
// Lufthansa on 26 only: one parked at a gate throughout, one departing
// while the player taxis, one landing while it holds short. None within
// 2 NM of the player on its final.
var lowiTitles = []string{
	"FSLTL_FAIB_A320_AUA-Austrian", "FSLTL_FAIB_A319_AUA-Austrian",
	"FSLTL A320 DLH Lufthansa", "FSLTL A319 DLH Lufthansa", "FSLTL A20N DLH Lufthansa",
}

func hasLOWI(t *testing.T) string {
	t.Helper()
	d := dataDir(t)
	if _, err := os.Stat(filepath.Join(d, "LOWI", "layout.json")); err != nil {
		t.Skip("no LOWI data")
	}
	return d
}

// TestLOWIFilm: arrivals by a STAR and its approach ("star") or straight
// in from 12 NM ("final"), each on a few seeds (WORLDTEST_SEED pins one).
func TestLOWIFilm(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the World")
	}
	seeds := []uint64{1, 2, 3}
	if os.Getenv("WORLDTEST_SEED") != "" {
		seeds = []uint64{0}
	}
	for _, mode := range []string{"final"} {
		for _, s := range seeds {
			t.Run(fmt.Sprintf("%s/seed%d", mode, s), func(t *testing.T) { lowiRun(t, hasLOWI(t), mode, s) })
		}
	}
}

func lowiRun(t *testing.T, data, mode string, seed uint64) {
	const me, meModel = "OKDBS", "Cessna 172"
	const parkTail, depTail, arrTail = "DLH4CL", "AUA907", "DLH2EH"
	const parkTitle, depTitle, arrTitle = "FSLTL A319 DLH Lufthansa", "FSLTL_FAIB_A320_AUA-Austrian", "FSLTL A20N DLH Lufthansa"
	tails := []string{parkTail, depTail, arrTail}
	log := &lockedBuf{}
	o := Options{DataDir: data, ICAO: "LOWI", Manual: true, FrameRate: 10, Seed: seed, AircraftTitles: slices.Clone(lowiTitles)}
	o.World.Output = log
	h, err := Start(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	defer func() {
		if dir := os.Getenv("SIMCONNECT_DATA"); dir != "" && t.Failed() {
			_ = os.WriteFile(filepath.Join(os.TempDir(), fmt.Sprintf("lowi-%s-%d.log", mode, h.Seed)), []byte(log.String()), 0o644)
		}
	}()
	l := h.Layout
	g, err := airport.BuildGraph(l)
	if err != nil {
		t.Fatal(err)
	}
	main26, e26, ok := l.RunwayEnd("26")
	if !ok {
		t.Fatal("no runway 26")
	}
	grass, e26R, ok := l.RunwayEnd("26R")
	if !ok {
		t.Fatal("no runway 26R")
	}
	mainIdx, grassIdx := -1, -1
	for i, r := range l.Runways {
		if r.Primary.Name == main26.Primary.Name && r.Secondary.Name == main26.Secondary.Name {
			mainIdx = i
		}
		if r.Primary.Name == grass.Primary.Name && r.Secondary.Name == grass.Secondary.Name {
			grassIdx = i
		}
	}
	gndFt := l.Altitude / 0.3048
	T26 := e26.LandingThreshold()
	H := e26R.Heading
	T := e26R.LandingThreshold()
	// at: along 26R from its threshold, and right of it (north).
	at := func(along, right float64) airport.LatLon {
		la, lo := calc.DisplaceByHeading(T.Lat, T.Lon, H, along)
		la, lo = calc.DisplaceByHeading(la, lo, H+90, right)
		return airport.LatLon{Lat: la, Lon: lo}
	}
	off26 := func(p airport.LatLon) (along, left float64) {
		b := calc.BearingDegrees(T26.Lat, T26.Lon, p.Lat, p.Lon)
		d := calc.HaversineMeters(T26.Lat, T26.Lon, p.Lat, p.Lon)
		return d * math.Cos((b-e26.Heading)*math.Pi/180), d * math.Sin((e26.Heading-b)*math.Pi/180)
	}
	t.Logf("26 threshold %.5f %.5f hdg %.1f len %.0f; 26R threshold %.5f %.5f hdg %.1f len %.0f; 26R is %.0f m right of 26 at its threshold",
		T26.Lat, T26.Lon, e26.Heading, main26.Length, T.Lat, T.Lon, H, grass.Length, -func() float64 { _, lf := off26(T); return lf }())
	stand := func(label string) int {
		for i, p := range l.Parking {
			if p.Label() == label {
				return i
			}
		}
		t.Fatalf("no stand %s", label)
		return -1
	}
	n11 := stand("N11")
	sp := l.Parking[n11]
	// Two gates on the south apron, apart (LOWI's gates are labelled by
	// number only: "2", "8"; the GA stands "9"–"14" by the same numbers).
	gate := func(label string) int {
		for i, p := range l.Parking {
			if p.Label() == label && p.Radius >= 20 {
				return i
			}
		}
		t.Fatalf("no gate %s", label)
		return -1
	}
	parkStand, depStand := gate("2"), gate("8")
	t.Logf("player stand N11, parked %s on %s, departure %s on %s", parkTail, l.Parking[parkStand].Label(), depTail, l.Parking[depStand].Label())

	// The player's taxi out: the graph's, else straight to a hold north of
	// the 26R threshold.
	hold := at(25, 45)
	var taxiOut []airport.LatLon
	if r, err := g.RouteToRunway(n11, "26R", airport.RouteOptions{}); err == nil && len(r.Points) > 1 {
		taxiOut = r.Points
		hold = r.Points[len(r.Points)-1]
		t.Logf("player taxi out %v %.0f m", r.Taxiways, r.Length)
	} else {
		taxiOut = []airport.LatLon{sp.Position, at(-0, 60), hold}
		t.Logf("player taxi out: no graph route to 26R (%v): straight, %.0f m", err, calc.HaversineMeters(sp.Position.Lat, sp.Position.Lon, hold.Lat, hold.Lon))
	}

	wx := nav.StaticWeather(260, 6, 9999, 8, 0, 1018)
	h.World.SetWeather(&wx)
	if _, err := h.World.Do(http.MethodPost, "/api/runway-use", map[string]string{"icao": "LOWI", "runway": "26"}); err != nil {
		t.Fatalf("runway-use 26: %v", err)
	}
	h.SetUser(func(u *Object) {
		u.Title, u.ATCID = "Cessna 172", me
		u.Lat, u.Lon, u.Heading, u.AltFt, u.OnGround, u.GroundKts, u.VSFpm = sp.Position.Lat, sp.Position.Lon, sp.Heading, gndFt, true, 0, 0
		u.EnginesRunning = true
	})
	h.Advance(2 * time.Second)
	jumps0 := len(h.Sim.Jumps())
	start := h.Clock.Now()
	ts := func() string { return fmt.Sprintf("T+%s", h.Clock.Now().Sub(start).Truncate(time.Second)) }
	var timeline []string
	mark := func(f string, a ...any) {
		s := ts() + " " + fmt.Sprintf(f, a...)
		timeline = append(timeline, s)
	}
	clear := func(ph world.PlayerPhase) {
		if _, err := h.World.Do(http.MethodPost, "/api/player", world.PlayerClearance{ICAO: "LOWI", Runway: "26R", Phase: ph, Callsign: me, Model: meModel, Stand: "N11"}); err != nil {
			t.Errorf("POST /api/player %s: %v", ph, err)
		}
		mark("player %s 26R", ph)
	}
	spawn := func(r world.SpawnRequest) {
		t.Helper()
		r.ICAO = "LOWI"
		b, err := h.World.Do(http.MethodPost, "/api/control", r)
		if err != nil {
			t.Fatalf("spawn %s %s: %v", r.Kind, r.Tail, err)
		}
		mark("spawned %s %s %s: %.100s", r.Kind, r.Tail, r.Model, b)
	}
	spawn(world.SpawnRequest{Kind: "departure", Tail: parkTail, Model: parkTitle, Stand: parkStand, Runway: "26", PushInMin: 120, Procedure: true})
	spawn(world.SpawnRequest{Kind: "departure", Tail: depTail, Model: depTitle, Stand: depStand, Runway: "26", PushInMin: 2, Procedure: true})
	arr := world.SpawnRequest{Kind: "arrival", Tail: arrTail, Model: arrTitle, Stand: gate("5"), Runway: "26", InjectApproach: true}
	if mode == "star" {
		arr.Procedure = true
	} else {
		arr.SpawnNm = 12
	}
	arrSpawned := false

	const (
		pParked = iota
		pTaxiOut
		pHolding
		pRoll
		pCircuit
		pFinal
		pRunway
		pTaxiIn
		pIn
	)
	phase := pParked
	var f *tfFollower
	setUser := func() {
		h.SetUser(func(u *Object) {
			u.Lat, u.Lon, u.Heading, u.AltFt, u.OnGround, u.GroundKts, u.VSFpm = f.pos.Lat, f.pos.Lon, f.hdg, f.alt, f.gnd, f.kts, f.vs
		})
	}
	gw := func(p airport.LatLon, kts float64) tfWP { return tfWP{p: p, alt: gndFt, kts: kts, gnd: true} }
	// The circuit as STREAMDECK flies it (2026-12-31, metres along 26R
	// from its threshold / right of it, north): roll from 12/0, straight
	// out to 2500/0, right to 2500/900, back via 1350/900, 450/400,
	// -3000/400, -4000/900 to -4800/900, right onto the final at -4800/0
	// (about 2.5 NM), 60 kt over the threshold; at most 2500 ft, 80-90 kt.
	// Then stop on the grass and back to N11.
	const cAlt = 2500.0
	// The final: a 4 degree path at 61 kt aimed 25 m before the 26R
	// threshold, met level at cAlt, touchdown about 60 m past it.
	tan4 := math.Tan(4 * math.Pi / 180)
	gsM := (cAlt - gndFt) * 0.3048 / tan4
	circuit := func(p0 airport.LatLon) []tfWP {
		ws := []tfWP{gw(p0, 5), gw(at(12, 0), 10), gw(at(180, 0), 50), {p: at(400, 0), alt: gndFt + 100, kts: 65},
			{p: at(2500, 0), alt: cAlt - 150, kts: 80},
			{p: at(2500, 900), alt: cAlt, kts: 85},
			{p: at(1350, 900), alt: cAlt, kts: 90},
			{p: at(450, 400), alt: cAlt, kts: 90},
			{p: at(-3000, 400), alt: cAlt, kts: 90},
			{p: at(-4000, 900), alt: cAlt, kts: 85},
			{p: at(-4800, 900), alt: cAlt, kts: 80},
			{p: at(-4800, 0), alt: cAlt, kts: 70},
			{p: at(-25-gsM, 0), alt: cAlt, kts: 61},
			{p: at(-25-gsM/2, 0), alt: gndFt + gsM/2*tan4/0.3048, kts: 61},
			{p: at(60, 0), alt: gndFt, kts: 58, gnd: true},
			gw(at(200, 0), 8), gw(at(240, 15), 6)}
		ws = append(ws, gw(at(200, 50), 10))
		for k := len(taxiOut) - 2; k >= 0; k-- {
			ws = append(ws, gw(taxiOut[k], 10))
		}
		ws[len(ws)-1] = gw(sp.Position, 0)
		return ws
	}
	finalFrom := at(-4800, 0)

	type pathPt struct {
		el            time.Duration
		along, left   float64
		altFt, kts    float64
		state, onGrnd string
	}
	paths := map[string][]pathPt{}
	pathNext := map[string]time.Time{}
	var bad, onGrass, playerOnMain, nearFinal, models []string
	minFinal, minAll := math.Inf(1), math.Inf(1)
	minFinalWho, minAllWho := "", ""
	var arrLanded, arrParked, depAirborne, depGone, parkMoved bool
	var arrLandAt, depOffAt, playerTOAt, playerTDAt, playerInAt, playerFinalAt time.Duration
	var arrRunway, depRunway, arrProc, depProc string
	var parkPos airport.LatLon
	parkSeen := false
	seenTitle := map[string]bool{}
	ids := map[string]bool{}
	states := map[string][]string{}

	finished := h.Until(90*time.Minute, func() bool {
		now := h.Clock.Now()
		el := now.Sub(start)
		snap := h.World.Snapshot()
		for _, v := range snap.Aircraft {
			if !slices.Contains(tails, v.Tail) {
				bad = append(bad, fmt.Sprintf("%s other aircraft %s %s", ts(), v.Tail, v.Kind))
				continue
			}
			if s := states[v.Tail]; len(s) == 0 || !strings.HasSuffix(s[len(s)-1], " "+v.State) {
				states[v.Tail] = append(s, ts()+" "+v.State)
			}
			switch v.Tail {
			case arrTail:
				arrRunway, arrProc = v.Runway, v.Procedure
				if noStarLanded(v) && !arrLanded {
					arrLanded, arrLandAt = true, el
					mark("%s landed on %s, player phase %d", arrTail, v.Runway, phase)
				}
				if v.State == "parked" && !arrParked {
					arrParked = true
					mark("%s parked on %s", arrTail, v.Stand)
				}
			case depTail:
				depRunway, depProc = v.Runway, v.Procedure
				if !v.OnGround && v.ObjectID != 0 && !depAirborne {
					depAirborne, depOffAt = true, el
					mark("%s airborne off %s", depTail, v.Runway)
				}
				if depAirborne && v.Done && !depGone {
					depGone = true
					mark("%s done", depTail)
				}
			}
		}
		// The arrival is posted with the departure (12 NM out) and lands
		// first, while the player holds: one landing while the player is in
		// the circuit at 2500 ft crossed its downwind and base (conflict
		// watch, 0.7 NM 1046 ft), at any timing that gave a film shot.
		if !arrSpawned {
			if _, ok := h.Aircraft(depTail); ok {
				arrSpawned = true
				spawn(arr)
			}
		}
		if depAirborne && !depGone {
			if _, ok := h.Aircraft(depTail); !ok {
				depGone = true
				mark("%s gone", depTail)
			}
		}
		var up airport.LatLon
		var upAlt float64
		for _, ob := range h.Sim.Objects() {
			if ob.ID == UserObjectID {
				up, upAlt = airport.LatLon{Lat: ob.Lat, Lon: ob.Lon}, ob.AltFt
			}
		}
		for _, ob := range h.Sim.Objects() {
			if ob.ID == UserObjectID || ob.Vehicle {
				continue
			}
			p := airport.LatLon{Lat: ob.Lat, Lon: ob.Lon}
			if !seenTitle[ob.Title] {
				seenTitle[ob.Title] = true
				if !slices.Contains(lowiTitles, ob.Title) {
					models = append(models, fmt.Sprintf("%s %s title %q", ts(), ob.ATCID, ob.Title))
				}
			}
			if i := g.RunwayAt(p, 0); i == grassIdx && ob.AltFt-gndFt < 200 {
				onGrass = append(onGrass, fmt.Sprintf("%s %s on 26R %.0f ft", ts(), ob.ATCID, ob.AltFt-gndFt))
			}
			ids[ob.ATCID+" | "+ob.Title] = true
			if ob.ATCID == parkTail && !parkSeen {
				parkPos, parkSeen = p, true
			}
			if ob.ATCID == parkTail && calc.HaversineMeters(p.Lat, p.Lon, parkPos.Lat, parkPos.Lon) > 5 && !parkMoved {
				parkMoved = true
				mark("%s left its stand", parkTail)
			}
			if !now.Before(pathNext[ob.ATCID]) && (ob.ATCID == arrTail || ob.ATCID == depTail) {
				step := 10 * time.Second
				if ob.OnGround {
					step = 30 * time.Second
				}
				pathNext[ob.ATCID] = now.Add(step)
				st := ""
				if v, ok := h.Aircraft(ob.ATCID); ok {
					st = v.State
				}
				if ps := paths[ob.ATCID]; st == "parked" && len(ps) > 0 && ps[len(ps)-1].state == "parked" {
					continue
				}
				a, lf := off26(p)
				paths[ob.ATCID] = append(paths[ob.ATCID], pathPt{el, a, lf, ob.AltFt, ob.GroundKts, st, map[bool]string{true: "gnd", false: "air"}[ob.OnGround]})
			}
			// Flying, or moving on 08/26: a parked or taxiing airliner on
			// the south apron is always within 2 NM of the field.
			if live := !ob.OnGround || ob.GroundKts > 30 && g.RunwayAt(p, 0) == mainIdx; live && phase >= pCircuit && phase <= pRunway {
				d := calc.HaversineNM(up.Lat, up.Lon, p.Lat, p.Lon)
				if d < minAll {
					minAll, minAllWho = d, fmt.Sprintf("%s %s %.0f ft (player %.0f ft, phase %d)", ts(), ob.ATCID, ob.AltFt, upAlt, phase)
				}
				if phase == pFinal || phase == pRunway && f != nil && !f.gnd {
					if d < minFinal {
						minFinal, minFinalWho = d, fmt.Sprintf("%s %s %.0f ft", ts(), ob.ATCID, ob.AltFt)
					}
					if d < 2 {
						nearFinal = append(nearFinal, fmt.Sprintf("%s %s %.2f NM, %.0f ft, %s", ts(), ob.ATCID, d, ob.AltFt, map[bool]string{true: "gnd", false: "air"}[ob.OnGround]))
					}
				}
			}
		}
		if f != nil && g.RunwayAt(f.pos, 0) == mainIdx && (f.gnd || f.alt-gndFt < 100) {
			playerOnMain = append(playerOnMain, fmt.Sprintf("%s player on 08/26 (phase %d)", ts(), phase))
		}

		switch phase {
		case pParked:
			// The player taxis as the departure does.
			if v, ok := h.Aircraft(depTail); ok && v.State == "taxiing" || el > 10*time.Minute {
				ws := []tfWP{}
				for _, p := range taxiOut {
					ws = append(ws, gw(p, 10))
				}
				ws[0].p = sp.Position
				ws[len(ws)-1].kts = 0
				f = &tfFollower{w: ws, pos: sp.Position, hdg: sp.Heading, alt: gndFt, gnd: true}
				clear(world.PlayerTaxi)
				mark("player taxis (departure %s)", func() string { v, _ := h.Aircraft(depTail); return v.State }())
				phase = pTaxiOut
			}
		case pTaxiOut:
			f.step(0.1)
			setUser()
			if f.done {
				clear(world.PlayerHoldingShort)
				phase = pHolding
			}
		case pHolding:
			// Out a minute after the departure is airborne (run-up); the
			// arrival lands while the player is in the circuit.
			if arrLanded && depAirborne && el-depOffAt > time.Minute {
				clear(world.PlayerLineUp)
				p0 := at(15, 0)
				ws := circuit(p0)
				ws = append([]tfWP{gw(hold, 5), gw(at(15, 10), 4)}, ws...)
				f = &tfFollower{w: ws, pos: hold, hdg: f.hdg, alt: gndFt, gnd: true}
				clear(world.PlayerTakeoff)
				phase = pRoll
			}
		case pRoll, pCircuit, pFinal, pRunway, pTaxiIn:
			f.step(0.1)
			setUser()
			switch phase {
			case pRoll:
				if !f.gnd {
					playerTOAt = el
					mark("player airborne off 26R")
					phase = pCircuit
				}
			case pCircuit:
				if f.alt-gndFt > 300 && f.i > 2 {
					// past the climb-out: the runway is free again
				}
				if calc.HaversineMeters(f.pos.Lat, f.pos.Lon, finalFrom.Lat, finalFrom.Lon) < 150 {
					clear(world.PlayerLanding)
					playerFinalAt = el
					mark("player on final 26R, %.0f ft", f.alt)
					phase = pFinal
				}
			case pFinal:
				if f.gnd {
					playerTDAt = el
					mark("player touchdown 26R")
					phase = pRunway
				}
			case pRunway:
				if f.kts < 12 {
					clear(world.PlayerVacated)
					phase = pTaxiIn
				}
			case pTaxiIn:
				if f.done {
					playerInAt = el
					mark("player parked on N11")
					phase = pIn
				}
			}
		}
		return phase == pIn && arrParked && depGone || el > 80*time.Minute
	})

	t.Logf("seed %d mode %s: arrival %s on %s by %q, departure %s off %s by %q", h.Seed, mode, arrTail, arrRunway, arrProc, depTail, depRunway, depProc)
	for _, tl := range tails {
		t.Logf("%s states: %v", tl, states[tl])
	}
	for _, tl := range []string{arrTail, depTail} {
		var rows []string
		for _, p := range paths[tl] {
			rows = append(rows, fmt.Sprintf("  %7s %6.1f NM along 26 (east +), %5.2f NM left, %5.0f ft (%4.0f above field) %3.0f kt %s %s", p.el.Truncate(time.Second), -p.along/1852, p.left/1852, p.altFt, p.altFt-gndFt, p.kts, p.onGrnd, p.state))
		}
		t.Logf("%s path (every 10 s airborne):\n%s", tl, strings.Join(rows, "\n"))
	}
	t.Logf("objects seen: %v", slices.Sorted(maps.Keys(ids)))
	t.Logf("timeline:\n%s", strings.Join(timeline, "\n"))
	t.Logf("times: arrival landed %v, departure airborne %v, player take-off %v, touchdown %v, in %v; nearest to the player airborne %.2f NM (%s), on its final %.2f NM (%s)",
		arrLandAt.Truncate(time.Second), depOffAt.Truncate(time.Second), playerTOAt.Truncate(time.Second), playerTDAt.Truncate(time.Second), playerInAt.Truncate(time.Second), minAll, minAllWho, minFinal, minFinalWho)

	check := func(name string, v []string) {
		if len(v) == 0 {
			return
		}
		n := len(v)
		if n > 12 {
			v = append(v[:8], v[n-4:]...)
		}
		t.Errorf("FAIL %s (%d):\n%s", name, n, strings.Join(v, "\n"))
	}
	t.Logf("player final at %v: arrival landed %v before it", playerFinalAt.Truncate(time.Second), (playerFinalAt - arrLandAt).Truncate(time.Second))
	if !finished {
		t.Errorf("not finished: player phase %d, arrival parked %v, departure gone %v", phase, arrParked, depGone)
	}
	if arrRunway != "26" || depRunway != "26" {
		t.Errorf("runways: arrival %q departure %q, want 26", arrRunway, depRunway)
	}
	if !arrLanded || playerTOAt > 0 && arrLandAt > playerTOAt {
		t.Errorf("arrival landed %v at %v, player off at %v (want before)", arrLanded, arrLandAt, playerTOAt)
	}
	if minAll < 1.5 {
		t.Errorf("an airliner came %.2f NM from the player in the air (%s), want 1.5", minAll, minAllWho)
	}
	if parkMoved {
		t.Errorf("%s left its stand", parkTail)
	}
	check("only our three", bad)
	check("models asked", models)
	check("no airliner on 26R", onGrass)
	check("player never on 08/26", playerOnMain)
	check("nobody within 2 NM of the player on its final", nearFinal)
	// Terrain (no elevation model offline): an arrival holds a sane height,
	// from 15 NM to 2 NM from the threshold at least 250 ft above the field
	// per NM; within 10 NM and below 8000 ft (the ridges either side are
	// about 7500-8500 ft) only in the Inn valley east of the field, within
	// 1.5 NM of the extended 26 centreline.
	var low []string
	for _, p := range paths[arrTail] {
		d := math.Hypot(p.along, p.left) / 1852
		if p.onGrnd == "air" && d > 2 && d < 15 {
			if p.altFt-gndFt < 250*d {
				low = append(low, fmt.Sprintf("%v %.1f NM out %.0f ft above the field", p.el.Truncate(time.Second), d, p.altFt-gndFt))
			}
			if d < 10 && p.altFt < 8000 && (p.along > 0 || math.Abs(p.left/1852) > 1.5) {
				low = append(low, fmt.Sprintf("%v %.1f NM out at %.0f ft, %.1f NM along, %.2f NM off the centreline", p.el.Truncate(time.Second), d, p.altFt, -p.along/1852, p.left/1852))
			}
		}
	}
	check("arrival height and track over the valley", low)
	var cw []string
	for _, tl := range append(slices.Clone(tails), me) {
		cw = append(cw, conflictLines(log.String(), tl)...)
	}
	check("no conflict watch", cw)
	var js []string
	for _, j := range h.Sim.Jumps()[jumps0:] {
		js = append(js, fmt.Sprintf("%+v", j))
	}
	check("no frame jumps", js)
}

// TestLOWIProceduresFitRunway: LOWI's STARs have no runway transitions,
// so each "serves" both runways in the data. For 26 an arrival is to fly
// a STAR ending where an approach to 26 begins (RTT: BREN3A, ELME1A,
// NANI2A, SBG3A, TULS3A), not one ending at ELMEM, where only the
// approaches to 08 begin (BREN4B, MADE1B, RTT1B, XEBI1B: a 30-minute
// detour round the valley, across the 26 departures' climb). The SIDs
// have runway transitions: off 26 MOGT1R, MOGT1X, MOGT3H, RTT1R, RTT3X,
// never the 08 ones (the "J" SIDs, RTT2Q).
func TestLOWIProceduresFitRunway(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the World")
	}
	data := hasLOWI(t)
	h, err := Start(Options{DataDir: data, ICAO: "LOWI", Manual: true, FrameRate: 10, Seed: 7, AircraftTitles: slices.Clone(lowiTitles)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	h.Advance(2 * time.Second)
	gates := []int{}
	for i, p := range h.Layout.Parking {
		if p.Radius >= 20 {
			gates = append(gates, i)
		}
	}
	for k := range min(5, len(gates)) {
		r := world.SpawnRequest{Kind: "departure", ICAO: "LOWI", Tail: fmt.Sprintf("AUA%d", 100+k), Model: lowiTitles[k%len(lowiTitles)], Stand: gates[k], Runway: "26", PushInMin: 90, Procedure: true}
		if _, err := h.World.Do(http.MethodPost, "/api/control", r); err != nil {
			t.Fatalf("departure %d: %v", k, err)
		}
	}
	// One at a time: a spawn point still in use is refused (422), tried
	// again later.
	for k, n := 0, 0; n < 6 && k < 40; k++ {
		r := world.SpawnRequest{Kind: "arrival", ICAO: "LOWI", Tail: fmt.Sprintf("DLH%d", 100+k), Model: lowiTitles[k%len(lowiTitles)], Stand: -1, Runway: "26", InjectApproach: true, Procedure: true}
		_, err := h.World.Do(http.MethodPost, "/api/control", r)
		if err != nil && !strings.Contains(err.Error(), "422") {
			t.Fatalf("arrival %d: %v", k, err)
		}
		if err == nil {
			n++
		}
		h.Advance(30 * time.Second)
	}
	h.Advance(5 * time.Second)
	stars := []string{"BREN3A", "ELME1A", "NANI2A", "SBG3A", "TULS3A"}
	sids := []string{"MOGT1R", "MOGT1X", "MOGT3H", "RTT1R", "RTT3X"}
	var got []string
	for _, v := range h.World.Snapshot().Aircraft {
		name, _, _ := strings.Cut(v.Procedure, " ")
		got = append(got, v.Tail+" "+v.Procedure)
		switch v.Kind {
		case "arrival":
			if !slices.Contains(stars, name) {
				t.Errorf("%s to 26 by %q: a STAR to 08's approaches", v.Tail, v.Procedure)
			}
		case "departure":
			if !slices.Contains(sids, name) {
				t.Errorf("%s off 26 by %q: a SID off 08", v.Tail, v.Procedure)
			}
		}
	}
	slices.Sort(got)
	t.Logf("procedures: %v", got)
}
