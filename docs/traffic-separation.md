---
title: "Airborne Separation"
description: "Airborne ATC: wake separation, spacing on final by the weather, the landing sequence, losing a delay, holding, the runway controller, go-arounds, conflicts ahead and working the approach."
order: 8
section: "traffic"
---

# Airborne Separation

The traffic is separated in the air as well as on the ground: by the approach and the tower. This page is the API: from the standards (wake categories and minima) to the landing sequence and how an arrival loses a delay, the runway, conflicts in the air and working the approach by hand. The exact rules and numbers the airport map applies are on [Runway & Air Decisions](traffic-decisions-air.md).

All of it runs on the airport map, which is the place to watch it: see [Examples](examples.md).

## Wake categories

`traffic.WakeFor(type)` gives a type's wake categories. The type is an ICAO designator (`B77W`) or a model title that `ProfileFor` understands (`FSLTL_FAIB_B738_TVS-Smartwings`). It returns two categories:

| ICAO (`WakeCategory`) | RECAT-EU (`RecatCategory`) | Examples |
|---|---|---|
| `J` super | `A` super heavy | A388 |
| `H` heavy | `B` upper heavy | B744, B748, B77W, A35K, A346, MD11 |
| `H` heavy | `C` lower heavy | B787, A330, A359, B767, A310 |
| `M` medium | `D` upper medium | A320 family, B737, B757, A220-300 |
| `M` medium | `E` lower medium | E-Jets, CRJ, ATR, Dash 8, A220-100 |
| `L` light | `F` light | C208, PC-12, bizjets and GA |

A type not in the table takes the category of its wing span: below 15 m light, below 32 m lower medium, below 52 m upper medium, below 70 m heavy, super above. When nothing is known about a type at all, it counts as medium.

## Spacing on final

`ArrivalSeparationNM(leader, follower, scheme)` is the distance a follower keeps behind the aircraft landing before it on the same runway. It is never less than `MinRadarSeparationNM` (3 NM).

**ICAO** (`SchemeICAO`, Doc 4444 §8.7.3.4), in NM:

| Leader \ follower | J | H | M | L |
|---|---|---|---|---|
| J | 3 | 6 | 7 | 8 |
| H | 3 | 4 | 5 | 6 |
| M | 3 | 3 | 3 | 5 |
| L | 3 | 3 | 3 | 3 |

**RECAT-EU** (`SchemeRecat`), in NM (– is the minimum radar separation):

| Leader \ follower | A | B | C | D | E | F |
|---|---|---|---|---|---|---|
| A | 3 | 4 | 5 | 5 | 6 | 8 |
| B | – | 3 | 4 | 4 | 5 | 7 |
| C | – | – | 3 | 3 | 4 | 6 |
| D | – | – | – | – | – | 5 |
| E | – | – | – | – | – | 4 |
| F | – | – | – | – | – | 3 |

`SeparationTime(distNM, followerKts)` turns a distance into time at the follower's ground speed, for time-based spacing that holds in a headwind.

## Departures and the runway

