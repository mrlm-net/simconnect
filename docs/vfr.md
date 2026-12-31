---
title: "VFR Flights"
description: "pkg/vfr: a base for VFR fun flights in a light aircraft: user waypoints and guidance along them, passing a point, circuits, spawns on final or downwind, touchdown metrics, the autopilot steered along the route, the route loaded into the GPS."
order: 3
section: "flights"
---

# VFR Flights

`pkg/vfr` is the generic part of a VFR fun flight: where to fly, how far, how well it landed. The content of a flight (tours, landmarks, scores) is the host's. Everything works on values the host passes in, read from the simulator or made up by a demo sim; only the autopilot, the GPS load and the placement talk to the simulator, through small interfaces a test can fake. All types are plain structs with JSON tags.

## Difficulty levels

A `Level` is a difficulty a host lets the player pick: `LevelFun` (`"fun"`), `LevelStandard` (`"standard"`), `LevelSimulation` (`"simulation"`). `ParseLevel` reads one by name and gives standard for anything it does not know. `level.Assists()` gives that level's `Assists`, the aids this package acts on:

| | fun | standard | simulation |
|---|---|---|---|
| `Guidance` (show bearing, distance, cross-track) | on | on | off |
| `APSteer` (the Autopilot may steer) | on | on | off |
| `LegSwitchRadiusNM` (a waypoint is reached within it) | 1.0 | 0.5 | 0.3 |
| `MaxInterceptDeg` (the Autopilot's intercept cap) | 45 | 30 | 30 |
| `PassRadiusNM` (the radius to give `Passed`) | 1.0 | 0.5 | 0.25 |
| `ScoreLeniency` (the share of each deduction `flight.AssessOptions.Leniency` waives) | 0.6 | 0.3 | 0 |

The numbers are estimates. A host can change any field after taking a level's defaults. `assists.ApplyTo(navigator)` sets the leg switching radius, and `assists.ApplyToAutopilot(autopilot)` sets the intercept cap and `Off` (no steering). Scoring stays with the host.

## Route and guidance

A `Route` is `Waypoint`s (`Name`, `Lat`, `Lon`, `AltFt` (0 none), `ICAO` for an airport). A `Navigator` follows it: each tick, `Update(Position)` gives one `Guidance`: the active leg and waypoint, the bearing true and magnetic, the distance, the leg's course and the cross-track distance (positive right of course), the time to go at the ground speed, and `Done` at the end.

```go
n := vfr.NewNavigator(route)
g := n.Update(vfr.Position{Lat: lat, Lon: lon, AltFt: alt, GSKt: gs, TrackTrue: trk, HeadingTrue: hdg, MagVar: magVar})
```

The first leg starts where the aircraft is at the first update; `DirectTo(i, pos)` flies to waypoint i from where the aircraft is. A waypoint is passed, and the next leg begins, when the aircraft is within `ArriveNM` (0.3 NM) of it, or when its distance to go along the leg is at or below the turn anticipation (the lead of a rate-one turn onto the next leg, at most 2 NM). Measured along the leg, abeam the waypoint counts however far off course the aircraft is. The last waypoint is reached abeam or within `ArriveNM`.

`MagVar` is east positive (`calc.TrueToMagnetic`).

## Passing a point

`Passed(prev, cur, point, radiusNM)` takes two successive positions. It returns whether the straight line between them came within `radiusNM` of the point, and how close it came. A fast aircraft between two samples still counts.

## Circuits and spawns

A `Runway` is a runway end as landed on: the landing threshold, heading true, length, width and elevation. `RunwayFor(layout, "24")` makes one from a `pkg/airport` layout.

`Circuit(rwy, vfr.Left, heightFt, widthNM)` (or `CircuitPattern` with a `Pattern`) gives the turn points: `CROSSWIND`, `DOWNWIND`, `BASE`, `FINAL` and the threshold. Defaults: 1000 ft above the runway, 1 NM wide, crosswind 0.5 NM past the far end, final 1 NM. These are estimates of a common light-aircraft circuit, not published values. Base, final and the threshold sit on a 3° path, 50 ft over the threshold (also an estimate).

`OnFinal(rwy, distNM, speedKt)` and `OnDownwind(rwy, pattern, speedKt)` give a `Spawn`: on the extended centreline on that path, or midfield downwind at circuit height. `Place(client, spawn, 0)` writes it as the user aircraft's Initial Position, airborne with `OnGround` 0 and the airspeed (0 the aircraft's cruise speed).

