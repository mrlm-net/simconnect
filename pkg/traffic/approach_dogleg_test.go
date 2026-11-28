package traffic

import (
	"math"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
)

// TestFinalDogLegSmooth: a dog-leg off an injected final (#1728) flies at
// the speed it reports frame to frame, its heading and bank never step,
// its bank no more than the turn's limit, out to the side and back on the
// centreline before DogLegFinalEndNM, on the glide path all the way, and
// it lands the time planned later than straight in.
func TestFinalDogLegSmooth(t *testing.T) {
	thr := airport.LatLon{Lat: 50.1, Lon: 14.3}
	const hdg, startNM, maxBank = 270.0, 40.0, 25.0
	for _, delay := range []time.Duration{90 * time.Second, 3 * time.Minute, 5 * time.Minute} {
		t.Run(delay.String(), func(t *testing.T) {
			p := DefaultApproachProfile()
			plain := NewApproachMover(thr, hdg, startNM*1852, p)
			m := NewApproachMover(thr, hdg, startNM*1852, p)
			before := m.timeToGo()
			kts := m.Pose().GroundSpeedKts
			avail := (startNM - DogLegFinalEndNM) * 1852
			if !m.planDogLeg(delay.Seconds()*kts*ktsToMS, kts, maxBank, avail, -1, MinDogLegOut) {
				t.Fatalf("no dog-leg for %v", delay)
			}
			planned := m.timeToGo() - before
			if planned > delay+5*time.Second || planned < delay/2 {
				t.Errorf("planned %v for %v", planned, delay)
			}
			const dt = 1.0 / 30
			prev := m.Pose()
			var maxSide, tPlain, tDog float64
			back := false
			for i := 0; i < 1e6 && !plain.Pose().OnGround; i++ {
				plain.Step(dt)
				tPlain += dt
			}
			for i := 0; i < 1e6 && !m.Pose().OnGround; i++ {
				cur := m.Step(dt)
				tDog += dt
				d := calc.HaversineMeters(prev.Position.Lat, prev.Position.Lon, cur.Position.Lat, cur.Position.Lon)
				if want := (prev.GroundSpeedKts + cur.GroundSpeedKts) / 2 * ktsToMS * dt; math.Abs(d-want) > 0.02*want+0.05 {
					t.Fatalf("frame %d: moved %.2f m at %.1f kt (%.2f m)", i, d, cur.GroundSpeedKts, want)
				}
				if s := math.Abs(headingDiff(prev.Heading, cur.Heading)); s > 0.2 {
					t.Fatalf("frame %d: heading stepped %.2f°", i, s)
				}
				if s := math.Abs(cur.BankDeg - prev.BankDeg); s > 0.2 {
					t.Fatalf("frame %d: bank stepped %.2f°", i, s)
				}
				if math.Abs(cur.BankDeg) > maxBank+0.5 {
					t.Fatalf("frame %d: bank %.1f° over %.0f°", i, cur.BankDeg, maxBank)
				}
				if s := math.Abs(cur.HeightFt - prev.HeightFt); s > 0.8 {
					t.Fatalf("frame %d: height stepped %.2f ft", i, s)
				}
				side := math.Abs(calc.CrossTrackMeters(thr.Lat, thr.Lon, offsetHeading(thr, hdg+180, 1852).Lat, offsetHeading(thr, hdg+180, 1852).Lon, cur.Position.Lat, cur.Position.Lon))
				maxSide = math.Max(maxSide, side)
				if m.dogStage() == 0 && !back && maxSide > 0 {
					back = true
					if out := -cur.Distance / 1852; out < DogLegFinalEndNM-0.1 {
						t.Errorf("back on the final %.1f NM out, inside %.0f NM", out, DogLegFinalEndNM)
					}
				}
				prev = cur
			}
			if !back {
				t.Fatalf("never back on the final")
			}
			if maxSide < 1852 {
				t.Errorf("out to the side %.0f m only", maxSide)
			}
			if got := time.Duration((tDog - tPlain) * float64(time.Second)); math.Abs((got - planned).Seconds()) > 10 {
				t.Errorf("landed %v later than straight in, planned %v", got.Round(time.Second), planned.Round(time.Second))
			}
		})
	}
}
