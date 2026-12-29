---
title: "Weather Operations"
description: "Opt-in real-life weather operations for the traffic: low visibility procedures, runway condition codes, and storm cells the crews deviate round, from the simulator's weather, a script or a seeded generator."
order: 11
section: "traffic"
---

# Weather Operations

The World's traffic can work the weather the way a real unit does: low visibility procedures (LVP) are prepared and declared, the runway's surface is reported as runway condition codes (RWYCC), and crews ask to deviate round storm cells. All of this is **opt-in**. With no weather operations set (`nil`, the default) the traffic behaves exactly as before: low visibility is the old rule (visibility below 550 m or a ceiling below 200 ft, [Weather on final](traffic-separation.md#weather-on-final)), the surface comes from the precipitation, and there are no cells.

```go
import (
	"github.com/mrlm-net/simconnect/pkg/traffic"
	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

err := w.SetWeatherOps(&world.WeatherOps{Mode: traffic.WxFromSim})
ops := w.WeatherOps()     // the config as set; nil when off
now := w.WeatherOpsNow()  // the config, the cells now and each airport's state
```

Numbers marked *estimate* below have no source; the others give the section they come from:

- UK CAA CAP 493 (Manual of Air Traffic Services Part 1), edition 12
- GCAA CAAP 44 (Low Visibility Operations)
- Airbus Safety First #22, "Adverse Weather Operations: Weather Radar"

## Config

| Field | What it does |
|-------|--------------|
| `Mode` | `off` (default: none), `fromSim` (the simulator's visibility and precipitation), `scripted` (the host's values below), `random` (a seeded generator) |
| `Level` | `random` only: `fun`, `standard` (default), `simulation` |
| `Seed` | `random` only: the same seed gives the same weather at an airport |
| `Cells` | storm cells (`traffic.WxCell`: centre, radius, top, drift, intensity); in `random` they are added to the generated ones |
| `RVR` | RVR in metres by runway end (`"LKPR 24"` or `"24"`); takes precedence over the mode's value |
| `CeilingFt` | ceiling by airport |
| `LVP` | `auto` (default, from RVR and ceiling), `on`, `off` |
| `RunwayState` | `traffic.RunwayState` by runway end: the three codes in the direction of use, descriptors, braking |
| `WindShear` | stored for the next step; not used yet |
| `ArrivalRate` | stored for the next step; not used yet |

Every item set takes precedence over the mode's value on its own. A host can use `fromSim` and still script one runway's state.

### HTTP

`GET /api/weather-ops` returns the `WeatherOpsView`. `PUT /api/weather-ops` sets it from a `WeatherOps` JSON body. A body of `null` or `{"mode": "off"}` turns it off. An unknown mode, level or LVP mode, a code outside 0–6, a cell without a radius or a negative RVR is refused with 400, and nothing changes.

```json
{"mode": "scripted", "rvr": {"LKPR 24": 350}, "runwayState": {"24": {"rwycc": [5, 5, 3], "descriptor": ["", "", "slush"]}},
 "cells": [{"center": {"lat": 49.93, "lon": 13.53}, "radiusNM": 4, "topFt": 38000, "moveDirTrue": 60, "moveKts": 15}]}
```

Cells move, and airports are looked at again, at most every 30 s (`traffic.WxMoveEvery`).

## Low visibility procedures

`traffic.LVPTracker` holds an airport's phase: `none`, `preparing`, `inForce`.

| Phase | When | Source |
|-------|------|--------|
| preparing | RVR 1000 m or less, or ceiling 300 ft or less | CAAP 44 §8.4 ("about 1000 m RVR"); the ceiling is an *estimate* |
| in force | RVR 600 m or less, or ceiling 200 ft or less | CAAP 44 §8.4, §11.1 |
| in force → none | RVR 800 m and ceiling 300 ft or better, held 10 minutes | *estimate* (the hold follows CAAP 44 §12.3: safeguards kept through "a temporary improvement") |
| preparing → none | RVR 1500 m and ceiling 500 ft or better, held 10 minutes | *estimate* |

The phase gets worse at once and better only after the hold, so an RVR hovering about 600 m does not switch the procedures on and off. With weather operations set, the phase replaces the 550 m rule:

- **Preparing.** The phase is logged and not announced. Departures taxi to the ILS holding points (CAAP 44 §8.4).
- **In force.** Tower and approach each say once: "All stations, Ruzyne Tower, low visibility procedures in operation" (CAP 493 S2 Ch1 §6B). The spacing on final is at least 6 NM, and arrivals are spawned twice as far apart. The ATIS gets a new letter and says "low visibility procedures in operation" and "RVR runway 24 350 meters".
- **Cancelled.** Tower and approach each say once: "All stations, Ruzyne Tower, low visibility procedures cancelled". The ATIS gets a new letter.

`ApproachConditions` gained `LVPDeclared` and `LVPInForce`. When `LVPDeclared` is set, `LowVisibility()` is `LVPInForce`. When it is not set, the old thresholds apply.

Vehicles are not yet taken off the manoeuvring area; this is only logged.

## Runway condition

`traffic.RunwayState` gives a code for each third of the runway in the direction of use, with the RCAM's descriptors and braking words (CAP 493 S2 Ch7 Table 4):

| RWYCC | Braking action | Example surface |
|-------|----------------|-----------------|
| 6 | — | dry |
| 5 | good | wet, frost, slush or snow up to 3 mm |
| 4 | good to medium | compacted snow below −15 °C |
| 3 | medium | slippery wet, dry or wet snow over compacted snow |
| 2 | medium to poor | standing water, slush |
| 1 | poor | ice |
| 0 | less than poor | wet ice, water on compacted snow |

- `Said("24")` gives "runway 24 condition code 5 5 2, wet, wet, standing water, braking action medium to poor". `Reversed()` gives the other end's view.
- No descriptor ever says "contaminated".
- A change is broadcast on tower ("All stations, …, runway 24 condition code …") and is on the ATIS with a new letter.
- A third at RWYCC 0 closes the runway (`CloseRunway`). The runway reopens when the code is better again or when weather operations are turned off.
- The spacing on final and the runway occupancy use `Surface()`: 6 dry, 5 wet, 4 or less contaminated. That mapping is an *estimate*.
- `fromSim` maps rain to 5 5 5 and snow to 3 3 3 "wet snow" (*estimate*).

## Storm cells

| Number | Value | Source |
|--------|-------|--------|
| Decide to deviate | 40 NM ahead or less | Airbus SF#22 |
| Lateral margin en route | 20 NM | Airbus SF#22 |
| Lateral margin in the terminal area | 5 NM, for a cell within 40 NM of the airport | *estimate* |
| Flown over | 5000 ft or more above its top | Airbus SF#22 |
| Upwind side | preferred unless 1.3× longer | Airbus SF#22 ("less turbulence and hail upwind"); the 1.3 is an *estimate* |
| Clear of weather | within 2 NM of the last point round it | *estimate* |

An arrival or a departure whose route comes within a cell's radius plus margin, 40 NM ahead or less, gets a way round. The way round is planned by tangent points from where the aircraft is to the first fix past the cell that is clear of it. For an arrival this is a fix of its STAR, never one on the final. The crew asks: "CSA1, request deviation left of track for weather". A departure asks instead: "CSA1, request heading 270 for weather".

The controller checks the way round against the other traffic (`PathClear`) and then says one of these:

- "CSA1, deviation left approved, when able proceed direct OKLUK"
- "CSA1, deviation right approved, advise clear of weather"
- "CSA1, unable deviation left due traffic, turn right heading 120, advise clear of weather". This is the other side, given as a heading.

The aircraft flies round (`ArrivalController.DeviateVia`) and rejoins at the fix. The planners, the sequence and the conflict watch read the new route, so they see the path. Shortcuts and absorbing turns leave a deviating aircraft alone. Clear of the cell, the crew says "CSA1, clear of weather, proceeding direct OKLUK". When the fix was not given in the approval, the controller says "CSA1, proceed direct OKLUK".

A cell over the final is only logged; holds for it are the next step. Aircraft flown by a player or staffed at gates, and en-route overflights, do not deviate yet.

### Random weather

`traffic.GenerateWx(seed, level, icao, field, windFrom, windKts)` is deterministic for a seed and an airport. Cells sit 20 to 60 NM out and drift downwind at the wind speed, between 5 and 40 kt. All counts and chances are *estimates*:

| Level | Cells | Radius | Fog | RVR / ceiling when foggy | Runway |
|-------|-------|--------|-----|--------------------------|--------|
| fun | 1 | 3–5 NM | never | — | wet 20 % |
| standard | 2 | 4–8 NM | 20 % | 700–1500 m / 300–800 ft | wet 40 % |
| simulation | 3 | 5–12 NM | 35 % | 200–1200 m / 100–400 ft | wet 50 %, dry snow 10 % |

## Radio

| Function | Said |
|----------|------|
| `LVPBroadcast(pos, station, on)` | "All stations, Ruzyne Tower, low visibility procedures in operation" / "… cancelled" |
| `RunwayConditionBroadcast(pos, station, runway, said)` | "All stations, Ruzyne Tower, runway 24 condition code 5 5 3, …" |
| `RequestDeviation(pos, cs, side)` | "CSA1, request deviation left of track for weather" |
| `RequestWeatherHeading(pos, cs, heading)` | "CSA1, request heading 270 for weather" |
| `DeviationApproved(pos, cs, side, fix)` | "CSA1, deviation left approved, when able proceed direct OKLUK"; read back "Deviating left, when able direct OKLUK, CSA1" |
| `DeviationUnable(pos, cs, asked, turn, heading)` | "CSA1, unable deviation left due traffic, turn right heading 120, advise clear of weather" |
| `WeatherHeading(pos, cs, turn, heading)` | "CSA1, turn left heading 270, advise clear of weather" |
| `ClearOfWeather(pos, cs, fix)` | "CSA1, clear of weather, proceeding direct OKLUK" |
| `WeatherDirect(pos, cs, fix)` | "CSA1, proceed direct OKLUK"; read back "Direct OKLUK, CSA1" |

The ATIS takes the weather operations through `nav.ATISWithOps(func() nav.ATISOps)`. A change of LVP or of a runway's condition makes a new letter; a change of the RVR alone does not.