## Touchdown

A `TouchdownDetector` on a runway takes `Sample`s in order: the time, the position, the on-ground flag (or the height above the ground with `ContactAGLFt`), the vertical speed, bank, pitch and speeds. It arms once the aircraft is airborne, so a take-off is not a landing. `Feed` returns `EventTouchdown` at the first touch and `EventFinal` once 5 s have passed on the ground. `Result()` gives the `Touchdown`: the sink rate just before the touch, the distance right of the centreline and past the threshold, whether that was on the runway, the speed, bank and pitch, and `Bounced` / `Bounces` (airborne for 0.25 s or more within 5 s of a touch).

## Runway keeper

`NewRunwayKeeper(runway)` keeps an aircraft rolling on a runway on its centreline, for a take-off roll up to lift-off and a landing rollout after touchdown. Feed `Update` a `KeeperSample` every frame or two (15–30 Hz; a 1 s tick is too slow): the time, position, true heading, ground speed and airspeed, the on-ground flag, the yaw rate if read (else it is taken from the heading change), and the wind. It returns `KeeperControls`: `Rudder` and `Aileron` (−1…1, right positive), `Active`, and `Released` once when it stops steering. It is active only on the ground, on the runway (threshold to far end, within the half width plus 5 m) and from 5 kt; it lets go when airborne, off the runway or slower.

