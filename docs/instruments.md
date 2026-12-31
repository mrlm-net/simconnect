---
title: "Instrument Feed"
description: "A live feed of the user aircraft's instruments for custom cockpit panels with pkg/instruments: four groups at their own rates, shared requests, per-model overrides."
order: 9
section: "aircraft"
---

# Instrument Feed

`pkg/instruments` streams the user aircraft's instruments for custom cockpit panels, such as a web page that draws the six-pack and the engine gauges. The data comes in four groups. Each group is one data definition and one request, and every subscriber shares it. A group is asked of the simulator only while it has a subscriber. When the last one goes, the feed sends `SIMCONNECT_PERIOD_NEVER`.

```go
f := instruments.New(client, instruments.Options{}) // client: the engine or a manager instance
cancel := f.Subscribe(instruments.Attitude|instruments.Nav, func(fr instruments.Frame) {
	frames <- fr // copy and hand off; never block here
})
defer cancel()

// In the dispatch loop, with every message:
if f.Handle(msg) {
	continue
}
```

On a new connection call `Reset(client)`. When another aircraft is loaded, call `SetProfile(systems.For(aircraft))`. Both define and ask again the groups that have subscribers.

## Groups and rates

Rates are in sim frames, not seconds. `Options.Every` sends a group every this many frames (0 is the default). The SimConnect interval is that number minus one. The Hz figures below assume 60 fps.

| Group | Default | Flags | SimVars |
|---|---|---|---|
| `Attitude` | every 2nd frame (interval 1, ~30 Hz) | `DEFAULT` | ATTITUDE INDICATOR PITCH DEGREES, ATTITUDE INDICATOR BANK DEGREES, HEADING INDICATOR, PLANE HEADING DEGREES MAGNETIC, AIRSPEED INDICATED, VERTICAL SPEED, TURN INDICATOR RATE, TURN COORDINATOR BALL, GENERAL ENG RPM:1 |
| `Altimetry` | every 4th (interval 3, ~15 Hz) | `DEFAULT` | INDICATED ALTITUDE, KOHLSMAN SETTING HG:1 (in inHg and hPa), AIRSPEED TRUE, GROUND VELOCITY, AMBIENT TEMPERATURE, AMBIENT WIND DIRECTION, AMBIENT WIND VELOCITY |
| `Nav` | every 10th (interval 9, ~6 Hz) | `CHANGED` | AUTOPILOT HEADING LOCK DIR, ALTITUDE LOCK VAR, VERTICAL HOLD VAR; NAV OBS, CDI, TOFROM, GSI, HAS GLIDE SLOPE, HAS NAV, HAS DME, DME, ACTIVE FREQUENCY (all :1); COM ACTIVE FREQUENCY:1; TRANSPONDER CODE:1; GPS DRIVES NAV1, GPS WP DESIRED TRACK, GPS WP CROSS TRK, GPS IS ACTIVE WAY POINT, GPS WP NEXT ID (a string), GPS WP DISTANCE; AUTOPILOT MASTER, HEADING LOCK, NAV1 LOCK, APPROACH HOLD, ALTITUDE LOCK, VERTICAL HOLD |
| `Engine` | every 20th (interval 19, ~3 Hz) | `CHANGED` | per engine 1–4: GENERAL ENG RPM, ENG FUEL FLOW GPH, GENERAL ENG OIL TEMPERATURE (°F), GENERAL ENG OIL PRESSURE (psi), GENERAL ENG EXHAUST GAS TEMPERATURE (°F); FUEL LEFT QUANTITY, FUEL RIGHT QUANTITY (gallons), SUCTION PRESSURE (inHg), ELECTRICAL MAIN BUS VOLTAGE, ELECTRICAL BATTERY LOAD, STALL WARNING, OVERSPEED WARNING, NUMBER OF ENGINES |

The `CHANGED` groups are sent only when a value changes. Each new subscriber asks for the group again, so it gets the current state at once. The definition and request IDs are `DefaultBase` (0x8000) to 0x8003, one of each kind per group in the order above. `Options.Base` moves them.

