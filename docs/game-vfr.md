---
title: "VFR Challenges"
description: "Build VFR fun flights, circuit training and landing challenges with pkg/vfr: difficulty levels, a route with guidance, circuits, spawns on final or downwind, and the touchdown measured for your score."
order: 3
section: "games"
---

# VFR Challenges

A light aircraft, a few waypoints and a landing to judge: that is a VFR game. `pkg/vfr` gives the generic parts, and the content (tours, landmarks, points) stays the game's. The reference is [VFR Flights](vfr.md).

## Pick a difficulty

`vfr.ParseLevel(name)` reads `fun`, `standard` or `simulation` (anything else is standard). `level.Assists()` gives that level's aids: whether guidance is shown, whether the autopilot may steer, and the radii for reaching a waypoint and passing a point. Apply them and change any field you like:

```go
a := vfr.ParseLevel(settings.Difficulty).Assists()
a.ApplyTo(nav) // the leg switching radius
```

The values per level are in the [table on the reference page](vfr.md#difficulty-levels); they are estimates, so tune them for your game.

## Fly a route

```go
route := vfr.Route{Waypoints: tour} // []vfr.Waypoint: Name, Lat, Lon, AltFt, ICAO
nav := vfr.NewNavigator(route)
// each tick, from the user aircraft's position:
g := nav.Update(vfr.Position{Lat: lat, Lon: lon, AltFt: alt, GSKt: gs, TrackTrue: trk, HeadingTrue: hdg, MagVar: magVar})
// g.BearingMag, g.DistNM, g.XTKNM, g.ETE for a cue; g.Switched when a waypoint was reached; g.Done at the end
```

- **Checkpoints:** `vfr.Passed(prev, cur, point, radiusNM)` (each an `airport.LatLon`; `Position.LatLon()` and `Waypoint.LatLon()` give one) tells whether the aircraft passed a landmark between two samples, and how close. Use the level's `PassRadiusNM`.
- **Help on easy levels:** `vfr.NewAutopilot(controls)` steers the heading bug and selected altitude along the route; `Assists.ApplyToAutopilot` turns it off where the level says so.
- **In the GPS:** `vfr.LoadIntoGPS` writes the route as a .pln and loads it ([Autopilot and GPS](vfr.md#autopilot-and-gps), not verified live).

## Circuits and spawns

`vfr.RunwayFor(layout, "24")` takes a runway from a [pkg/airport layout](airport-layout.md). From it:

- `vfr.Circuit(rwy, vfr.Left, 1000, 1)` gives the circuit's turn points as waypoints: crosswind, downwind, base, final and the threshold. Fly them with the Navigator for circuit training.
- `vfr.OnFinal(rwy, distNM, speedKt)` and `vfr.OnDownwind(rwy, pattern, speedKt)` give a start position, and `vfr.Place(client, spawn, 0)` puts the user aircraft there, airborne. A landing challenge starts in seconds, with no taxi and take-off first.

## Judge the landing

```go
td := vfr.NewTouchdownDetector(rwy)
// each sample, in order:
if td.Feed(sample) == vfr.EventFinal {
    r, _, _ := td.Result()
    // r.RateFPM, r.CentrelineM, r.PastThresholdM, r.OnRunway, r.Bounces …
}
```

`EventTouchdown` comes at the first touch, `EventFinal` once 5 s have passed on the ground, with the bounces counted. How many points a sink rate or a distance from the centreline is worth is the game's choice. For a whole flight judged against common practice, record it and use [`flight.Assess`](game-scoring.md).

## More to add

- Weather and the runway in use: [Weather, Runway in Use & ATIS](nav-weather.md).
- Airspace on the way: [Airspaces](airspace.md) gives the class at a point and checks a route.
- Other VFR traffic in the circuit: [VFR Traffic](traffic-vfr.md), flown by the traffic World.
- A system failure as the twist: [Failures](failures.md).
