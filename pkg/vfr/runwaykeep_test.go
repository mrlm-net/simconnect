package vfr

import (
	"math"
	"testing"
	"time"
)

// rollSim is a crude rolling aircraft: the yaw rate follows the rudder
// (authority growing with speed, nose wheel at low speed) and a crosswind
// weathervanes the nose into the wind; it accelerates (take-off roll) or
// decelerates (rollout) at accel kt a second.
type rollSim struct {
	rwy                Runway
	along, right       float64 // metres
	headingOff         float64 // degrees off the runway, right positive
	gs, accel          float64 // kt, kt/s
	windDir, windKt    float64
	yaw                float64 // deg/s
	weathervaneDegPerS float64 // per kt of crosswind
}

func (r *rollSim) sample(at time.Time) KeeperSample {
	lat, lon := r.rwy.Along(r.along, r.right)
	return KeeperSample{Time: at, Lat: lat, Lon: lon, HeadingTrue: norm360(r.rwy.HeadingTrue + r.headingOff),
		GSKt: r.gs, IASKt: r.gs, OnGround: true, YawRateDeg: r.yaw, HaveYawRate: true, WindDirTrue: r.windDir, WindKt: r.windKt}
}

func (r *rollSim) step(c KeeperControls, dt float64) {
	authority := 12 * math.Min(1, 0.4+r.gs/40) // deg/s at full rudder
	cross := r.windKt * math.Sin((r.windDir-r.rwy.HeadingTrue)*math.Pi/180)
	want := c.Rudder*authority + r.weathervaneDegPerS*cross
	r.yaw += (want - r.yaw) * math.Min(1, dt/0.3) // the yaw lags the rudder
	r.headingOff += r.yaw * dt
	v := r.gs * 0.5144
	h := r.headingOff * math.Pi / 180
	r.along += v * math.Cos(h) * dt
	r.right += v * math.Sin(h) * dt
	r.gs = math.Max(0, r.gs+r.accel*dt)
}

// run rolls r under k for secs at 20 Hz, returning the worst cross-track
// after settle seconds, the final heading off, and the cross-track's sign
// changes after settle (weaving).
func run(t *testing.T, k *RunwayKeeper, r *rollSim, secs, settle float64) (worst, finalOff float64, flips int) {
	t.Helper()
	at := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	const dt = 0.05
	prev := 0.0
	for i := 0; float64(i)*dt < secs; i++ {
		c := k.Update(r.sample(at))
		if !c.Active && r.gs >= DefaultKeeperMinKt {
			t.Fatalf("not active at %.1f s, %.1f kt, %.1f m right", float64(i)*dt, r.gs, r.right)
		}
		if math.Abs(c.Rudder) > 1 || math.Abs(c.Aileron) > 1 {
			t.Fatalf("controls out of range: %+v", c)
		}
		r.step(c, dt)
		at = at.Add(time.Duration(dt * float64(time.Second)))
		if float64(i)*dt >= settle {
			worst = math.Max(worst, math.Abs(r.right))
			if prev != 0 && math.Signbit(prev) != math.Signbit(r.right) && math.Abs(r.right) > 0.2 {
				flips++
			}
			if math.Abs(r.right) > 0.2 {
				prev = r.right
			}
		}
	}
	return worst, r.headingOff, flips
}

// TestRunwayKeeperRegainsCentreline: 6 m right and 4° right of the
// runway, on a take-off roll from 10 kt, back on the centreline within
// 12 s, without weaving.
func TestRunwayKeeperRegainsCentreline(t *testing.T) {
	r := &rollSim{rwy: lkpr24(), along: 200, right: 6, headingOff: 4, gs: 10, accel: 2.5}
	worst, off, flips := run(t, NewRunwayKeeper(r.rwy), r, 20, 12)
	if worst > 1 || math.Abs(off) > 1.5 || flips > 1 {
		t.Errorf("after 12 s: worst %.2f m off, heading %.2f° off, %d sign changes", worst, off, flips)
	}
}

