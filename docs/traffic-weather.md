---
title: "Weather Operations"
description: "Opt-in real-life weather operations for the traffic: low visibility procedures, runway condition codes, storm cells the crews deviate round, holding for the weather with holding fuel and diversions, from the simulator's weather, a script or a seeded generator."
order: 11
section: "traffic"
---

# Weather Operations

The World's traffic can work the weather the way a real unit does: low visibility procedures (LVP) are prepared and declared, the runway's surface is reported as runway condition codes (RWYCC), crews ask to deviate round storm cells, and arrivals that cannot land hold for the weather, run short of holding fuel and divert. All of this is **opt-in**. With no weather operations set (`nil`, the default) the traffic behaves exactly as before: low visibility is the old rule (visibility below 550 m or a ceiling below 200 ft, [Weather on final](traffic-separation.md#weather-on-final)), the surface comes from the precipitation, there are no cells, and nothing holds for the weather.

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
| `Capabilities` | the lowest approach category by call sign, model, type or `*` (`I`, `II`, `IIIA`, `IIIB`, `IIIC`): [holding for the weather](#holding-for-the-weather) |
| `HoldingFuelMin` | holding fuel in minutes by call sign, model, type or `*`: [holding fuel](#holding-fuel-and-diversions) |
| `DivertIn` | arrivals diverting to us from other airports: [diversions in](#diversions-in) |

Every item set takes precedence over the mode's value on its own. A host can use `fromSim` and still script one runway's state.

### HTTP

`GET /api/weather-ops` returns the `WeatherOpsView`. `PUT /api/weather-ops` sets it from a `WeatherOps` JSON body. A body of `null` or `{"mode": "off"}` turns it off. An unknown mode, level, LVP mode or approach category, a code outside 0–6, a cell without a radius, a negative RVR or holding fuel, or a `divertIn` without `from` is refused with 400, and nothing changes. `POST /api/weather-ops/divert-in` starts [diversions in](#diversions-in).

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

A cell over the field or a final holds the arrivals to it ([holding for the weather](#holding-for-the-weather)). Aircraft flown by a player or staffed at gates, and en-route overflights, do not deviate yet.

### Random weather

`traffic.GenerateWx(seed, level, icao, field, windFrom, windKts)` is deterministic for a seed and an airport. Cells sit 20 to 60 NM out and drift downwind at the wind speed, between 5 and 40 kt. All counts and chances are *estimates*:

| Level | Cells | Radius | Fog | RVR / ceiling when foggy | Runway |
|-------|-------|--------|-----|--------------------------|--------|
| fun | 1 | 3–5 NM | never | — | wet 20 % |
| standard | 2 | 4–8 NM | 20 % | 700–1500 m / 300–800 ft | wet 40 % |
| simulation | 3 | 5–12 NM | 35 % | 200–1200 m / 100–400 ft | wet 50 %, dry snow 10 % |

## Holding for the weather

With weather operations set, an arrival holds for the weather only when something real stops it from landing. It holds when one of these is true:

| Reason | When | Source |
|--------|------|--------|
| `minima` | The RVR of its runway is below its category's minimum: CAT I 550 m, CAT II 300 m, CAT IIIA 175 m, CAT IIIB 50 m, CAT IIIC none | GCAA CAAP 44 (definitions of the precision approach runways) |
| `cell` | A storm cell, with its radius and the 5 NM terminal margin, lies over the field or over the final of its runway (10 NM out) | the margin and the final's length are *estimates* |
| `surface` | Every runway is closed, at least one of them by RWYCC 0 | CAP 493 S2 Ch7 §7.1 |
| `wind` | No open landing end is within 35 kt crosswind and 10 kt tailwind, gusts included | *estimate* (wider than the runway selection's 25 kt and 5 kt) |

The category comes from `Capabilities`. Its key is the call sign, the model title, the ICAO type designator or `*` for every other aircraft. The values are `I`, `II`, `IIIA`, `IIIB` or `IIIC`, and `III` means IIIB. An aircraft not listed is CAT IIIC, so without capabilities nothing ever holds for its minima. Normal weather therefore gives no holds. An aircraft with priority (an emergency) never holds.

```json
{"mode": "scripted", "rvr": {"LKPR 24": 150}, "capabilities": {"A320": "I", "*": "III"}}
```

The arrival elects to hold (CAP 493 S3 Ch1 §17.1), and approach holds it at its STAR's fix:

- "CSA1, RVR below our minima, request holding". For a cell the crew says "request holding for weather", for the wind "wind outside our limits, request holding", and for the surface "request holding for the runway condition".
- The first aircraft holding at the airport is told "CSA1, hold at PR511 as published, climb flight level 120, no traffic delay expected" (§17.2).
- Each one after it is told "…, delay not determined, 2 aircraft holding for weather improvement" (§17.3), with the number already holding.
- No expected approach time is given at this point: the delay is not known (S1 Ch4 §13A, S3 Ch1 §16.2).

| Number | Value | Source |
|--------|-------|--------|
| Holding level | Each aircraft holding for the weather has its own level at the airport, at any fix, 2000 ft or more above our other arrivals there and the levels they appear at. Arrivals still landing pass below the holds, and the level between is kept vacant | §17.5 ("the lowest holding level … kept vacant"); the levels are an *estimate* |
| Weather better | The reason clear for 2 minutes before the first is released | *estimate* |
| Released | From the bottom (§15.4), 3 minutes apart at an airport | *estimate* |
| Expected approach time | Given to those still waiting whose turn is 20 minutes or more away | §16.2 |

Aircraft holding for the weather are out of the landing sequence until they are released, and then take their place in it (§17.4). The other arrivals are therefore not spaced behind them. The conflict watch and the map see them as they fly.

When the weather is better, the crew of the lowest aircraft says "CSA1, request approach" (§17.2: no instruction to leave the hold before the pilot says they intend to land). Approach answers "CSA1, leave PR511, continue the arrival". Setting the config again (a script raising the RVR) keeps the holds, which are then released this way. Turning weather operations off hands them back to the sequence, which releases them as from any hold.

An arrival with no fix to hold at (on its final, flying no STAR) goes on as it is, and this is logged once.

## Holding fuel and diversions

Each aircraft holding for the weather has some minutes of holding fuel: how long it can hold before it must leave for its alternate. The value comes from `HoldingFuelMin` (keyed by call sign, model title, type or `*`), else from `traffic.HoldingFuelMin(seed, callsign, model)`. That gives 30 to 60 minutes, or 45 to 90 for heavies, the same for the same seed (*estimate*). Nothing is worked out per frame: the minutes left are counted from when the hold was given.

| Step | When | Said | Source |
|------|------|------|--------|
| Delay asked | 10 minutes left (*estimate*) | "CSA1, request estimated delay, able to hold 10 more minutes"; approach answers "CSA1, delay not determined, 3 aircraft holding for weather improvement", or "CSA1, expect 12 minutes delay" once the weather is better | S1 Ch4 §10A.1, S3 Ch1 §16.2 |
| Diversion | No holding fuel left and a landable alternate | "CSA1, request diversion to LKTB"; "CSA1, cleared to LKTB, proceed direct", followed by ", LKTB RVR 1500 metres" when the alternate's RVR is known. It flies toward the alternate and is removed out of the area | §10A.1, S3 Ch1 §18.2 (4), (5) |
| Minimum fuel | No holding fuel left and no landable alternate | "CSA1, MINIMUM FUEL"; "CSA1, roger, expect 30 minutes delay" (the delay in minutes, 30 when not determined, *estimate*) | §10A.2, §10A.4, §10A.5 |
| Fuel emergency | After MINIMUM FUEL: a delay over 20 minutes, or its 20 committed minutes gone (*estimate*), and 30 s after the answer at the soonest | "MAYDAY MAYDAY MAYDAY FUEL, Ruzyne Radar, CSA1, request priority landing runway 24"; "CSA1, roger the MAYDAY, squawk 7700, you are number one, runway 24". It gets priority (the emergency path) and leaves the hold at once | §10A.6, §10A.8 |

MINIMUM FUEL means the crew is committed to land here with no diversion left (§10A.2), so it comes only when there is no alternate. The alternate is the nearest airport 30 NM or more away that is not unlandable. An airport is unlandable when it is diverted from (`DivertIn`) or when it is one of ours where nothing lands now (`surface`, `wind`, or a cell on its final in use). `traffic.WxFuelNext` gives the steps.

## Diversions in

When another airport cannot be landed at, its traffic diverts to ours (CAP 493 S3 Ch1 §19). This happens through the config:

```json
{"mode": "scripted", "divertIn": {"from": ["LKKV"], "to": "LKPR", "count": 3, "windowMin": 30, "types": ["A320", "B738"]}}
```

It can also be started at any time with `World.DivertIn(to, from, count, window)` or `POST /api/weather-ops/divert-in {"to", "from", "count", "windowMin"}`. That call is refused with weather operations off and is kept through a new config.

- Count defaults to 3 (at most 12), the window to 30 minutes, and the types to A320, B738 and E190. The first flight comes 2 minutes after the plan, the others spread over the window. The call signs are seeded.
- Each flight appears on the STAR of the runway in use that is nearest the airport it comes from. Its first call is "Ruzyne Radar, KLM 480, flight level 100, diverting to LKPR due weather at LKKV". It is then sequenced and lands as any other arrival. The aerodrome operator being told is logged (§19.1).
- The airports diverted from are never an alternate.

## Weather operations now

`WeatherOpsNow()` (`GET /api/weather-ops`) adds:

| Field | What it holds |
|-------|---------------|
| `holds` | For each aircraft holding for the weather: `callsign`, `icao`, `runway`, `reason`, `fix`, `since`, `fuelLeftMin`, `fuel` (`holding`, `delayAsked`, `minimumFuel`, `maydayFuel`, `diverting`), `eat`, `alternate` |
| `divertIns` | The diversions coming in: `callsign`, `from`, `to`, `type`, `due`, `spawned`, `error` |
| `airports.<ICAO>.unlandable` | What keeps every arrival from landing on the runway in use: `surface`, `wind`, `cell`, or empty |
| `airports.<ICAO>.cellOver` | By landing end, the cell over the field or its final |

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
| `RequestWeatherHold(pos, cs, why)` | "CSA1, RVR below our minima, request holding" |
| `WeatherHold(cs, fix, entry, altFt, fromFt, holding, ta)` | "CSA1, hold at PR511 as published, climb flight level 120, no traffic delay expected"; "…, delay not determined, 2 aircraft holding for weather improvement" |
| `RequestDelay(pos, cs, leftMin)` | "CSA1, request estimated delay, able to hold 10 more minutes" |
| `DelayEstimate(cs, delayMin, holding, eat)` | "CSA1, delay not determined, 3 aircraft holding for weather improvement"; "CSA1, expect 25 minutes delay, expected approach time 1432" |
| `MinimumFuel(pos, cs)` / `MinimumFuelAck(cs, delayMin)` | "CSA1, MINIMUM FUEL"; "CSA1, roger, expect 30 minutes delay" |
| `MaydayFuel(pos, station, cs, runway)` | "MAYDAY MAYDAY MAYDAY FUEL, Ruzyne Radar, CSA1, request priority landing runway 24" |
| `RequestDiversion(pos, cs, alternate)` / `WeatherDivert(cs, icao, alternate, altWx)` | "CSA1, request diversion to LKTB"; "CSA1, cleared to LKTB, proceed direct, LKTB RVR 1500 metres" |
| `WeatherApproach(pos, cs)` | "CSA1, request approach" |
| `ApproachTime(cs, eat)` | "CSA1, expected approach time 1432" |
| `DivertingInSaid(to, from)` | "diverting to LKPR due weather at LKKV", on the first call |

The ATIS takes the weather operations through `nav.ATISWithOps(func() nav.ATISOps)`. A change of LVP or of a runway's condition makes a new letter; a change of the RVR alone does not.