## Frames

A `Frame` is a value: `T` (SIMULATION TIME, seconds), `Group`, and the group's struct (`Attitude`, `Altimetry`, `Nav` or `Engine`). It also has `Values`, the profile's extra values for that group by name. The other groups' structs are empty.

`fr.Has(field)` says whether a field is there. A field is missing when:

- the profile marks it absent;
- the sim's availability var reads 0: NAV HAS NAV:1 for the CDI and TO/FROM, NAV HAS GLIDE SLOPE:1 for the GSI, NAV HAS DME:1 for the DME, GPS IS ACTIVE WAY POINT for the desired track, cross-track, next waypoint ID and distance;
- its engine is past NUMBER OF ENGINES.

A missing field reads 0 (or ""). All other fields of the group are there.

**T is not monotonic.** It goes back after a replay, slew, flight restart or aircraft change. A consumer that interpolates on T should snap to the new frame when T goes backwards or jumps, not interpolate across the gap. In the `CHANGED` groups the time never makes a frame "changed" on its own (its epsilon is the largest float), but it is current in every frame sent.

**Callbacks run on the goroutine that calls `Handle`**, the dispatch loop. Copy the frame and hand it off, through a channel or a buffer with the latest frame. A callback that blocks holds up every message. A callback may `Subscribe` or cancel.

Signs and scales are as SimConnect gives them: the attitude indicator's pitch and bank, the turn coordinator ball (unit `position 128`, −127…127), and NAV CDI and GSI (`number`). The squawk is the code as a number (7000).

## Per-model overrides

A [systems profile](systems.md) can change what a field reads, with the value key `"inst." + field` (`instruments.Pitch.String()` is `"pitch"`, `EngineRPM(2)` is `"eng2Rpm"`):

```json
{
  "name": "My aircraft",
  "match": {"titleContains": ["My aircraft"]},
  "values": {
    "inst.ias": {"vars": ["L:MY_IAS"], "unit": "knots", "scale": 1},
    "inst.navDme": {"note": "no DME fitted"},
    "inst.attitude.vacuum": {"vars": ["L:MY_VACUUM"], "unit": "number"}
  }
}
```

- `"inst.<field>"` with vars: the first var replaces the field's SimVar, in its unit (empty: the default unit), times its scale (0: 1).
- `"inst.<field>"` with no vars: the field is absent, not defined and never in `Has`.
- `"inst.<group>.<name>"` (group `attitude`, `altimetry`, `nav` or `engine`): a value of the model's own in that group's frames, `fr.Values["<name>"]`.

Only the first var, the unit and the scale are used. Combine, TrueAt and AtLeast are not. The systems `Reader` and its `State` skip `"inst."` values. The default profile has none, so stock aircraft read the standard SimVars. Pass the profile in `Options.Profile` or `SetProfile`.

## Checked live

A read-only probe on the stock C172 G1000 (parked cold, 2026-12-31) accepted every SimVar of the four groups with no exception, and the change-only groups (Nav, Engine) did not resend on `SIMULATION TIME` alone. `Every` counts simulator frames: at about 120 frames a second, Attitude's default of every 2nd frame is about 60 a second, so set `Every` for the rate you want.

Still to check in a powered flight:

- The signs of ATTITUDE INDICATOR PITCH/BANK DEGREES (a cold vacuum gyro reads tumbled values).
- TURN COORDINATOR BALL's range (36 read on level ground).
- INDICATED ALTITUDE against PLANE ALTITUDE (1811 ft read beside about 912 ft).
- SUCTION PRESSURE with the engine running (a denormal near 0 read with it off).

ELECTRICAL MAIN BUS VOLTAGE reads 0 V on the C172; its systems profile points `inst.busVolts` at ELECTRICAL BUS VOLTAGE:1.

## See also

- [Aircraft Systems Profiles](systems.md): the profiles and local override files.
- [Request and definition IDs](manager-requests-ids.md#library-default-id-ranges).