// TestRunwayKeeperCrosswind: a 15 kt crosswind from the right
// weathervanes the nose right; it is held within 1.5 m all the roll, the
// aileron full right at the start and eased off as speed builds.
func TestRunwayKeeperCrosswind(t *testing.T) {
	rwy := lkpr24()
	r := &rollSim{rwy: rwy, along: 200, gs: 6, accel: 2.5, windDir: norm360(rwy.HeadingTrue + 90), windKt: 15, weathervaneDegPerS: 0.3}
	k := NewRunwayKeeper(rwy)
	at := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	if c := k.Update(r.sample(at)); c.Aileron < 0.99 || math.Abs(c.CrosswindKt-15) > 0.01 {
		t.Errorf("at 6 kt: aileron %.2f, crosswind %.1f, want full right", c.Aileron, c.CrosswindKt)
	}
	k.Reset()
	worst, _, _ := run(t, k, r, 18, 0)
	if worst > 1.5 {
		t.Errorf("crosswind roll: %.2f m off the centreline", worst)
	}
	r.gs = 32.5
	if c := k.Update(r.sample(at.Add(time.Minute))); math.Abs(c.Aileron-0.5) > 0.01 {
		t.Errorf("at 32.5 kt: aileron %.2f, want 0.5", c.Aileron)
	}
	r.gs = 60
	if c := k.Update(r.sample(at.Add(time.Minute + time.Second))); c.Aileron != 0 {
		t.Errorf("at 60 kt: aileron %.2f, want 0", c.Aileron)
	}
	r.gs, r.windDir = 6, norm360(rwy.HeadingTrue-90)
	if c := k.Update(r.sample(at.Add(time.Minute + 2*time.Second))); c.Aileron > -0.99 {
		t.Errorf("wind from the left: aileron %.2f, want full left", c.Aileron)
	}
}

// TestRunwayKeeperRollout: a landing rollout from 50 kt, 3 m left and 2°
// left, slowing at 3 kt a second: on the centreline as it slows, and it
// lets go (Released once) below MinKt.
func TestRunwayKeeperRollout(t *testing.T) {
	r := &rollSim{rwy: lkpr24(), along: 400, right: -3, headingOff: -2, gs: 50, accel: -3}
	k := NewRunwayKeeper(r.rwy)
	at := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	released, worst := 0, 0.0
	for i := 0; i < 20*20; i++ {
		c := k.Update(r.sample(at))
		if c.Released {
			released++
			if c.Rudder != 0 || c.Aileron != 0 || c.Active {
				t.Errorf("released with %+v", c)
			}
		}
		if r.gs < DefaultKeeperMinKt && c.Active {
			t.Fatalf("active at %.1f kt", r.gs)
		}
		r.step(c, 0.05)
		at = at.Add(50 * time.Millisecond)
		if i > 10*20 && r.gs >= DefaultKeeperMinKt {
			worst = math.Max(worst, math.Abs(r.right))
		}
	}
	if released != 1 || worst > 1 {
		t.Errorf("released %d times, worst %.2f m off after 10 s", released, worst)
	}
}

// TestRunwayKeeperInactive: airborne, off the runway, before the
// threshold or slow, it does nothing; leaving the runway releases once.
func TestRunwayKeeperInactive(t *testing.T) {
	rwy := lkpr24()
	k := NewRunwayKeeper(rwy)
	at := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	s := func(along, right, gs float64, ground bool) KeeperSample {
		lat, lon := rwy.Along(along, right)
		at = at.Add(50 * time.Millisecond)
		return KeeperSample{Time: at, Lat: lat, Lon: lon, HeadingTrue: rwy.HeadingTrue, GSKt: gs, IASKt: gs, OnGround: ground}
	}
	for name, x := range map[string]KeeperSample{
		"airborne":     s(500, 0, 60, false),
		"off the side": s(500, 40, 30, true),
		"before it":    s(-50, 0, 30, true),
		"past the end": s(rwy.LengthM+20, 0, 30, true),
		"slow":         s(500, 0, 3, true),
	} {
		if c := k.Update(x); c.Active || c.Released || c.Rudder != 0 || c.Aileron != 0 {
			t.Errorf("%s: %+v", name, c)
		}
	}
	if c := k.Update(s(500, 0, 30, true)); !c.Active {
		t.Fatal("not active on the runway at 30 kt")
	}
	if c := k.Update(s(510, 0, 60, false)); c.Active || !c.Released {
		t.Errorf("lift-off: %+v, want released", c)
	}
	if c := k.Update(s(520, 0, 62, false)); c.Released {
		t.Error("released twice")
	}
}

// TestRunwayKeeperRudderRate: a big error does not slam the rudder: it
// moves at most RudderRatePerS.
func TestRunwayKeeperRudderRate(t *testing.T) {
	rwy := lkpr24()
	k := NewRunwayKeeper(rwy)
	at := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	lat, lon := rwy.Along(300, 0)
	prev := 0.0
	for i := 0; i < 20; i++ {
		c := k.Update(KeeperSample{Time: at, Lat: lat, Lon: lon, HeadingTrue: norm360(rwy.HeadingTrue + 30), GSKt: 20, IASKt: 20, OnGround: true, HaveYawRate: true})
		if d := math.Abs(c.Rudder - prev); d > DefaultRudderRatePerS*0.05+1e-9 && i > 0 {
			t.Fatalf("rudder moved %.3f in 50 ms", d)
		}
		prev = c.Rudder
		at = at.Add(50 * time.Millisecond)
	}
	if prev > -0.99 {
		t.Errorf("30° right after 1 s: rudder %.2f, want full left", prev)
	}
}
