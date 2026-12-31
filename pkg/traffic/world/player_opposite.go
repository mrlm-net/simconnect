package world

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// The user aircraft coming in to land against ours to the other end of
// the same runway (TFFJ: the player on a 10 final told "continue
// approach" with nothing said for 2.5 min while WIA527 came down the 28
// final at it; the conflict watch fired at 1.5 NM, 270 ft). The player's
// ATC does not know our traffic and the World never controls the user
// aircraft, so ours give way: planned, not watched. While the user
// aircraft is coming in to one end (cleared to land there, the host's ATC
// asking to land there, or seen lined up on its final), ours to the other
// end land only once it is down and ours could not have come within the
// opposite-direction minimum of it (traffic.OppositeSeparationNM and the
// buffer, whatever the levels, as against a departure off the other end):
// the sequence holds them off (speed, a dog-leg) and none appears that
// would be in before that.

// playerAskFor: a landing question of the host's ATC counts as the user
// aircraft coming in to that end for this long (asked again every
// playerAskAgain while not cleared: three questions). An estimate.
const playerAskFor = 3 * playerAskAgain

// playerInboundMinKts: the user aircraft's ground speed counted, at
// least, for when it lands (slower, or not known: this). An estimate.
const playerInboundMinKts = 60.0

// playerAsk is the host's ATC's last landing question.
type playerAsk struct {
	icao, end string
	model     string
	at        time.Time
}

// noteLandingAsk keeps the host's ATC asking to land the user aircraft on
// end at icao, at now.
func (k *core) noteLandingAsk(icao, end, model string, now time.Time) {
	k.player.mu.Lock()
	k.player.ask = playerAsk{icao: strings.ToUpper(icao), end: end, model: model, at: now}
	k.player.mu.Unlock()
}

// landingAsk is the host's last landing question at icao within
// playerAskFor of now; false none.
func (k *core) landingAsk(icao string, now time.Time) (playerAsk, bool) {
	k.player.mu.Lock()
	defer k.player.mu.Unlock()
	a := k.player.ask
	if a.icao == "" || a.icao != strings.ToUpper(icao) || now.Sub(a.at) > playerAskFor || now.Before(a.at) {
		return playerAsk{}, false
	}
	return a, true
}

// playerInbound is the user aircraft coming in to land: the end, how far
// it still has to its landing threshold, its ground speed (at least
// playerInboundMinKts), its wake, how it is known and when it lands.
type playerInbound struct {
	end     airport.RunwayEnd
	distNM  float64
	kts     float64
	wake    traffic.Wake
	why     string // "cleared to land", "asking to land", "on final"
	landsIn time.Duration
}

// playerInbound is the user aircraft coming in to land at g's airport:
// airborne, and cleared to land on an end there, asked about (landingAsk)
// or seen lined up on an end's final (within playerFinalNM, below
// playerFinalFt). False none.
func (cc *controlCenter) playerInbound(g *airport.Graph, now time.Time) (playerInbound, bool) {
	if cc.world == nil || g == nil || g.Layout == nil {
		return playerInbound{}, false
	}
	ua := userAircraft(cc.world.Aircraft())
	if ua == nil || ua.Grounded() {
		return playerInbound{}, false
	}
	l := g.Layout
	in := playerInbound{kts: math.Max(ua.GroundKts, playerInboundMinKts), wake: traffic.WakeFor(ua.Title)}
	found := false
	set := func(end string, why string) bool {
		_, e, ok := l.RunwayEnd(end)
		if !ok {
			return false
		}
		in.end, in.why, found = e, why, true
		return true
	}
	if p, ok := cc.core.playerLanding(); ok && strings.EqualFold(p.ICAO, l.ICAO) {
		if set(p.Runway, "cleared to land") && p.Model != "" {
			in.wake = traffic.WakeFor(p.Model)
		}
	}
	if !found {
		if a, ok := cc.core.landingAsk(l.ICAO, now); ok && set(a.end, "asking to land") && a.model != "" {
			in.wake = traffic.WakeFor(a.model)
		}
	}
	if !found && ua.AGLFt <= playerFinalFt {
		for _, r := range l.Runways {
			for _, e := range []airport.RunwayEnd{r.Primary, r.Secondary} {
				if d := toLandingNM(ua.Position, e); d <= playerFinalNM && onFinalNear(ua.Position, ua.Heading, d, e) && !found {
					set(e.Name, "on final")
				}
			}
		}
	}
	if !found {
		return playerInbound{}, false
	}
	in.distNM = toLandingNM(ua.Position, in.end)
	in.landsIn = time.Duration(in.distNM / in.kts * float64(time.Hour))
	return in, true
}

