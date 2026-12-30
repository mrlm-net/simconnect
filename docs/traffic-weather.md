---
title: "Weather Operations"
description: "Opt-in real-life weather operations for the traffic: low visibility procedures, runway condition codes, storm cells the crews deviate round, holding for the weather with holding fuel and diversions, from the simulator's weather, a script or a seeded generator; and ground disruptions: runway inspections, debris, birds and returns to stand."
order: 11
section: "traffic"
---

# Weather Operations

The World's traffic can work the weather the way a real unit does: low visibility procedures (LVP) are prepared and declared, the runway's surface is reported as runway condition codes (RWYCC), crews ask to deviate round storm cells, arrivals that cannot land hold for the weather, run short of holding fuel and divert, and wind shear is reported, relayed and gone around from. All of this is **opt-in**. With no weather operations set (`nil`, the default) the traffic behaves exactly as before: low visibility is the old rule (visibility below 550 m or a ceiling below 200 ft, [Weather on final](traffic-separation.md#weather-on-final)), the surface comes from the precipitation, there are no cells, nothing holds for the weather, and there is no wind shear.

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
- UK CAA CAP 413 (Radiotelephony Manual), edition 24, for the [ground disruptions](#ground-disruptions)' words
- EUROCONTROL ATFCM Users Manual, edition Wave 2.6, §9.2, for a [return to stand](#return-to-stand) ending its departure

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
| `WindShear` | wind shear on a final by runway end (`"24"` or `"LKPR 24"`), there while set: [wind shear](#wind-shear-and-gusts) |
| `ArrivalRate` | stored for the next step; not used yet |
| `Capabilities` | the lowest approach category by call sign, model, type or `*` (`I`, `II`, `IIIA`, `IIIB`, `IIIC`): [holding for the weather](#holding-for-the-weather) |
| `HoldingFuelMin` | holding fuel in minutes by call sign, model, type or `*`: [holding fuel](#holding-fuel-and-diversions) |
| `DivertIn` | arrivals diverting to us from other airports: [diversions in](#diversions-in) |

Every item set takes precedence over the mode's value on its own. A host can use `fromSim` and still script one runway's state.

### HTTP

`GET /api/weather-ops` returns the `WeatherOpsView`. `PUT /api/weather-ops` sets it from a `WeatherOps` JSON body. A body of `null` or `{"mode": "off"}` turns it off. An unknown mode, level, LVP mode or approach category, a code outside 0–6, a cell without a radius, a negative RVR or holding fuel, a `windShear` without a runway, or a `divertIn` without `from` is refused with 400, and nothing changes. `POST /api/weather-ops/divert-in` starts [diversions in](#diversions-in). `POST /api/weather-ops/windshear` makes a [wind-shear report](#wind-shear-and-gusts).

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

## Wind shear and gusts

Wind shear on a final is there when one of these is true. The host set it with `WindShear` (`traffic.WxShear` {`runway` `"24"` or `"LKPR 24"`, `lossKts`, `atFt`}), and it stays while set. The generator made it in `random` (fun never, standard 15%, simulation 30% of the seeds; a loss of 10–25 kt at 200–800 ft, on the finals in use; estimates). The simulator's gusts are 15 kt or more above the mean wind in `fromSim` (estimate). Or a crew reported it in the last 20 minutes (`traffic.WxShearReportFor`; CAP 493 gives no time, so this is an estimate). Low-level wind shear lies between the surface and about 1,500 ft (UK CAA CAP 493 S2 Ch4 §1.2).

- **Reports** (§5.3) give the warning, the height, the time and the effect: "Ruzyne Tower, CSA1, windshear on final runway 24 at 1432, loss of 20 knots at 500 feet". A crew that goes around for wind shear reports it 40 s after its go-around call (estimate; §3.2: the workload first). The host can report one with `World.ReportWindShear(icao, traffic.WxShear)` or `POST /api/weather-ops/windshear {"icao", "runway", "lossKts", "atFt", "type", "departure"}`. That call is refused with weather operations off. A shear set in `WindShear` is reported once when set, and again while it is set whenever no report stands.
- **Relay** (§5.2): the tower tells every later arrival and departure of that runway once, just before its landing or take-off clearance: "EZY12, windshear warning, A320 reported windshear on final runway 24 at 1432, loss of 20 knots at 500 feet". The reporting crew is not told its own. Nothing is said on a staffed tower (the player says it) or at a field without a tower.
- **ATIS** (§6.1): "windshear reported on final runway 24" (or "on climb-out runway 24") while a report stands, with a new letter when it comes and when it goes.
- **Go-arounds**: an arrival cleared to land on a final with wind shear goes around for it with a chance judged once per approach: fun 10%, standard 25%, simulation 40% (`traffic.WxShearGoAroundShare`; estimates). The roll is seeded by `Seed`, the call sign and the approach (`traffic.WxShearGoesAround`), and an aircraft does this once at most. It says "CSA1, going around, windshear". A crew may climb above the missed approach altitude (§4.2, §5.1), so its climb straight ahead is planned 1000 ft above the go-around level (`traffic.WxShearOvershootFt`; estimate), back down to that level from the turn. The rejoin is planned with the higher climb, so the others are levelled above it and the conflict watch stays silent. `ArrivalController.SetGoAroundOvershootFt` sets this for the next go-around only, over a director/actuator link too.
- **Runway**: 2 wind-shear go-arounds on one landing end within 20 minutes (`traffic.WxShearChangeAfter`, `WxShearChangeWithin`; estimates) move the runway in use to another end, if one is open, within the airport's wind limits with gusts included, and free of shear. Wind shear is a factor in choosing the runway (CAP 493 S2 Ch1 §23A.4). The change goes through the runway in use, as `World.UseRunway` does. Back by the wind once the end it left has had no shear and no report standing. It never overrides a runway the host chose, and the runway selection limits stay as they are. With no end that suits, the runway stays and this is logged once.
- **Tailwind** (S2 Ch1 §24.2): an aircraft with a tailwind component of 3 kt or more on its runway, gusts included (`traffic.WxTailwindSaidKts`; estimate), is told once. Arrivals hear it at the approach check-in, or at the tower's if their runway changed on the way. Departures hear it at the tower check-in. The words are "CSA1, tailwind 4 knots, report your intentions?". The crew answers "CSA1, we can accept runway 06" (estimate: CAP 493 gives no answer).
- **Gusts**: an arrival's approach speed gets half the gust factor (gust minus mean wind), whole knots, at most 10 kt (`traffic.WxGustAdd`; estimate), added when it appears. This is logged as "gusts 12/30 kt: approach speed +9 kt". The sequencer and the tower space it at that speed (its final speed with the additive), and one not yet appeared at now's.

None of this happens with weather operations off.

## Ground disruptions

Besides the weather, a runway stops for a while when it has to be inspected or when birds are on it, and a departure taxiing out may have to go back to a stand. These disruptions have a config of their own, `GroundOps`, and are just as **opt-in**. With none set (`nil`, or `mode` `off`) nothing below happens: a rejected take-off is not inspected, no vehicle talks and no runway is held.

```go
err := w.SetGroundOps(&world.GroundOps{Mode: traffic.GroundScripted})
ops := w.GroundOps()     // the config as set; nil when off
now := w.GroundOpsNow()  // the config, what is under way, what is still to come
err = w.ReportGround(traffic.GroundEvent{Kind: traffic.GroundBirds, ICAO: "LKPR", Side: "north"})
```

| Field | What it does |
|-------|--------------|
| `Mode` | `off` (default: none), `scripted` (the events below, the API and the rejected take-offs), `random` (scripted, plus debris, birds and returns to stand generated at each airport) |
| `Level` | `fun`, `standard` (default), `simulation`: the numbers in the table below |
| `Seed` | the generated events and the inspections' draws: the same seed, the same events |
| `AfterReject` | inspect the runway after a take-off rejected on its roll; default on |
| `InspectionMin`, `DebrisExtraMin` | minutes on the runway, and more when debris is found; 0 the level's |
| `DebrisShare` | the share of inspections after a reject that find debris; unset the level's |
| `DebrisPerHour`, `BirdsPerHour`, `ReturnsPerHour` | `random`: events generated at each airport an hour; unset the level's |
| `BirdsMin`, `DispersalMin` | how long a flock's caution stands, and how long the runway is held for the dispersal (0 none); unset the level's |
| `Events` | the host's own `traffic.GroundEvent`s: `kind` (`inspection`, `debris` or `fod`, `birds`, `return`), `icao`, `runway` (`"24"` or `"06/24"`; empty the runway in use), `atMin` (minutes after the config is set), `side` (birds: `"north"`; empty, one drawn), `debris` (an inspection that finds debris), `tail` (return: the departure; empty, one drawn) |

`GET /api/ground-ops` returns the `GroundOpsView`, `PUT /api/ground-ops` sets it from a `GroundOps` body (`null` or `{"mode": "off"}` turns it off), and `POST /api/ground-ops/event` starts one now (`World.ReportGround`). An unknown mode, level or kind, a negative number, a `debrisShare` above 1 or an event without an airport is refused with 400 and nothing changes. An event is refused with the ground disruptions off. Turned off, every runway held for them is released. A runway the host held already (`HoldRunway`) is never released by them.

The runway is **held** the way `HoldRunway` holds it ([The runway in use](traffic-world.md#the-runway-in-use)). There is no line-up, take-off or landing on it, ours on a final within 4 NM go around, crossings go on, and it stays the runway in use. An airport without a tower has none of these disruptions. Nothing is said on the radio while the vehicles' radio is off or a player staffs the tower, but the timings are the same.

### Runway inspection

UK CAA CAP 493 S2 Ch1 §30.2: after any incident or suspected incident on a runway with a tyre failure, an aircraft structural failure or a turbine engine's malfunction, "the runway is to be inspected before any other aircraft are allowed to use it". A rejected take-off's cause is not modelled, so every take-off rejected on its roll is taken as one (the project's reading). This covers the crews' own rejects and those the tower or the host orders. A take-off cancelled before its roll is not.

1. The runway is held from the reject (or the debris report). A departure cleared for take-off and not yet rolling has its clearance cancelled: "CSA1, hold position, cancel take-off, I say again, cancel take-off".
2. Once none of ours has been on the runway for 45 s (`traffic.GroundInspectAfter`; estimate: the vehicle's drive to the holding point), the inspection vehicle calls the tower (CAP 413 §4.133): "Checker 1, holding point A request enter runway 24 for surface inspection". The tower answers "Checker 1, via holding point A enter runway 24, report vacated", read back "Via holding point A enter runway 24, wilco, Checker 1". The holding point is the named entry nearest the threshold of the end in use (the data names entry taxiways, not holding points). With none named, the words leave it out.
3. Debris found adds `DebrisExtraMin`: "Checker 1, debris on runway 24, removing", and the tower says "Checker 1, roger" (the words are an *estimate*: CAP 413 has none).
4. After the inspection: "Checker 1, runway 24 vacated", and the tower says "Checker 1" (CAP 413 §4.134). The hold ends, and the departures and arrivals are cleared again in turn.

The vehicle is on the radio and in `GroundOpsNow()`, not drawn in the simulator. Two inspections at one airport are Checker 1 and Checker 2. The call signs are CAP 413's examples.

### Debris

Debris (FOD) reported on a runway is said "Ops 1, debris on runway 24" (*estimate*) and answered "Ops 1, roger". The runway is held and inspected, and the inspection finds it. Ours rolling on it below 80 kt are told "CSA1, stop immediately, CSA1, stop immediately" (CAP 413 §4.40; CAP 493 S2 Ch1 §16.2) and reject. One rolling at 80 kt or more goes on: above about 80 kt a take-off clearance "should normally only be cancelled if there is a serious risk of collision … or if substantial debris is observed or reported on the runway in a location likely to result in damage to the aircraft" (CAP 493 S2 Ch1 §16.4, `traffic.GroundTakeoffCancelKts`). A report says nothing of the debris's size, so it is not taken as substantial (the project's reading).

### Birds

A flock by a runway is reported by a driver (CAP 413 §4.140): "Ops 1, large flock of birds on grass north of runway 24", and the tower says "Ops 1, roger". The side is set, or drawn to the runway's left or right. Bird formations near the runway are essential aerodrome information (CAP 493 S2 Ch1, "Essential Aerodrome Information" item (8)). Each departure and arrival of that runway is told once, just before its take-off or landing clearance (CAP 413 §4.69's example): "CSA1, caution large flock of birds north of runway 24". The caution is not read back. Nothing is said on a staffed tower or to an aircraft the user clears. The dispersal holds the runway for `DispersalMin` from the report (*estimate*). A caution given while the dispersal is on adds ", bird dispersal in progress" (*estimate* wording; item (8) asks for "the extent of any bird dispersal action being carried out").

### Return to stand

A departure of ours taxiing out asks to go back to a stand: "CSA1, request return to stand, technical problem" (the words are an *estimate*: no source read has them; the reason is not modelled). Only a departure pushed back and waiting to taxi, or taxiing (not holding short), worked by a position no player staffs and not cleared by the user, may. With `tail` empty one of those is drawn (`traffic.GroundReturnPick`, seeded).

1. Its way back is planned first (`traffic.PlanReturn`): from the taxiway edge it is on, onward, to its own stand if that is free, else the nearest free stand that fits with a way to it. A way that turns back on itself (a turn on the spot), or crosses the runway it was to leave from (on towards its holding point, the way back would enter it), is not one. With none, nothing is said and the departure goes on (logged).
2. The position working it answers "CSA1, hold position" (taxiing) and the aircraft stops.
3. Standing, its departure's controller lets it go where it stands (`TaxiController.Release`, state `released`), and an arrival's takes it on there (`traffic.ArrivalRequest.Ground`): the same aircraft, call sign and squawk, still under the injector. Nothing moves at the switch.
4. After the usual dwell ground clears it as an arrival off the runway is cleared: "CSA1, taxi to stand B12 via A, F". Runways on the way back are crossings, its own too. It parks and stands there.

Its departure ends there. What the departure sequence and the conflict watch remember of it is dropped, as an airport's departure planning drops a flight that "after having started taxi … returned back to stand" (EUROCONTROL ATFCM Users Manual §9.2, C-DPI reason RETURNTOSTAND). Another departure takes its place in the sequence. A return not handed on 3 minutes after the hold (still rolling, its tug still with it) is given up: "CSA1, continue taxi", and its departure goes on. Turned off, a return not handed on yet is dropped the same way. A scheduled flight's manager is not told (its flight shows taxiing until the schedule takes it out). Not with a remote actuator: only the local simulator can hand an aircraft on.

### Numbers by level

All are *estimates*: no source read gives how long an inspection takes or how often debris, birds and returns to stand are met.

| | fun | standard | simulation |
|---|---|---|---|
| Inspection | 3 min | 5 min | 8 min |
| Debris found: more | 2 min | 4 min | 6 min |
| Inspections after a reject finding debris | 0 | 20% | 35% |
| Debris reports an hour (`random`) | 0 | 0.1 | 0.25 |
| Flocks an hour (`random`) | 0.2 | 0.3 | 0.5 |
| Returns to stand an hour (`random`) | 0 | 0.05 | 0.1 |
| A flock's caution stands | 15 min | 20 min | 30 min |
| Dispersal: runway held | none | 1 min | 2 min |

In `random` each airport's events are planned an hour at a time from when the config was set, one draw a minute (`traffic.GenerateGround`; the returns `traffic.GenerateReturns`, a stream of their own). An hour planned late, for an airport that has only just got traffic of ours, leaves out the events already past.

### Ground disruptions now

`GroundOpsNow()` (`GET /api/ground-ops`) holds the config and:

| Field | What it holds |
|-------|---------------|
| `inspections` | Under way: `icao`, `runway`, `end`, `vehicle`, `reason`, `phase` (`waiting`, `asked`, `on runway`, `vacating`), `debrisFound`, `since`, `entered`, `until` |
| `birds` | The flocks: `icao`, `runway`, `end`, `side`, `since`, `until`, `dispersalUntil` |
| `pending` | The events still to come, with `at` |
| `recent` | The last 10 inspections ended, `vacated` when |
| `returns` | Returns to stand under way: `icao`, `tail`, `reason`, `phase` (`asked`, `holding`), `since` |
| `recentReturns` | The last 10 ended: `phase` `returned` (with its `stand`) or `given up`, `done` when |

Not yet: the approach does not delay arrivals for a held runway (those reaching 4 NM go around), the ATIS does not mention birds, and there are no tows.

## Weather operations now

`WeatherOpsNow()` (`GET /api/weather-ops`) adds:

| Field | What it holds |
|-------|---------------|
| `holds` | For each aircraft holding for the weather: `callsign`, `icao`, `runway`, `reason`, `fix`, `since`, `fuelLeftMin`, `fuel` (`holding`, `delayAsked`, `minimumFuel`, `maydayFuel`, `diverting`), `eat`, `alternate` |
| `divertIns` | The diversions coming in: `callsign`, `from`, `to`, `type`, `due`, `spawned`, `error` |
| `airports.<ICAO>.unlandable` | What keeps every arrival from landing on the runway in use: `surface`, `wind`, `cell`, or empty |
| `airports.<ICAO>.cellOver` | By landing end, the cell over the field or its final |
| `windShearNow` | The wind-shear reports standing: `icao`, `runway`, `lossKts`, `atFt`, `text`, `at`, `type`, `departure`, `until` |
| `airports.<ICAO>.shearOn` | By landing end, the wind shear there now: set, generated, from the gusts, or reported |
| `airports.<ICAO>.shearGoArounds` | The wind-shear go-arounds there |
| `airports.<ICAO>.shearMovedTo` | The end the arrivals were moved to for it, or empty |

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
| `WindShearReport(pos, station, cs, shear)` | "Ruzyne Tower, CSA1, windshear on final runway 24 at 1432, loss of 20 knots at 500 feet" |
| `WindShearWarning(pos, cs, shear)` | "EZY12, windshear warning, A320 reported windshear on final runway 24 at 1432, loss of 20 knots at 500 feet" |
| `TailwindIntentions(pos, cs, kts)` | "CSA1, tailwind 4 knots, report your intentions?"; with 0 "CSA1, caution tailwind, report your intentions?" |
| `TailwindAccept(pos, cs, runway)` | "CSA1, we can accept runway 06" |
| `GoingAroundFor(cs, "windshear")` | "CSA1, going around, windshear" |
| `InspectionRequest(vehicle, hold, runway)` | "Checker 1, holding point A request enter runway 24 for surface inspection" (CAP 413 §4.133) |
| `InspectionEnter(vehicle, hold, runway)` / `InspectionEnterReadback(…)` | "Checker 1, via holding point A enter runway 24, report vacated"; "Via holding point A enter runway 24, wilco, Checker 1" (§4.133) |
| `DebrisFound(vehicle, runway)` | "Checker 1, debris on runway 24, removing" (*estimate*) |
| `DebrisReport(vehicle, runway)` | "Ops 1, debris on runway 24" (*estimate*) |
| `VehicleRunwayVacated(vehicle, runway)` | "Checker 1, runway 24 vacated" (§4.134) |
| `VehicleAck(vehicle, bare)` | "Ops 1, roger" (§4.139); bare "Checker 1" (§4.134) |
| `BirdReport(vehicle, side, runway)` | "Ops 1, large flock of birds on grass north of runway 24" (§4.140) |
| `BirdCaution(pos, cs, side, runway, dispersal)` | "CSA1, caution large flock of birds north of runway 24" (§4.69); dispersal adds ", bird dispersal in progress" (*estimate*) |
| `RequestReturnToStand(pos, cs)` | "CSA1, request return to stand, technical problem" (*estimate*) |

The ATIS takes the weather operations through `nav.ATISWithOps(func() nav.ATISOps)`. A change of LVP, of a runway's condition or of the wind shear reported makes a new letter; a change of the RVR alone does not.
