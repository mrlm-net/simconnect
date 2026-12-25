package traffic

import (
	"math"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
)

// TestBlockingAheadPassesOneStoppedBehind (#1761 c): KJFK, DAL214 turned
// off 22R onto H stopped for DAL714 rolling out behind it, and DAL714
// stopped behind DAL214: neither moved for 20 minutes. One stopped behind
// this one (ReportBehind) whose reference point lies behind this one's is
// passed over; one ahead stopped behind it still stops it, and so does one
// behind that does not wait for it.
func TestBlockingAheadPassesOneStoppedBehind(t *testing.T) {
	prof := ProfileFor("A320")
	o := airport.LatLon{Lat: 40.64, Lon: -73.78}
	path, err := NewGroundPath([]airport.LatLon{o, offsetHeading(o, 0, 300)}, prof.Motion)
	if err != nil {
		t.Fatal(err)
	}
	half := prof.WingspanM / 2
	const me, other = 1, 2
	for _, c := range []struct {
		name    string
		at      float64
		behind  uint32
		blocked bool
	}{
		{"behind, stopped behind it", -5, me, false},
		{"behind, not waiting for it", -5, 0, true},
		{"ahead, stopped behind it", 30, me, true},
	} {
		now := time.Now()
		pic := NewGroundPicture()
		pic.Report(me, o, 0, prof.Motion, now)
		pic.Report(other, offsetHeading(o, 0, c.at), 0, prof.Motion, now)
		pic.ReportBehind(other, c.behind)
		if body, _ := pic.blocking(me, path, 0, 300, half, now); math.IsInf(body, 1) {
			t.Fatalf("%s: not in the way at all: the case is gone", c.name)
		}
		body, _ := pic.blockingAhead(me, o, 0, path, 0, 300, half, now)
		if blocked := !math.IsInf(body, 1); blocked != c.blocked {
			t.Errorf("%s: blocked %v, want %v", c.name, blocked, c.blocked)
		}
	}
}