- Rudder: the heading wanted points back at the centreline from an aim point 2 s ahead (at least 30 m, at most 10° off the runway's heading). The rudder is the heading error, damped by the yaw rate, plus a held rudder built up near the centreline against a crosswind's weathervaning. The gains are scaled by speed (authority grows with it), and the rudder moves at most 2 of its full travel a second.
- Aileron: into the wind, in proportion to the crosswind up to 15 kt, full at 10 kt airspeed and none by 55 kt. `NoAileron` leaves it alone.

On Windows, `Send(controls, kc, state)` writes them through `pkg/systems` `Controls` (`AXIS_RUDDER_SET`, `AXIS_AILERONS_SET` by default): while active, centred once on release, nothing otherwise, so the player's controls are left alone. Pedals or a yoke that hold a value fight the writes.

Every gain, speed and limit is an estimate. They were tuned against a simple offline model of a rolling light single, not in the simulator; live tuning for the C172 is open.

## Taxi

`NewTaxi(path, smooth)` drives the user aircraft on the ground along a path of points (the first where the aircraft is): out of a stand, along the taxiways, onto a runway, off it and in. Feed `Update` a `TaxiSample` (time, position, true heading, ground speed, on-ground flag) at about 20 Hz; its filters are per sample, as in the loop it comes from. It returns `TaxiControls`: `Rudder` (−1…1, right positive; the nose wheel follows it), `Throttle` and `Brake` (0…1), and at the end `Done` with `ParkingBrake`. `Done` with a `Reason` is a stop: more than 7 m off the path, off the ground, or asked to move and still for 25 s (throttle closed, full brakes, the parking brake).

- The path is resampled to 1 m and smoothed (3 points either side, then 2), which rounds its corners.
- Speed: planned for each metre of the path before it moves: `Kt` (11 kt by default; `DefaultLineupKt` 7 kt for a line-up), less in bends (from the sharpest turn within 3 m, no less than 3.4 kt), worked backwards from the stop at the end so that no bend and no stop needs more than `Dec` (0.38 m/s²; 0.2 m/s² over the last 4 m). The speed wanted is the plan's about 0.7 s ahead. The throttle follows it with a slow integral; the brake follows how hard the plan slows there (seen a second early) plus any excess speed, softly (at most 0.7, moving 0.2 a second). At the end the throttle closes, the brake builds up gently (to 0.6) to a stop at the planned point, and the parking brake goes on. Set `Kt` and `Dec` before the first `Update`.
- Steering: a pure pursuit of a point 1.5 s ahead (4.5 to 10 m) asks a yaw rate (at most 22°/s); the rudder is that rate over the speed, a damping on the yaw rate's error and a small integral, moving at most 0.7 of its travel a second.

Paths: `TaxiRoute(graph, from, to, maxM, opts)` routes from any point to any point on a `pkg/airport` taxi graph (`BuildGraph(layout)`): the nearest taxi nodes, `Graph.Route` between them, the points themselves at the ends. `LineupPath(runway, lat, lon)` straightens an aircraft at the start of a runway onto the centreline (9 m on at half the offset, 18 m at a tenth, on it at 34 m). `Unkink(path, k, radiusM)` rounds the zigzag of right angles airport data often leaves out of a stand: straight out along the first leg to the taxi line that starts at point `k` (3), and onto it in one curve of 16 m (less when there is no room).

On Windows, `Send(controls, tc, state)` writes them through `pkg/systems` `Controls` (`Rudder`, `Throttle`, `BrakeLeft`, `BrakeRight`, and `ParkingBrake` once at the end; nothing after it). Pedals or a throttle that hold a value fight the writes. To check live: the default profile sends the throttle as `AXIS_THROTTLE_SET` 0…16383, where the reference flight sent `THROTTLE_SET`; if that axis runs −16383…16383, a closed throttle would come out near half.

The steering law, the planned braking, the speed law, the path smoothing and `Unkink` are a port of a live-measured reference flight at LKJI, 2026-12-31, with its numbers as the defaults: a stock C172 taxied out (worst cross-track 0.6 m), lined up (0.5 m), vacated (0.6 m) and taxied to the stand (0.5 m), stopping where planned every time. One field and one type only; other aircraft are not tried. Nothing in it uses an elevation; where a host needs the ground height it takes the aircraft's own (PLANE ALT ABOVE GROUND, GROUND ALTITUDE), never the airport's or a runway's (the LKJI apron lies 12 ft below its runway). The landing roll's braking is not part of it. The tests drive it on the reference's own offline ground model (a bicycle of 1.65 m wheelbase, nose wheel 22° at full rudder).

## Autopilot and GPS

`NewAutopilot(controls)` (Windows only, as `pkg/systems`) takes a `pkg/systems` `Controls` (anything with `SetValue` and `Set`), so each aircraft's profile decides the events: `HEADING_BUG_SET`, `AP_ALT_VAR_SET_ENGLISH`, `AP_HDG_HOLD_ON`, `AP_ALT_HOLD_ON` and `AUTOPILOT_ON` by default. Each tick, `Update(guidance, position, state, now)` moves the heading bug toward the course with an intercept: 30° at 0.5 NM off course or more, less nearer, none on course. It corrects for the wind drift it sees, moves the bug at most 3° a second from the aircraft's heading, and sends it only when it moved a whole degree. It selects the waypoint's altitude (to 100 ft), then engages the master, heading hold and altitude hold if they are off. Not verified live: that the stock Cessna 172's altitude hold climbs or descends to a newly selected altitude.

`LoadIntoGPS(engine, route, path)` writes the route as a VFR .pln (`RoutePLN`, through `nav.PLNPlan.PLN`) and loads it with `FlightPlanLoad`. Not verified live: how the stock aircraft's GPS takes a plan of user points, and a plan that starts or ends at one.