- `DepartureInterval(leader, follower, sameRoute)` is how long a departure waits after the one before it on the same runway (Doc 4444 §5.8.3). The default is 1 minute on diverging routes and 2 minutes on the same SID. A medium or light following a heavy waits 2 minutes. Anything following a super waits 3 minutes, or 2 if it is heavy or super. A follower climbing faster on the same route waits longer (`DepartureIntervalSpeeds`, see [Departure intervals](traffic-decisions-air.md#the-runway-controller)).
- `RunwayOccupancy(wake, landing)` is a typical time on the runway. Landing, it runs from the threshold until clear: 45–70 s by category. Departing, it runs from lining up until lift-off: 40–60 s.
- Departure slots: `ApproachSequencer.SetDepartureSlots(n)` opens `n` gaps on final, one for each departure waiting at the runway, in front of the next arrivals not yet established. A gap is at least `DepartureGapNM` (`DefaultDepartureGapNM`, 6 NM), plus the compression of a follower faster than its leader. It is also at least what the tower needs: the arrival ahead off the runway, then the next arrival still `DepartureGapArrivalNM` (4.7 NM) out as the departure rolls (its roll, the tower's `LandingClearanceNM` and the 15 s the take-off clearance takes to say). The tower's `MinArrivalNM` is 4 NM. A gap already wide enough counts as a slot. The Sequence tab shows such spacing as "departure gap". The airport map counts the departures holding short of the runway, lining up or lined up, per runway end. A runway used only for departures gets no gaps. With a queue of `DoubleGapQueue` (3) departures or more, a gap fits two of them (a double gap): `DoubleGapExtraNM` (5.5 NM: the departure interval on one route, the second's roll and `LandingClearanceNM`) more, 11.5 NM in all. Two departures then cost 11.5 NM of arrival spacing instead of 12, and the queue drains while the arrivals keep coming. The tower releases the second inside the gap: about a minute after the first on another route with the arrival near 8 NM out, two minutes after on the same route with it near 5.5 NM.

The figures come from ICAO Doc 4444 (PANS-ATM) and EUROCONTROL RECAT-EU (2018). The assignments of types to RECAT-EU categories follow its tables where they list a type, and its weight and span criteria otherwise.

## The landing sequence

`traffic.ApproachSequencer` is the approach controller of one runway.

- **Predicted landing:** for each arrival it predicts when it would land flying on as it is, at the speeds it flies: its ground speed now (at most `TerminalKts`, 250 kt, within `TerminalNM`, 40 NM, of the final), from `FinalNM` (10 NM) at the speeds its waypoint chain is flown at down to the join point `ProcedureJoinNm` (8 NM) out, then the injected final's own schedule: 15 kt above its approach speed at the join, slowing evenly to it 1 NM out. A slow type is slow only from the join, and slower there than an average of the two speeds would make it (a TBM9 18 NM out was predicted 1m40s early that way, and the jet behind it planned that much too close). The steps are in [Sequencing](traffic-decisions-air.md#sequencing).
- **Order:** first come, first served by predicted landing.
- **Landing time:** the earliest time that keeps the wake spacing behind the one before (`ArrivalSeparationNM`, as time at the follower's final speed) and leaves the runway free (`RunwayOccupancy`). The difference from the prediction is the arrival's **delay**, for speed control, path stretching and holding to absorb.
- **Fixed arrivals:** some keep their place and are never delayed; the others fit around them. These are arrivals inside `FreezeNM` (8 NM, about the final approach fix), which are established, and arrivals marked `Fixed`, such as other traffic, which is not ours to delay.

```go
seq := traffic.NewApproachSequencer("24", traffic.SequencerOptions{
    Scheme:   traffic.SchemeICAO, // or SchemeRecat
    OnChange: func(c traffic.SequenceChange) { log.Println(c.Entry.Callsign, c.Entry.Number, c.Entry.Delay) },
})
entries := seq.Update(time.Now(), []traffic.ApproachAircraft{{
    Callsign:       "CSA880",
    Wake:           traffic.WakeFor("A320"),
    DistanceToGoNM: traffic.DistanceToGo(pos, starAndApproach, threshold),
    GroundKts:      280, FinalKts: 140,
}})
```

Each `SequenceEntry` has:
- its place: `Number`, `Leader`, `SpacingNM`;
- its times: `ETA`, `Landing`, `Delay`;
- `Fixed` and `DistanceToGoNM`.

`OnChange` reports a new arrival, a new number, a delay change of at least `DelayStep` (30 s), and an arrival leaving the sequence.

`DistanceToGo(pos, route, threshold)` is the track distance from a position along the route still ahead to the threshold. Before the route, it counts from the route's first point.

On the airport map, a sequencer runs per airport and arrival runway. It is fed every second with:
- our arrivals on their STAR and approach;
- our arrivals en route to the STAR entry;
- when respected, the other traffic arriving there, as fixed.

Changes go to the traffic log, and `GET /api/sequence?icao=` returns the runways and their sequences.

## Weather on final

Spacing on final follows the weather, as it does in life. `ConditionsFrom(weather, runwayHeadingTrue)` gives the `ApproachConditions`: visibility, ceiling, the headwind on final and the runway surface. Rain makes the runway wet; snow, or precipitation at or below 0 °C, makes it contaminated. `ArrivalSpacing(leader, follower, scheme, conditions, allowReduced)` applies them, in this order:

| Conditions | Spacing |
|---|---|
| minimum radar separation applies; visibility ≥ 5 km, ceiling ≥ 1000 ft, dry runway, and the airport approved (`AllowReduced`) | **2.5 NM** reduced separation (Doc 4444 §8.7.3.2) |
| contaminated runway | **+1 NM** (poor braking, longer on the runway) |
| low visibility procedures: visibility < 550 m (RVR, CAT II/III) or ceiling < 200 ft | at least **6 NM**, so the aircraft ahead is clear of the ILS sensitive area |

- **Runway occupancy** grows on the surface (`RunwayOccupancyIn`): 15 % wet, 40 % contaminated.
- **Wind:** a headwind slows the ground speed on final (`FinalGroundKts`). By default the sequencer keeps the distance, so the time between landings grows into the wind. With `TimeBased` it keeps the calm-wind time instead: time-based separation, where the distance shrinks in a headwind and the landing rate holds.

Call `SetConditions` on the sequencer with the conditions of its runway. Each `SequenceEntry` says why its spacing differs from the wake minimum (`SpacingWhy`).

The traffic manager spaces its arrival spawns the same way (`ManagerOptions.Conditions`): twice as far apart in low visibility, a third more on a contaminated runway.

The airport map takes the weather at the user aircraft (SimConnect reports no other), on the runway in use. It logs a change of conditions for each runway, and `GET /api/sequence` includes the conditions and `lvp`.

## Losing a delay

An arrival the sequencer delays loses the time in the air, the way approach control does it: by speed and vectors, not by holding.

1. **Speed control.** It flies slower on the rest of its STAR, down to `MinProcedureSpeedKts` (210 kt, clean) or `MinProcedureSpeedTurbopropKts` (170 kt); within 30 NM of the end of the STAR, or when the time must be lost before its way meets another arrival's, down to 180 kt.
2. **A longer downwind.** What slowing down cannot absorb, a longer path does, the way a controller extends it. The aircraft goes on along its downwind past the STAR's last point there, turns base that much further out, and joins the centreline that far beyond where the STAR joined it (a "trombone"). Each mile on adds about two. The STAR's own base turn may already be far out: LKPR VLM6T to 06 turns base some 16 NM out, and the extension starts beyond it. It extends again as more is asked, up to `MaxStretchNM` (30 NM) of track an approach.
3. **A dog-leg** is only for a STAR without a downwind to extend (straight in): off the longest leg ahead, on the side farther from the final approach path. Less than a mile is not worth a turn. Asked for more while its apex is still ahead, the apex moves further out; once past it, a second dog-leg comes only for 2 minutes or more still to lose. With no leg long enough near the end of the STAR, it is vectored out and back from where it is. There is no 360 for spacing.
4. **What is still left** is reported (`Absorption.Left`) and asked for again as the arrival flies on. A delay never sends an arrival to the hold.

The details, with every number, are in [Delay absorption](traffic-decisions-air.md#delay-absorption).

The final part of the approach, the align and join points on the centreline, is never changed.

The turns are the aircraft's own. Every corner of a chain MSFS AI flies (STAR and approach, go-around, the extended downwind, en route and after the SID) is rounded into a fly-by arc of a standard turn: rate one (3°/s), at most `MaxBankDeg` for the airframe (25° jets, 30° turboprops). That is about 1 NM radius at 180 kt and 2 NM at 250 kt for a jet (`StandardBankDeg`). Without it MSFS AI turned at each point, late and hard.

```go
a, err := arrival.AbsorbDelay(entry.Delay) // an ArrivalController flying its STAR
// a.SpeedKts, a.ExtraNM, a.Left (still to lose)
route := arrival.ProcedureRoute()          // the rest of the STAR as flown now, extension included
```

- `PlanAbsorption(delay, starNM, speedKts, minKts)` is the plan on its own, and `StretchLeg(a, b, extraNM, side)` the apex of a dog-leg that makes a leg `extraNM` longer.
- `AbsorbDelay` sends MSFS AI the new waypoints. A later call adds to what was absorbed: the sequencer sees the slower, longer flight and asks only for the rest.
- On the final, or when not flying a STAR, it returns `ErrNotOnProcedure`.

On the airport map, an arrival on its STAR is asked to absorb its delay once the delay reaches 30 s, at most every 90 s, so it has slowed before the delay is looked at again. The log says it as ATC would: "CSA701, number 2, delay 2m10s: 210 kt, +3.2 NM". The Sequence section's 🐢 asks for another minute by hand.

## Holding

Holding is for an emergency, the weather or a closure, never for sequencing: on the airport map an arrival holds when every runway of its airport is closed, or when a controller (the map's ⟳ button, a scenario) tells it to. A delay or a conflict between arrivals is worked with speed and vectors instead ([Holds](traffic-decisions-air.md#holds)). The holding patterns are ours: the simulator's `HOLDING_PATTERN` facility data is unusable, and probing it crashed MSFS 2024.

**The hold.** A `Hold` is a racetrack on a fix: its inbound course, its turn direction (right unless `LeftTurns`), and legs by time.

| Altitude | Leg (`HoldLegTime`) | Speed (`HoldSpeedKts`, Doc 8168) |
|---|---|---|
| up to FL140 | 1 min | 230 kt |
| FL140–FL200 | 1.5 min | 240 kt |
| FL200–FL340 | 1.5 min | 265 kt |
| above | 1.5 min | 280 kt |

The turns are rate one (3°/s, `TurnRadiusNM`).

**The entry.** `Entry(heading)` chooses the ICAO entry from the aircraft's heading to the fix, measured off the inbound course. The sectors are for right turns, mirrored for left:

| Heading off the inbound course | Entry |
|---|---|
| 70° on the non-holding side round to 110° on the holding side | direct |
| the next 70° | teardrop: out 30° off the outbound course, then back in |
| the remaining 110° | parallel: out on the non-holding side, then back through the holding side |

**Flying it.** `Racetrack(alt)` and `EntryPoints(entry, alt)` are the points; MSFS AI flies them as a waypoint chain:
1. The entry and one lap, as a plain chain.
2. Back over the fix, the racetrack alone, sent again with `SIMCONNECT_WAYPOINT_WRAP_TO_FIRST` on its last point, so it circles until released.

**The stack.** `HoldStack` stacks a hold's aircraft at `StepFt` (1000 ft) levels from `BaseFt`, leaving from the bottom:
- `Assign` gives an aircraft the lowest free level;
- `Release` takes one out and returns the new altitudes of those above, which step down.

On an `ArrivalController` flying its STAR:

```go
h, ok := arrival.HoldFix(15)          // the first STAR fix 15 NM or more from the threshold, named after it
entry, err := arrival.EnterHold(h, stack.Assign(callsign))
// … while holding: ProcedureRoute starts at the fix; AbsorbDelay returns ErrHolding
err = arrival.HoldAltitude(6000)      // step down in the stack
err = arrival.LeaveHold()             // on along the STAR from the fix
```

On the airport map, an arrival sent to hold uses the first STAR fix at least 15 NM out, in that fix's stack from 6000 ft, and gets an expected further clearance time. It leaves when told to, or, once the reason has gone (a runway open again), when its sequencer delay is down to a minute; those above step down. The log reads as ATC would, for example "hold at LOMKI, teardrop entry, maintain 7000 ft, expect further clearance 20:52" and "leave the hold at LOMKI, number 3".

## The runway

`traffic.RunwayController` is the tower of one runway. Each time, give it the users of the runway (`RunwayUser`) and it hands out clearances:

- arrivals on final, with the distance to the threshold and the ground speed;
- aircraft on the runway: rolling for take-off, on the landing roll, or crossing;
- departures lined up;
- departures and crossings at the holding points;
- other traffic (`Other`), which is counted but never cleared.

| Clearance | When |
|---|---|
| take-off | the runway is free; the interval after the last departure has run (`DepartureInterval`: wake, same SID); the next arrival is farther than `MinArrivalNM` (4 NM; `MinArrivalLinedUpNM`, 3 NM, for one lined up) and lands later than this departure's runway occupancy plus the landing margin (`Margin`, 30 s, or the time the arrival flies `LandingClearanceNM`, 2 NM, if longer) |
| line up and go | the take-off is clear from the holding point |
| line up and wait | only the interval or the traffic ahead still runs, and the next arrival leaves room |
| cross | the runway is free and the next arrival lands later than `CrossTime` (40 s) plus the margin |

Departures and crossings are first come, first served at the holding points, one on the runway at a time. `Waiting` says why each still waits: "DLH2 on a 3.0 NM final", "1m20s behind QTR1", "number 2 for departure", "DLH2 on the runway". Departures go in the gaps between arrivals, which is mixed-mode use.

A departure the controller works needs `TaxiRequest.HoldForRunway`. Its pushback and taxi go by themselves, but it stops at the line-up, take-off and runway-crossing gates until `ClearToLineUp`, `ClearForTakeoff` and `ClearToCross`. Arrivals stop at crossings with `ArrivalRequest.HoldAtCrossings`.

On the airport map, every airport runway has a controller, fed every second with our traffic and respected other traffic. It clears our departures and crossings and logs it as ATC would ("runway 06, line up and wait", "cleared for take-off", "cross runway 12/30"), with who waits and why. Aircraft spawned with *hold at every clearance* are the user's: the tower counts them but never clears them. `GET /api/runways?icao=` lists each runway's users.

## Going around

The controller also watches the next arrival on short final. When it is `GoAroundAt` (30 s, about 1.2 NM at 140 kt) from the threshold and the runway is not free, it goes on the `GoAround` list with the reason in `Waiting`. The runway is not free when:

- someone is lined up;
- someone is crossing;
- an arrival is still on it after landing;
- other traffic is on it.

A departure already rolling does not count: it is airborne before the arrival arrives.

`ArrivalController.GoAround` releases the injected arrival to MSFS AI. It flies the published missed approach (`ArrivalRequest.MissedApproach`, from `airport.Procedures.MissedApproach`) at its altitude (the highest minimum; a ceiling only where no minimum reaches circuit height and it is no window's top); at LKPR that is straight ahead to 4000 ft for vectors. Without one it flies a circuit instead. Either way it flies round to the join point on the final, where the injected approach takes over again. It joins only from the circuit's last two points: climbing out along the centreline it would otherwise look established at once.

`ApproachSequencer.Rejoin` then sequences it afresh by its new prediction, like a newcomer. It does not keep the place its first approach had, which would push everyone behind it.

On the map the tower sends our arrivals around once per approach ("go around, I say again, go around — CSA1 on the runway") and re-sequences them. The *go around* button does the same by hand.

## Keeping apart

`AirborneSeparation(aircraft, minNM, minFt)` lists every pair of airborne aircraft, closest first, marking those closer than both minima at once: `TerminalSeparationNM` (3), `EnrouteSeparationNM` (5), `VerticalSeparationFt` (1000). `AirborneSeparationFor(aircraft, opts)` takes the minima per pair as `PredictConflicts` does: `TerminalNM` (3 NM) where both are in a terminal area, `MinNM` (5 NM) elsewhere, with the one applied in each pair's `MinNM`. The airport map uses it for its loss log and its conflict watch: 3 NM in the terminal area, 5 NM en route, 5 NM in trail on the landing sequence.

The airport map keeps 5 NM:
- **On final:** its sequencers use `MinSpacingNM` 5, whatever the wake minimum is below it.
- **At the STAR entry:** arrivals appear only 6 NM clear of other aircraft, leaving a mile for the one ahead slowing down.
- **Watched:** a monitor logs every pair under 5 NM and 1000 ft when it starts and when it ends, with its closest distance. `GET /api/separation` returns the closest pairs now and the losses so far.

## Working the approach

A controller can change what the sequencer and the arrivals do:

- `ApproachSequencer.Move(callsign, places)` moves an arrival earlier (negative) or later in the landing order, among those not yet established. It keeps the new place until `Rejoin`. It returns `ErrEstablished` inside `FreezeNM` and `ErrNotSequenced` for an unknown arrival.
- `ArrivalController.DirectToJoin()` sends an arrival straight to the join point on the final, leaving out the rest of its STAR: a shortcut to fill a gap. When the align point is 6 NM or more away, a point halfway along the direct leg is kept, so a delay can still be lost there by speed or a dog-leg; a downwind extended before no longer counts against it. In the World, an arrival on its final still outside `FreezeNM` with a delay is slowed to its final approach speed, and sent around only if the separation minimum would really be lost, as one established is.
- `AbsorbDelay`, `EnterHold`/`LeaveHold` and `GoAround` (above) slow it down, hold it or send it around.

The airport map's **Sequence** section shows each runway's landing sequence, first to land first: wake category, distance still to fly, delay, and what the aircraft is doing. It has controls for each of our arrivals:

- ▲▼: order;
- ⤳: direct to the final;
- 🐢: lose a minute;
- ⟳: hold at the STAR fix;
- ⏵: leave the hold;
- ↺: go around.

These call `POST /api/approach/{icao}/{callsign}/{action}`. With approach staffed, `speed`, `heading` and `descend` also work on an arrival still en route to its STAR entry: flown on its en-route waypoints until the handover there, see [Approach staffed, en route](atc-game.md). The section also shows the tower (who is on or at each runway, and why they wait) and the predicted conflicts with the resolutions given. While it is open, the map draws each final: the extended centreline to 15 NM with a tick every mile, and each arrival within 20 NM at its distance to go. The arrival is green when it keeps its spacing to the one ahead, red when it is short.

In the ATC game the player can work approach too, and spacing on final costs: an arrival within 10 NM of the threshold closer to the one ahead than its spacing loses 25 points.

## Conflicts ahead

`PredictConflicts(aircraft, opts)` flies every airborne pair on as it is now, using its track, ground speed and vertical speed (under 300 fpm counts as level). An aircraft whose route is known (`opts.Route`: the points still ahead, e.g. `RouteAhead(pos, route)`) is flown along it, turning where it turns, and straight on past its end; the map gives the routes of its own arrivals, departures and en-route aircraft. With the altitudes of those points (`opts.Profile`, before `Route`: e.g. `ProfileAhead(pos, route)`, a departure's `ClimbPlan`, an arrival's `ProcedurePlan`) it is flown vertically along them as well: toward the next point's altitude the way it climbs or descends now (one behind it does not turn it back), at its vertical speed now or faster where it must to make it by the point, and level past the last; where no point ahead has an altitude, on at its vertical speed. A holding arrival is predicted at its hold's altitude. `PathClear` checks a direct along the profile as well. A departure levelling off on its SID or an arrival descending on its STAR is predicted so, not climbing or level for ever. It lists the pairs that lose separation within `LookAhead` (5 min, in 10 s `Step`s), soonest first. For each conflict it gives when the minima are first lost (`In`, at `LossNM` and `LossFt`), the closest point (`ClosestNM`, `VerticalFt`, `ClosestIn`) and both altitudes now (`AAltFt`, `BAltFt`). A resolution gives the least vertical distance it keeps from the traffic while within the lateral minimum (`KeepsFt`, 0 when never within it). The lateral minimum is `MinNM` (5 NM). Where both aircraft are in a terminal area it is `TerminalNM` (3 NM): both are at an airport, arriving or departing, and below `TerminalBelowFt` (10000 ft).

`ResolveConflict(c, aircraft, canSteer, opts)` picks the least disturbing change to one of ours. What comes first depends on how the two meet:

- **Crossing** (tracks more than `SameRouteDeg`, 45°, apart): **altitude** first, and a **crossing restriction** before a level-off. A climb or descent toward the other aircraft's level is first given a fix to cross: where its route goes on to the traffic's level plus the vertical minimum and it can make that level by a fix of its route ahead at no more than its rate now, it is told to cross the nearest such fix at or above (below) that level, the climb or descent going on ("cross VOZ at or above 7000 feet", Doc 4444 12.3.2.4 a; `ResolveCross`). It is flown as that altitude at the fix, the points before it raised on the way. Only when no fix will do is the climb or descent stopped as close to the traffic's level as the vertical minimum allows ("stop climb at 9000 feet" under traffic at 10000 ft): the highest level from there down to the next 1000 ft on its way that keeps clear all the look-ahead (the traffic may be descending too), never under 1500 ft above the ground, never turned back. A level aircraft goes 1000 ft, then 2000 ft, up or down (above 10000 ft by the semicircular rule first, odd thousands eastbound), predicted at 1500 fpm. Then a heading, speed last. Our departures get their restriction earlier still, with the take-off clearance ([Take-off clear of the arrivals' ways in](traffic-decisions-air.md#take-off-clear-of-the-arrivals-ways-in)).
- **Same route** (in trail): **speed** first, a tenth, then a fifth, slower or faster (at most 250 kt below 10000 ft). Then a **shortcut** direct to a named fix past the next one (`opts.DirectFixes`, at least `DirectMinNM` 5 NM away and at most `DirectMaxTurnDeg` 60° off the heading) or a **leg extended**: a heading 20°, 30° or 45° off, right before left, and back. Altitude last.

A change is taken only if it keeps the aircraft clear of everyone through the look-ahead, not just of the other of the pair. `canSteer(aircraft, kind)` says which aircraft are ours to move and which changes they can fly. Other traffic is an intruder we avoid, never steer.

`ResolvedRoute(route, aircraft, resolution, lookAhead)` is the rest of a route flown with a change:

- **Speed or level:** applied up to the look-ahead.
- **Heading:** straight out for half the look-ahead, then back to the route's first point beyond it.
- **Direct:** straight to the fix, then the route on from there.

After that the plan resumes.

A departure handed to MSFS AI can be steered the same way. `TaxiController.ClimbPlan(pos)` is the rest of its climb as a route, with altitudes and speeds. `Reroute(route)` sends it a changed one, such as `ResolvedRoute` of that plan.

On the map a watch runs every 5 s at 5 NM, 3 NM in the terminal area. It logs each conflict once ("conflict: THY1463 (3028 ft) and BAW1413 (10000 ft) lose separation in 3m50s at 4.2 NM, 819 ft; closest 4.0 NM, 552 ft in 4m0s") and each resolution with what it keeps ("conflict: level at 3028 ft, keeps 1000 ft from the traffic within the lateral minimum"). It resolves conflicts for our en-route aircraft and our departures handed to MSFS AI. It re-sends their waypoints and says it as ATC would, the centre to en-route aircraft and the departure radar to departures: "CSA1, climb flight level 210, traffic DLH2, 0.8 NM in 2m40s". An aircraft flying a change is not given another until the look-ahead has run. `GET /api/separation` adds `conflicts` and `resolutions`; a resolution has its instruction as spoken in `said` and, for a speed, the speed given in `saidSpeed` (`{"mach"}` or `{"iasKts"}`). Our arrivals and departures near the airport are kept apart by the sequencer and the tower. Aircraft on a player's staffed station are the player's: the watch gives them an alert (`alerts`) instead of a resolution, and resolves for them only as a safety net station's deadline passes ([ATC Game](atc-game.md#staffed-stations)).