// playerOppositeGap is the earliest an arrival of ours to arrEnd at g's
// airport lands while the user aircraft comes in to the other end of that
// runway: once the user aircraft is down, and no sooner than ours flies
// traffic.OppositeSeparationNM and the buffer at oppositeApproachKts (it
// was that far out, at least, as the user aircraft landed), nor than the
// user aircraft's landing roll. Zero none; who it is for.
func (cc *controlCenter) playerOppositeGap(g *airport.Graph, arrEnd string, now time.Time) (time.Time, string) {
	in, ok := cc.playerInbound(g, now)
	if !ok || !sameRunwayOther(g.Layout, arrEnd, in.end.Name) {
		return time.Time{}, ""
	}
	clear := time.Duration((traffic.OppositeSeparationNM + oppositeBufferNM) / oppositeApproachKts * float64(time.Hour))
	after := max(clear, traffic.RunwayOccupancyIn(in.wake, true, traffic.RunwayDry))
	return now.Add(in.landsIn + after), fmt.Sprintf("the user aircraft %s runway %s, %.1f NM out", in.why, in.end.Name, in.distNM)
}

// playerOppositeBlocked is the error an arrival of ours to arrEnd at g,
// flying in along way at kts, appears with now when it would be down
// before playerOppositeGap: the user aircraft coming in to the other end.
// Flown at the fastest of oppositeReleaseScales: none appears that could
// be in before. Nil none.
func (cc *controlCenter) playerOppositeBlocked(g *airport.Graph, arrEnd string, way []airport.LatLon, kts float64) error {
	now := cc.clock.Now()
	gap, who := cc.playerOppositeGap(g, arrEnd, now)
	if gap.IsZero() || len(way) < 2 {
		return nil
	}
	nm := 0.0
	for i := 1; i < len(way); i++ {
		nm += calc.HaversineNM(way[i-1].Lat, way[i-1].Lon, way[i].Lat, way[i].Lon)
	}
	fastest := kts * slices.Max(oppositeReleaseScales)
	if in := time.Duration(nm / fastest * float64(time.Hour)); now.Add(in).Before(gap) {
		return fmt.Errorf("%w: %s; try again in a minute", traffic.ErrSpawnBlocked, who)
	}
	return nil
}

// playerGap is playerOppositeGap for the sequence of icao's runway end
// rwy (zero none), logged when it starts and ends.
func (q *sequences) playerGap(now time.Time, icao, rwy string) time.Time {
	var gap time.Time
	who := ""
	if g, err := q.cc.graph(icao); err == nil {
		gap, who = q.cc.playerOppositeGap(g, rwy, now)
	}
	k := icao + " " + rwy
	q.mu.Lock()
	was := q.playerGaps[k]
	if q.playerGaps == nil {
		q.playerGaps = map[string]string{}
	}
	if who == "" {
		delete(q.playerGaps, k)
	} else {
		q.playerGaps[k] = who
	}
	q.mu.Unlock()
	switch {
	case who != "" && was == "":
		q.cc.log.printf("sequence %s: held off for %s, not before %s", k, who, gap.Format("15:04:05"))
	case who == "" && was != "":
		q.cc.log.printf("sequence %s: no longer held off for the user aircraft", k)
	}
	return gap
}
