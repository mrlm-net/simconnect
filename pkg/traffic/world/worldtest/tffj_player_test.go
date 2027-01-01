package worldtest

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/nav"
	"github.com/mrlm-net/simconnect/pkg/traffic"
	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

// A scripted user aircraft: waypoints followed at a speed, accelerating
// and braking smoothly, heading toward a point ahead on the path.
type tfWP struct {
	p        airport.LatLon
	alt, kts float64
	gnd      bool
}

type tfFollower struct {
	w    []tfWP
	i    int
	d    float64 // meters into segment i
	kts  float64
	done bool
	alt  float64
	gnd  bool
	pos  airport.LatLon
	hdg  float64
	vs   float64
}

func tfSegLen(a, b tfWP) float64 { return calc.HaversineMeters(a.p.Lat, a.p.Lon, b.p.Lat, b.p.Lon) }

func (f *tfFollower) pointAhead(m float64) airport.LatLon {
	i, d := f.i, f.d+m
	for i < len(f.w)-1 {
		l := tfSegLen(f.w[i], f.w[i+1])
		if d <= l || i == len(f.w)-2 {
			if l <= 0 {
				return f.w[i+1].p
			}
			fr := math.Min(1, d/l)
			return airport.LatLon{Lat: f.w[i].p.Lat + fr*(f.w[i+1].p.Lat-f.w[i].p.Lat), Lon: f.w[i].p.Lon + fr*(f.w[i+1].p.Lon-f.w[i].p.Lon)}
		}
		d -= l
		i++
	}
	return f.w[len(f.w)-1].p
}

// step moves dt seconds on.
func (f *tfFollower) step(dt float64) {
	if f.done || len(f.w) < 2 {
		f.done, f.kts, f.vs = true, 0, 0
		return
	}
	acc := 3.0 // kt/s
	if !f.w[f.i].gnd {
		acc = 1.5
	}
	// Braking: the speed that still makes each later, slower target.
	target := f.w[f.i+1].kts
	rem := tfSegLen(f.w[f.i], f.w[f.i+1]) - f.d
	for j := f.i + 1; j < len(f.w) && rem < 3000; j++ {
		vt := f.w[j].kts * 0.5144
		lim := math.Sqrt(vt*vt+2*acc*0.5144*0.8*rem) / 0.5144
		target = math.Min(target, lim)
		if j+1 < len(f.w) {
			rem += tfSegLen(f.w[j], f.w[j+1])
		}
	}
	if f.kts < target {
		f.kts = math.Min(target, f.kts+acc*dt)
	} else {
		f.kts = math.Max(target, f.kts-acc*dt)
	}
	if f.kts < 1.5 && f.w[f.i+1].kts == 0 && f.i+2 >= len(f.w) {
		f.kts = 1.5
	}
	move := f.kts * 0.5144 * dt
	for move > 0 && f.i < len(f.w)-1 {
		l := tfSegLen(f.w[f.i], f.w[f.i+1])
		if f.d+move < l {
			f.d += move
			move = 0
			break
		}
		move -= l - f.d
		f.i, f.d = f.i+1, 0
	}
	if f.i >= len(f.w)-1 {
		f.i, f.d = len(f.w)-2, tfSegLen(f.w[len(f.w)-2], f.w[len(f.w)-1])
		f.done, f.kts = true, 0
	}
	a, b := f.w[f.i], f.w[f.i+1]
	l := tfSegLen(a, b)
	fr := 0.0
	if l > 0 {
		fr = f.d / l
	}
	f.pos = airport.LatLon{Lat: a.p.Lat + fr*(b.p.Lat-a.p.Lat), Lon: a.p.Lon + fr*(b.p.Lon-a.p.Lon)}
	alt := a.alt + fr*(b.alt-a.alt)
	if dt > 0 {
		f.vs = (alt - f.alt) / dt * 60
	}
	f.alt, f.gnd = alt, a.gnd && b.gnd
	look := math.Max(10, f.kts*0.5144*2)
	if !f.done {
		q := f.pointAhead(look)
		if calc.HaversineMeters(f.pos.Lat, f.pos.Lon, q.Lat, q.Lon) > 0.5 {
			f.hdg = calc.BearingDegrees(f.pos.Lat, f.pos.Lon, q.Lat, q.Lon)
		}
	}
}

