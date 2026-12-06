package traffic

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// A wait cycle on the ground (VECTOR.PRO #112): movers each stopped for
// the next, the last for the first, none moving again — KLAX, AAL1038
// holding for oncoming UAL1409, UAL1409 for oncoming SWA1253, SWA1253
// behind AAL1038, 17 minutes; LOWI, EZY886 holding for EZY590 giving way
// to EZY886. Each rule alone is sound; together they wait for good. A
// ground controller breaks it: one of them goes first.
//
// Each mover reports what it stands stopped for (ReportWait): the one
// whose body is ahead in its way (hard: it cannot go on), or the one it
// holds clear for at a junction or gives way to (soft: it can go first).
// A cycle of them stopped WaitCycleAfter is broken by releasing one soft
// wait for WaitCycleReleaseFor: a give-way before a hold for oncoming (the
// one holding waits clear for the other to pass), one held for a mover
// that itself only waits before one held for a mover blocked, then the
// lower ID. Still a cycle WaitCycleAfter later, the next one goes. A cycle
// of hard waits only (nose to nose) cannot be released here: it is named,
// and ground re-routes (pkg/traffic/world standOff).

// Wait cycles: how long before one is broken, and how long a released
// wait stays released.
const (
	WaitCycleAfter      = 45 * time.Second
	WaitCycleReleaseFor = 90 * time.Second
	// waitCycleMax: the longest cycle looked for.
	waitCycleMax = 8
)

// WaitKind is what a stopped mover waits for (ReportWait).
type WaitKind uint8

const (
	WaitNone     WaitKind = iota
	WaitBehind            // its body ahead in the way: hard
	WaitOncoming          // held clear at a junction for one coming the other way
	WaitGiveWay           // giving way where their ways cross or merge
)

func (k WaitKind) soft() bool { return k == WaitOncoming || k == WaitGiveWay }

// groundWait is a mover's wait as reported, since when.
type groundWait struct {
	on    uint32
	kind  WaitKind
	since time.Time
}

// releasedWait: a wait for other released until then (breakCycle).
type releasedWait struct {
	other uint32
	until time.Time
}

// ReportWait records that mover id stands stopped for on (kind); on 0 or
// WaitNone: it does not.
func (p *GroundPicture) ReportWait(id, on uint32, kind WaitKind, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if on == 0 || kind == WaitNone {
		delete(p.waits, id)
		return
	}
	if p.waits == nil {
		p.waits = map[uint32]groundWait{}
	}
	if w, ok := p.waits[id]; ok && w.on == on && w.kind == kind {
		return
	}
	p.waits[id] = groundWait{on: on, kind: kind, since: now}
}

// Released reports whether id's wait for other is released (breakCycle):
// it goes on as if other were not there to wait for.
func (p *GroundPicture) Released(id, other uint32, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	r, ok := p.released[id]
	return ok && r.other == other && now.Before(r.until)
}

// waitCycle is the cycle of waits through id, each stopped WaitCycleAfter
// at least, in order from id; nil none. p.mu held.
func (p *GroundPicture) waitCycle(id uint32, now time.Time) []uint32 {
	var members []uint32
	for cur := id; len(members) < waitCycleMax; {
		w, ok := p.waits[cur]
		if !ok || now.Sub(w.since) < WaitCycleAfter {
			return nil
		}
		members = append(members, cur)
		cur = w.on
		if cur == id {
			return members
		}
		if slices.Contains(members, cur) {
			return nil // a cycle, not through id: its members find it
		}
	}
	return nil
}

// BreakWaitCycle looks for a wait cycle through id (ReportWait) and, when
// there is one, releases one soft wait in it (Released) and starts every
// member's wait again; said is the cycle in words ("#1 holding for #2 →
// #2 behind #1, #1 goes first"), released the mover let go (0: none can
// be). Each member may look: once broken, the cycle is not found again for
// WaitCycleAfter.
func (p *GroundPicture) BreakWaitCycle(id uint32, now time.Time) (said string, released uint32) {
	p.mu.Lock()
	defer p.mu.Unlock()
	members := p.waitCycle(id, now)
	if len(members) < 2 {
		return "", 0
	}
	var parts []string
	var soft []uint32
	for _, m := range members {
		w := p.waits[m]
		parts = append(parts, fmt.Sprintf("#%d %s #%d", m, w.kind, w.on))
		if w.kind.soft() {
			soft = append(soft, m)
		}
	}
	// Who goes first: a give-way, then one held for a mover that only
	// waits itself, then the lower ID; on each look again the next.
	rank := func(m uint32) int {
		w := p.waits[m]
		r := 0
		if w.kind != WaitGiveWay {
			r += 2
		}
		if t, ok := p.waits[w.on]; !ok || !t.kind.soft() {
			r++
		}
		return r
	}
	slices.SortFunc(soft, func(a, b uint32) int {
		if ra, rb := rank(a), rank(b); ra != rb {
			return ra - rb
		}
		return int(a) - int(b)
	})
	key := cycleKey(members)
	if p.cycleTurn == nil {
		p.cycleTurn = map[string]int{}
	}
	for _, m := range members {
		w := p.waits[m]
		w.since = now
		p.waits[m] = w
	}
	said = "wait cycle: " + strings.Join(parts, " → ")
	if len(soft) == 0 {
		return said + "; none can go first", 0
	}
	released = soft[p.cycleTurn[key]%len(soft)]
	p.cycleTurn[key]++
	if p.released == nil {
		p.released = map[uint32]releasedWait{}
	}
	p.released[released] = releasedWait{other: p.waits[released].on, until: now.Add(WaitCycleReleaseFor)}
	return fmt.Sprintf("%s; #%d goes first", said, released), released
}

// cycleKey names a cycle by its members, whoever finds it.
func cycleKey(members []uint32) string {
	s := slices.Clone(members)
	slices.Sort(s)
	return fmt.Sprint(s)
}

func (k WaitKind) String() string {
	switch k {
	case WaitBehind:
		return "behind"
	case WaitOncoming:
		return "holding for"
	case WaitGiveWay:
		return "giving way to"
	}
	return "-"
}