type tfRun struct {
	name   string
	windTo float64 // wind from, true
	windKt float64
}

// TestTFFJPlayerWithWinair: a player C172 at TFFJ beside Winair DHC-6
// traffic spawned one at a time: the departure goes first on 10, the
// player holds short as an arrival lands on 10, lines up, takes off, flies
// a tour, lands on 10, backtracks and vacates to the north apron.
func TestTFFJPlayerWithWinair(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the World")
	}
	// Where TFFJ's data is present only: skipped as subtests, the test
	// itself runs (the director's CI has LKPR only, a test skipping itself
	// counts as missing there).
	// westerly4kt: 4 kt behind on 10, the preferred end (AD 2 TFFJ 22.1.3),
	// within the tailwind limit: ours land on 10 too. westerly8kt: out of
	// it, ours land on 28 (for landings only), the player still on 10.
	for _, r := range []tfRun{{"calm", 103, 0}, {"westerly4kt", 270, 4}, {"westerly8kt", 270, 8}} {
		t.Run(r.name, func(t *testing.T) { tffjRun(t, hasTFFJ(t), r) })
	}
}

func tffjRun(t *testing.T, data string, run tfRun) {
	const title = "FSLTL_DHC6_WIA-Winair"
	const depTail, arrTail = "WIA412", "WIA527"
	const me, meModel = "OKDBS", "Cessna 172"
	tails := []string{depTail, arrTail}
	log := &lockedBuf{}
	o := Options{DataDir: data, ICAO: "TFFJ", Manual: true, FrameRate: 10,
		AircraftTitles: append(slices.Clone(DefaultAircraftTitles), title)}
	o.World.Output = log
	h, err := Start(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	defer func() {
		if dir := os.Getenv("SIMCONNECT_DATA"); dir != "" {
			_ = os.WriteFile(filepath.Join(filepath.Dir(dir), "tffj-"+run.name+".log"), []byte(log.String()), 0o644)
		}
	}()
	l := h.Layout
	g, err := airport.BuildGraph(l)
	if err != nil {
		t.Fatal(err)
	}
	rwy, e10, _ := l.RunwayEnd("10")
	H := e10.Heading
	T := e10.LandingThreshold()
	gndFt := l.Altitude / 0.3048
	at := func(along, left float64) airport.LatLon {
		la, lo := calc.DisplaceByHeading(T.Lat, T.Lon, H, along)
		la, lo = calc.DisplaceByHeading(la, lo, H-90, left)
		return airport.LatLon{Lat: la, Lon: lo}
	}
	alongOf := func(p airport.LatLon) float64 {
		b := calc.BearingDegrees(T.Lat, T.Lon, p.Lat, p.Lon)
		return calc.HaversineMeters(T.Lat, T.Lon, p.Lat, p.Lon) * math.Cos((b-H)*math.Pi/180)
	}
	stand := -1
	for i, p := range l.Parking {
		if p.Label() == "10N" {
			stand = i
		}
	}
	if stand < 0 {
		t.Fatal("no stand 10N")
	}
	sp := l.Parking[stand]
	t.Logf("player stand 10N at %.0f m along, %.0f m from the 10 threshold point (29 along / 59 left asked)", alongOf(sp.Position), calc.HaversineMeters(at(29, 59).Lat, at(29, 59).Lon, sp.Position.Lat, sp.Position.Lon))
	out, err := g.RouteToRunway(stand, "10", airport.RouteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("player taxi out %v, %.0f m, %d points, holdShort %+v", out.Taxiways, out.Length, len(out.Points), out.HoldShort)
	holdPt := out.Points[len(out.Points)-1]
	// The way onto 10 from that hold: the exit whose hold it is, reversed.
	turn10, _ := g.RunwayTurnoffs("10", 180)
	var entry *airport.RunwayExit
	for i, x := range turn10 {
		if x.HoldShort == out.Nodes[len(out.Nodes)-1] {
			entry = &turn10[i]
		}
	}
	if entry == nil {
		t.Fatalf("no exit of 10 with hold %d", out.Nodes[len(out.Nodes)-1])
	}
	turn28, _ := g.RunwayTurnoffs("28", 180)
	var vacate *airport.RunwayExit
	for i, x := range turn28 {
		if x.Taxiway == entry.Taxiway {
			vacate = &turn28[i]
		}
	}
	if vacate == nil {
		t.Fatalf("no way off backtracking by %s", entry.Taxiway)
	}
	in, err := g.RouteFromRunway(*vacate, stand, airport.RouteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("line up by %s (along %.0f); vacate by %s, taxi in %v %.0f m", entry.Taxiway, entry.Along, vacate.Taxiway, in.Taxiways, in.Length)

	wx := nav.StaticWeather(run.windTo, run.windKt, 9999, 28, 22, 1013)
	h.World.SetWeather(&wx)
	h.SetUser(func(u *Object) {
		u.Title, u.ATCID = "Cessna 172", me
		u.Lat, u.Lon, u.Heading, u.AltFt, u.OnGround, u.GroundKts, u.VSFpm = sp.Position.Lat, sp.Position.Lon, sp.Heading, gndFt, true, 0, 0
		u.COM1, u.EnginesRunning = 118.45, true
	})
	h.Advance(2 * time.Second)
	jumps0 := len(h.Sim.Jumps())
	start := h.Clock.Now()
	ts := func() string { return fmt.Sprintf("T+%s", h.Clock.Now().Sub(start).Truncate(time.Second)) }
	var timeline []string
	mark := func(f string, a ...any) {
		s := ts() + " " + fmt.Sprintf(f, a...)
		timeline = append(timeline, s)
		t.Log(s)
	}
	// The player's ATC as STREAMDECK's client calls it: over HTTP.
	clear := func(ph world.PlayerPhase, rw string) {
		if _, err := h.World.Do(http.MethodPost, "/api/player", world.PlayerClearance{ICAO: "TFFJ", Runway: rw, Phase: ph, Callsign: me, Model: meModel, Stand: "10N"}); err != nil {
			t.Errorf("POST /api/player %s: %v", ph, err)
		}
		mark("ClearPlayer %s %s", ph, rw)
	}
	var answers []string
	// badAnswer: an answer with a call sign as its traffic, or a landing
	// not given without traffic or a reason; lineUpOpp: free to line up on
	// 10 with ours on the 28 final inside traffic.OppositeArrivalNM;
	// staleBlock: an arrival held back by a departure that has passed its
	// way in, climbing away: past the far end by more than the 3 NM spawn
	// plus traffic.OppositeSeparationNM, the minimum beyond it.
	var badAnswer, lineUpOpp, staleBlock []string
	_, e28, _ := l.RunwayEnd("28")
	ask := func(ph world.PlayerPhase) (world.RunwayAnswer, string) {
		b, err := h.World.Do(http.MethodPost, "/api/player/runway", world.PlayerQuery{ICAO: "TFFJ", Runway: "10", Phase: ph, Callsign: me, Model: meModel})
		if err != nil {
			t.Fatalf("POST /api/player/runway: %v", err)
		}
		var a world.RunwayAnswer
		if err := json.Unmarshal(b, &a); err != nil {
			t.Fatal(err)
		}
		raw := strings.TrimSpace(string(b))
		for _, tl := range tails {
			if strings.Contains(a.Traffic, tl) {
				badAnswer = append(badAnswer, fmt.Sprintf("%s %s traffic %q has a call sign", ts(), ph, a.Traffic))
			}
		}
		if ph == world.PlayerLanding && !a.Free && (a.Traffic == "" || a.Why == "") {
			badAnswer = append(badAnswer, fmt.Sprintf("%s landing not given: traffic %q why %q", ts(), a.Traffic, a.Why))
		}
		if ph == world.PlayerLineUp && a.Free {
			thr := e28.LandingThreshold()
			for _, v := range h.World.Snapshot().Aircraft {
				if v.Kind == "arrival" && v.Runway == "28" && !v.OnGround && v.ObjectID != 0 {
					if d := calc.HaversineNM(thr.Lat, thr.Lon, v.Position.Lat, v.Position.Lon); d < traffic.OppositeArrivalNM {
						lineUpOpp = append(lineUpOpp, fmt.Sprintf("%s free to line up on 10 with %s %.1f NM out on the 28 final", ts(), v.Tail, d))
					}
				}
			}
		}
		answers = append(answers, ts()+" "+string(ph)+" "+raw)
		mark("PlayerRunway %s: %s", ph, raw)
		return a, raw
	}
	again := func(a world.RunwayAnswer) time.Duration {
		if a.AskAgainIn <= 0 {
			mark("askAgainIn missing: 10 s")
			return 10 * time.Second
		}
		return a.AskAgainIn
	}
	spawn := func(r world.SpawnRequest) bool {
		t.Helper()
		r.ICAO, r.Model = "TFFJ", title
		b, err := h.World.Do(http.MethodPost, "/api/control", r)
		if err != nil && strings.Contains(err.Error(), "422") {
			if strings.Contains(err.Error(), depTail+" departing off the other end") {
				for _, ob := range h.Sim.Objects() {
					if ob.ATCID == depTail && !ob.OnGround && alongOf(airport.LatLon{Lat: ob.Lat, Lon: ob.Lon}) > rwy.Length+(3+traffic.OppositeSeparationNM)*1852 && math.Abs(math.Remainder(ob.Heading-H, 360)) < 90 {
						staleBlock = append(staleBlock, fmt.Sprintf("%s %s refused for %s %.1f NM past the far end climbing away at %.0f ft", ts(), r.Tail, depTail, (alongOf(airport.LatLon{Lat: ob.Lat, Lon: ob.Lon})-rwy.Length)/1852, ob.AltFt))
					}
				}
			}
			mark("spawn %s %s refused: %v", r.Kind, r.Tail, err)
			return false
		}
		if err != nil {
			t.Fatalf("%s %s: %v", r.Kind, r.Tail, err)
		}
		mark("spawned %s %s: %.120s", r.Kind, r.Tail, b)
		return true
	}

	// Phases of the player.
	const (
		pParked = iota
		pTaxiOut
		pHolding
		pLineUp
		pLinedUp
		pRoll
		pTour
		pFinal
		pGoAround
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
	nm := 1852.0
	// tour: from the climb-out, about 12 min round to a final for 10 and
	// on along the runway to the backtrack and the north apron.
	pathLen := func(ws []tfWP) float64 {
		s := 0.0
		for i := 1; i < len(ws); i++ {
			s += tfSegLen(ws[i-1], ws[i])
		}
		return s
	}
	tour := func(ws []tfWP) []tfWP {
		ws = append(ws,
			tfWP{p: at(2.5*nm, 0), alt: 1500, kts: 100},
			tfWP{p: at(2.5*nm, 2.5*nm), alt: 1500, kts: 100},
			tfWP{p: at(-5.5*nm, 2.5*nm), alt: 1500, kts: 100},
			tfWP{p: at(-4.7*nm, 0), alt: 1500, kts: 75},
			tfWP{p: at(-0.5*nm, 0), alt: gndFt + 0.5*nm*0.0524/0.3048, kts: 65},
			tfWP{p: at(80, 0), alt: gndFt, kts: 55, gnd: true},
			gw(at(330, 0), 12), gw(at(540, 0), 6))
		// Turn round: 70 s.
		turn := []tfWP{gw(at(580, -7), 0)}
		for k := 1; k <= 12; k++ {
			phi := float64(k) * math.Pi / 12
			turn = append(turn, gw(at(590+7*math.Sin(phi), -7*math.Cos(phi)), 0))
		}
		turn = append(turn, gw(at(560, 3), 0))
		tl := pathLen(append([]tfWP{ws[len(ws)-1]}, turn...))
		for k := range turn {
			turn[k].kts = tl / 70 / 0.5144
		}
		ws = append(ws, turn...)
		// Backtrack and parking: 160 s.
		back := []tfWP{}
		for _, p := range in.Points {
			back = append(back, gw(p, 0))
		}
		bl := pathLen(append([]tfWP{ws[len(ws)-1]}, back...))
		for k := range back {
			back[k].kts = bl / 160 / 0.5144
		}
		back[len(back)-1].kts = 0
		return append(ws, back...)
	}
	var askNext, touchAt, airborneAt, landAskFrom time.Time
	depSpawned, arrSpawned := false, false
	var arrRetry time.Time
	depAirborne, depGone, arrParked, arrLanded := false, false, false, false
	arrLandedWhileHolding := false
	approaches := 0
	var ownViol, dep28, opposite, blocked, notWindward []string
	said := map[string][]string{}
	states := map[string][]string{}
	stateSeq := map[string][]string{}
	onRwyPrev := ""
	owns := false
	routeIdx := 0
	others := map[string]bool{}
	var holdViews []string
	var holdViewNext time.Time
	rawKeys := ""
	toThr := func(v world.ControlView) float64 {
		_, e, ok := l.RunwayEnd(v.Runway)
		if !ok {
			return -1
		}
		p := e.LandingThreshold()
		return calc.HaversineNM(p.Lat, p.Lon, v.Position.Lat, v.Position.Lon)
	}

	finished := h.Until(70*time.Minute, func() bool {
		now := h.Clock.Now()
		el := now.Sub(start)
		snap := h.World.Snapshot()
		for _, v := range snap.Aircraft {
			if !slices.Contains(tails, v.Tail) {
				if !others[v.Tail] {
					others[v.Tail] = true
					mark("other aircraft %s %s %s", v.Tail, v.Kind, v.State)
				}
				continue
			}
			if s := stateSeq[v.Tail]; len(s) == 0 || s[len(s)-1] != v.State {
				stateSeq[v.Tail] = append(s, v.State)
			}
			s := states[v.Tail]
			if len(s) == 0 || !strings.HasSuffix(s[len(s)-1], " "+v.State+" rwy "+v.Runway) {
				states[v.Tail] = append(s, fmt.Sprintf("%s %s rwy %s", ts(), v.State, v.Runway))
			}
			if v.Kind == "departure" && v.Runway == "28" {
				dep28 = append(dep28, fmt.Sprintf("%s %s departure runway 28 (%s)", ts(), v.Tail, v.State))
			}
			if v.Tail == depTail && !v.OnGround && v.ObjectID != 0 {
				depAirborne = true
			}
			if v.Tail == arrTail && noStarLanded(v) {
				if !arrLanded {
					mark("%s landed (%s), player phase %d", arrTail, v.State, phase)
					arrLandedWhileHolding = phase == pHolding
				}
				arrLanded = true
			}
			if v.Tail == arrTail && v.State == "parked" && !arrParked {
				arrParked = true
				mark("%s parked on %s", arrTail, v.Stand)
			}
			if v.Tail == depTail && depAirborne && v.Done && !depGone {
				depGone = true
				mark("%s done", depTail)
			}
		}
		if depSpawned && depAirborne && !depGone {
			if _, ok := h.Aircraft(depTail); !ok {
				depGone = true
				mark("%s gone", depTail)
			}
		}
		// What GET /api/control shows while the player holds short.
		if phase == pHolding && !now.Before(holdViewNext) {
			holdViewNext = now.Add(10 * time.Second)
			var raw []map[string]any
			if err := h.World.Get("/api/control", &raw); err == nil && rawKeys == "" && len(raw) > 0 {
				var ks []string
				for k := range raw[0] {
					ks = append(ks, k)
				}
				sort.Strings(ks)
				rawKeys = strings.Join(ks, ",")
			}
			var vs []world.ControlView
			if err := h.World.Get("/api/control", &vs); err != nil {
				t.Errorf("GET /api/control: %v", err)
			}
			var row []string
			for _, v := range vs {
				if v.ICAO != "TFFJ" {
					continue
				}
				row = append(row, fmt.Sprintf("{tail %s kind %s state %q runway %s onGround %v toThresholdNM(computed) %.1f}", v.Tail, v.Kind, v.State, v.Runway, v.OnGround, toThr(v)))
			}
			holdViews = append(holdViews, ts()+" "+strings.Join(row, " "))
		}
		var onRwy, onRwyAt []string
		for _, ob := range h.Sim.Objects() {
			if ob.ID == UserObjectID {
				continue
			}
			p := airport.LatLon{Lat: ob.Lat, Lon: ob.Lon}
			if g.RunwayAt(p, 0) >= 0 && ob.AltFt-gndFt < 100 {
				onRwy = append(onRwy, ob.ATCID)
				onRwyAt = append(onRwyAt, fmt.Sprintf("%s(%s %.0fkt hdg %.0f %.0fft)", ob.ATCID, map[bool]string{true: "gnd", false: "air"}[ob.OnGround], ob.GroundKts, ob.Heading, ob.AltFt-gndFt))
			}
			// Opposite direction: from the player's first landing ask to its
			// touchdown, ours airborne within 6 NM heading toward 28.
			if !ob.OnGround && !ob.Vehicle && (phase == pFinal || phase == pTour && !landAskFrom.IsZero()) {
				d := calc.HaversineNM(T.Lat, T.Lon, ob.Lat, ob.Lon)
				if d < 6 && math.Abs(math.Remainder(ob.Heading-(H+180), 360)) < 60 {
					opposite = append(opposite, fmt.Sprintf("%s %s %.1f NM hdg %.0f %.0f ft", ts(), ob.ATCID, d, ob.Heading, ob.AltFt))
				}
			}
			if ob.GroundKts > 30 && g.RunwayAt(p, 0) >= 0 && math.Abs(math.Remainder(ob.Heading-(H+180), 360)) < 30 {
				if v, ok := h.Aircraft(ob.ATCID); ok && v.Kind == "departure" {
					dep28 = append(dep28, fmt.Sprintf("%s %s rolling west %.0f kt", ts(), ob.ATCID, ob.GroundKts))
				}
			}
			if phase <= pTaxiOut {
				for k := routeIdx; k < len(out.Points); k++ {
					q := out.Points[k]
					if d := calc.HaversineMeters(q.Lat, q.Lon, ob.Lat, ob.Lon); d < 12 {
						blocked = append(blocked, fmt.Sprintf("%s %s (%s) %.0f m from the player's route point %d (player phase %d)", ts(), ob.ATCID, ob.Title, d, k, phase))
						break
					}
				}
			}
		}
		sort.Strings(onRwy)
		if s := strings.Join(onRwy, " "); s != onRwyPrev {
			mark("on runway: [%s]", strings.Join(onRwyAt, " "))
			onRwyPrev = s
		}
		if owns && len(onRwy) > 0 {
			ownViol = append(ownViol, fmt.Sprintf("%s player owns 10 (phase %d): %v", ts(), phase, onRwy))
		}

		switch phase {
		case pParked:
			if !depSpawned {
				depSpawned = spawn(world.SpawnRequest{Kind: "departure", Tail: depTail, Stand: 1})
			}
			if depAirborne {
				ws := []tfWP{}
				for _, p := range out.Points {
					ws = append(ws, gw(p, 10))
				}
				ws[0].p = sp.Position
				ws[len(ws)-1].kts = 0
				f = &tfFollower{w: ws, pos: sp.Position, hdg: sp.Heading, alt: gndFt, gnd: true}
				clear(world.PlayerTaxi, "10")
				phase = pTaxiOut
			}
		case pTaxiOut:
			f.step(0.1)
			setUser()
			for routeIdx < len(out.Points)-1 && calc.HaversineMeters(f.pos.Lat, f.pos.Lon, out.Points[routeIdx].Lat, out.Points[routeIdx].Lon) < 3 {
				routeIdx++
			}
			if f.done {
				clear(world.PlayerHoldingShort, "10")
				phase = pHolding
				askNext = now.Add(5 * time.Second)
			}
		case pHolding:
			if !arrSpawned && !now.Before(arrRetry) {
				if spawn(world.SpawnRequest{Kind: "arrival", Tail: arrTail, Stand: -1, InjectApproach: true, SpawnNm: 3}) {
					arrSpawned = true
				} else {
					arrRetry = now.Add(time.Minute)
				}
			}
			if arrSpawned && !now.Before(askNext) {
				a, _ := ask(world.PlayerLineUp)
				if a.Free {
					clear(world.PlayerLineUp, "10")
					owns = true
					ws := []tfWP{gw(holdPt, 8)}
					for k := len(entry.Path) - 1; k >= 0; k-- {
						ws = append(ws, gw(g.Nodes[entry.Path[k]].Position, 8))
					}
					ws = append(ws, gw(at(entry.Along+15, 0), 3), gw(at(entry.Along+22, 0), 0))
					f = &tfFollower{w: ws, pos: holdPt, hdg: f.hdg, alt: gndFt, gnd: true}
					phase = pLineUp
					askNext = now.Add(35 * time.Second)
				} else {
					askNext = now.Add(again(a))
				}
			}
		case pLineUp:
			f.step(0.1)
			setUser()
			if f.done && f.kts == 0 && phase == pLineUp {
				mark("player lined up")
				phase = pLinedUp
			}
		case pLinedUp:
			// Before full power.
			if !now.Before(askNext) {
				a, _ := ask(world.PlayerTakeoff)
				if a.Free {
					clear(world.PlayerTakeoff, "10")
					p0 := f.pos
					ws := tour([]tfWP{gw(p0, 0), gw(at(260, 0), 55), {p: at(800, 0), alt: gndFt + 250, kts: 70}})
					f = &tfFollower{w: ws, pos: p0, hdg: H, alt: gndFt, gnd: true}
					approaches++
					phase = pRoll
				} else {
					askNext = now.Add(again(a))
				}
			}
		case pRoll, pTour, pFinal, pGoAround, pRunway, pTaxiIn:
			f.step(0.1)
			setUser()
			agl := f.alt - gndFt
			switch phase {
			case pRoll:
				if !f.gnd && airborneAt.IsZero() {
					airborneAt = now
					mark("player airborne at %.0f m along", alongOf(f.pos))
				}
				if agl > 150 && alongOf(f.pos) > rwy.Length {
					clear(world.PlayerVacated, "10")
					owns = false
					mark("player %.0f ft past the far end", agl)
					phase = pTour
				}
			case pTour:
				// About 3 min out: final for 10, on the centreline, inside 3.6 NM.
				d := calc.HaversineNM(T.Lat, T.Lon, f.pos.Lat, f.pos.Lon)
				if alongOf(f.pos) < 0 && math.Abs(math.Remainder(f.hdg-H, 360)) < 20 && d < 3.6 && !now.Before(askNext) {
					if landAskFrom.IsZero() {
						landAskFrom = now
						mark("player %.1f NM out, %.0f ft, %.0f kt: asking to land", d, f.alt, f.kts)
					}
					a, _ := ask(world.PlayerLanding)
					askNext = now.Add(5 * time.Second)
					if a.Free {
						clear(world.PlayerLanding, "10")
						owns = true
						phase = pFinal
						mark("player cleared to land %.1f NM out, %.0f ft", d, f.alt)
					}
				}
				if alongOf(f.pos) < 0 && !landAskFrom.IsZero() && agl < 260 {
					mark("player go-around at %.0f ft, %.1f NM, not free", agl, d)
					p0 := f.pos
					ws := []tfWP{{p: p0, alt: f.alt, kts: 70}, {p: at(rwy.Length+300, 0), alt: gndFt + 600, kts: 75}}
					if approaches < 3 {
						ws = tour(ws)
					}
					f = &tfFollower{w: ws, pos: p0, hdg: f.hdg, alt: f.alt, kts: f.kts}
					approaches++
					landAskFrom = time.Time{}
					phase = pGoAround
				}
			case pGoAround:
				if agl > 150 && alongOf(f.pos) > rwy.Length {
					clear(world.PlayerVacated, "10")
					mark("player %.0f ft past the far end after the go-around", agl)
					phase = pTour
					if approaches > 3 {
						phase = pIn
					}
				}
			case pFinal:
				if f.gnd {
					touchAt = now
					mark("player touchdown at %.0f m along", alongOf(f.pos))
					phase = pRunway
				}
			case pRunway:
				if g.RunwayAt(f.pos, 0) < 0 {
					mark("player off the runway surface, %v after touchdown", now.Sub(touchAt).Truncate(time.Second))
					phase = pTaxiIn
				}
			case pTaxiIn:
				if f.done {
					clear(world.PlayerVacated, "10")
					owns = false
					mark("player parked on 10N, %v after touchdown", now.Sub(touchAt).Truncate(time.Second))
					phase = pIn
				}
			}
		case pIn:
		}
		return phase == pIn && arrParked && depGone || phase == pIn && el > 60*time.Minute
	})

	for _, tr := range h.Heard() {
		for _, tl := range tails {
			if strings.EqualFold(tr.Callsign, tl) || strings.Contains(tr.Text, tl) {
				said[tl] = append(said[tl], fmt.Sprintf("[%s %s] %s", tr.At.Sub(start).Truncate(time.Second), map[bool]string{true: "pilot", false: "atc"}[tr.Pilot], tr.Text))
				if !strings.Contains(strings.ToLower(tr.Text), "windward") {
					notWindward = append(notWindward, tr.Text)
				}
			}
		}
	}
	for _, tl := range tails {
		t.Logf("%s states: %q", tl, states[tl])
		t.Logf("%s State strings: %q", tl, stateSeq[tl])
		for i, s := range said[tl] {
			if i < 40 {
				t.Logf("  said %s", s)
			}
		}
	}
	t.Logf("GET /api/control keys: %s", rawKeys)
	t.Logf("GET /api/control while holding short:\n%s", strings.Join(holdViews, "\n"))
	t.Logf("RunwayAnswers:\n%s", strings.Join(answers, "\n"))
	t.Logf("timeline:\n%s", strings.Join(timeline, "\n"))
	if !finished {
		t.Errorf("not finished: player phase %d, arrival parked %v, departure gone %v", phase, arrParked, depGone)
	}
	if !arrLandedWhileHolding {
		t.Errorf("the arrival did not land while the player held short")
	}
	if approaches > 1 {
		t.Errorf("FAIL the player went around %d times", approaches-1)
	}
	check := func(name string, v []string) {
		if len(v) == 0 {
			t.Logf("PASS %s", name)
			return
		}
		n := len(v)
		if n > 15 {
			v = append(v[:10], v[n-5:]...)
		}
		t.Errorf("FAIL %s (%d):\n%s", name, n, strings.Join(v, "\n"))
	}
	// TFFJ is AFIS only, no approach or radar unit in its data, no
	// instrument approach (AD 2 TFFJ 2.17, 2.18, 2.19): nobody identifies
	// a departure, a DHC-6 is not sent to FL240, and an arrival reports
	// its final, not a localizer.
	var unreal []string
	for _, tl := range tails {
		for _, s := range said[tl] {
			l := strings.ToLower(s)
			if strings.Contains(l, "identified") || strings.Contains(l, "flight level 240") || strings.Contains(l, "localizer") {
				unreal = append(unreal, s)
			}
		}
	}
	check("no radar identification, FL240 or localizer at an AFIS field", unreal)
	check("runway free while the player owns it", ownViol)
	check("nothing departs 28", dep28)
	check("no opposite direction on the player's final", opposite)
	check("player's stand and way out not blocked", blocked)
	check("callsigns said as Windward", notWindward)
	check("traffic as said, a landing not given with traffic and why", badAnswer)
	check("no line-up against an arrival to the other end", lineUpOpp)
	check("no arrival held back by a departure gone past it", staleBlock)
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
	if !depGone {
		t.Errorf("FAIL %s never left", depTail)
	}
	if !arrParked {
		t.Errorf("FAIL %s never parked", arrTail)
	}
}
