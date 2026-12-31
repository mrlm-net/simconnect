---
title: "Violations"
description: "Opt-in errors by the AI traffic for a controller to catch, and the user aircraft's violations reported as events for scoring."
order: 11.7
section: "traffic"
---

# Violations

Violations come in two parts:

- **AI errors.** Our traffic sometimes makes a mistake, and a controller has to catch it:
  - a runway incursion at a holding point
  - a level bust
  - a wrong turn on the taxi route
  - a VFR flight in the control zone without a clearance
  - a wrong or missed readback

  Each error is seen the way a controller sees it (where the aircraft is, its level), reported as an event, and put right in the words of CAP 413. The crew then complies.
- **Player violations.** The user aircraft's own violations are reported as events for an app to score:
  - controlled airspace without a clearance
  - off the cleared level
  - over the speed limit
  - on a runway or past its holding point without a clearance
  - across a lit stop bar
  - off the taxi route

  The World says nothing to the user aircraft.

Violations are **opt-in**. With none set (`nil`, the default) or mode `off`, the traffic behaves exactly as without them.

```go
err := w.SetViolationOps(&world.ViolationOps{Mode: traffic.ViolationsRandom, Level: traffic.WxStandard, Seed: 7})
w.SetPlayerATC(world.PlayerATC{Rules: "IFR", AirspaceCleared: true, ClearedFL: 120})
events := w.Violations(0)  // every event kept, oldest first; Violations(id) the newer ones
now := w.ViolationOpsNow() // the config, the shares in force, the checks, the events
```

Numbers marked *estimate* below have no source. The others give the section they come from. These are the sources:

- UK CAA CAP 493, Manual of Air Traffic Services Part 1
- UK CAA CAP 413, Radiotelephony Manual

## Safety: no collision is ever forced

Each error is made only where nobody can be met:

- **Incursion.** The crew rolls past the holding point's line and stops short of the runway strip: half the runway width, plus 10 m, plus `IncursionRunwayClearM` (25 m, *estimate*) from the centreline. It never creeps where traffic is on its way onto the runway, or at a runway it crosses. The tower clears nobody onto the runway, the crew included, until it has said "hold position". From there the crew lines up along the same path, with no jump.
- **Level bust.** It happens only when nobody is within 10 NM and 1000 ft of the levels it would pass (*estimate*).
- **Wrong turn.** The wrong turn goes onto a taxiway with a way on to the same runway. It crosses no runway the route did not cross, and comes before any holding point ahead.
- **Infringement.** The VFR arrival flies its usual approach. It only makes its first call late.

## Config

| Field | What it does |
|-------|--------------|
| `Mode` | `off` (the default: none), `scripted` (only what the host sets), or `random` (the AI errors at the level's shares, with the host's settings on top) |
| `Level` | `random` only: `fun`, `standard` (the default), or `simulation` |
| `Seed` | The same seed gives the same draws |
| `Errors` | By kind (`traffic.AIErrorKinds`): `Off`, `Share` (0 to 1), `Flights` (call signs that make the error at their first chance), `Meters` (how far an incursion goes past the line), `Feet` (a bust's overshoot), and `SelfCorrectSec` (on a player's station, the crew finds its own error this long after; below 0, never) |
| `Player` | The user aircraft's checks. `nil` means all on with the defaults. `Off` lists checks to skip. The thresholds are below |

Each flight has one chance of each AI error. A flight makes each kind at most once.

### AI error shares (*estimates*)

| Kind | fun | standard | simulation |
|------|-----|----------|------------|
| `runway_incursion` | 0.01 | 0.02 | 0.04 |
| `level_bust` | 0.01 | 0.02 | 0.04 |
| `wrong_turn` | 0.01 | 0.03 | 0.05 |
| `airspace_infringement` | 0.02 | 0.05 | 0.10 |
| `readback_error` | 0.005 | 0.01 | 0.02 |
| `missed_readback` | 0.002 | 0.005 | 0.01 |

## AI errors

| Error | Seen when | The controller says | Source |
|-------|-----------|---------------------|--------|
| Runway incursion | The nose gear is more than 2 m past the holding point's line (*estimate*) | Tower: "CSA1, hold position" (urgent, said at once); it clears the crew onto the runway later | CAP 493 S2 Ch1 §10C.1–10C.2 (the definition); CAP 413 Ch2 §2.69 example ("G-CD, hold position") |
| Level bust | More than 200 ft above the level cleared. The overshoot is 500 ft (*estimate*) | Departure: "CSA1, confirm level, cleared level is flight level 240"; the crew reads the level back and levels back there | CAP 493 S1 Ch6 §10C.1 (1); CAP 413 Ch5 §5.8 Table 2 ("Confirm (level)"); CAP 493 S1 Ch6 §5C |
| Wrong turn | More than 25 m off the route it was cleared along (*estimate*) | Ground gives the route on from where it is ("taxi to and hold short of runway 24 via Z, T, A"), read back in full. The words "wrong turn" are not said (*estimate*: no source read words it) | CAP 413 §2.69 (1) |
| Airspace infringement | A VFR arrival has been silent in controlled airspace (classes A–D) for 30 s (*estimate*) | Tower: "OKABC, caution, traffic believed to be you in the Ruzyne control zone without clearance, confirm intentions"; the crew answers with the call it should have made | CAP 413 Ch5 §5.48 ("in" for "approaching" and "without clearance" are an *estimate*); CAP 493 S1 Ch2 §2.5 |
| Readback error | A number the controller checks (squawk, frequency, heading, level, speed) is read back wrong | "CSA1, negative, squawk 4521", then the right readback | CAP 413 §2.71 |
| Missed readback | No readback 8 s after the clearance (*estimate*) | "CSA1, read back", then the readback | CAP 413 §2.69 ("If a readback is not received the pilot/driver will be instructed to do so") |

**On staffed stations** ([ATC Game](atc-game.md)), an error on a station a player works is left to the player to catch. The event has `Controller: "player"` and the World's ATC says nothing. The existing safety net still works as before. The crew finds a bust, or makes its late call, `SelfCorrectSec` later (90 s, *estimate*). A missed readback then comes 20 s late (*estimate*) without a request, and a wrong readback stands.

## Player violations

`SetPlayerATC` (and `PUT /api/violations/player`) tells the World what the host's ATC has cleared the user aircraft to:

- `Rules`
- `AirspaceCleared`
- `ClearedAltFt` or `ClearedFL`
- `SpeedExempt`
- `IASKts` (the simulator's indicated airspeed, kept 10 s)
- `TaxiICAO` and `TaxiRoute`

Runway clearances come from `ClearPlayer`, as for the traffic around the user aircraft.

| Kind | Reported when | Default threshold | Source |
|------|---------------|-------------------|--------|
| `airspace_infringement` | Airborne in a class of `Classes` (A, B, C, D) without `AirspaceCleared` or a runway clearance. Reported once each time it enters | — | CAP 493 S1 Ch2 §2.5, Table 2 |
| `level_bust` | Having reached its cleared level, or after passing it from the other side, it is more than `LevelBustFt` off for `LevelBustSec`. A flight level is checked as pressure altitude (27 ft per hPa from the QNH, *estimate*) | 200 ft; 3 s (*estimate*, after the three successive readouts of §10C.1 (4)) | CAP 493 S1 Ch6 §10C.1 (1), (4) |
| `speed` | More than `SpeedMarginKts` over `SpeedLimitKts` below `SpeedBelowFt` for `SpeedSec`. Not in class A or B, not IFR in class C, not with `SpeedExempt` | 250 kt below 10 000 ft; 5 kt and 5 s (*estimates*) | CAP 493 S1 Ch2 §3A.1, §3A.5 (1)–(2) |
| `runway_incursion` | The nose on a runway, or more than `PastLineM` past one of its holding points, without a line-up, take-off, landing or crossing clearance for it. A runway crossing its own while it is on its own counts as cleared | 2 m (*estimate*) | CAP 493 S2 Ch1 §10C.1–10C.2 |
| `stop_bar` | Its nose crosses a holding point's line while the lighting (`GET /api/lighting`, [World](traffic-world.md)) shows that stop bar lit | — | CAP 493 S2 Ch1 §11A.4–11A.5 |
| `taxi_deviation` | On a named taxiway not in `TaxiRoute` at 3 kt or more, for `TaxiDeviationSec` | 10 s (*estimate*) | CAP 413 §2.69 (1) |

Without `IASKts`, the indicated airspeed is worked out from the ground speed: 2% more per 1000 ft (*estimate*).

## Severity (*estimates*)

| Severity | Used for |
|----------|----------|
| `minor` | Wrong turns, readbacks, taxi deviations, speed up to 30 kt over |
| `major` | Infringements, level busts, incursions past the line, speed more than 30 kt over |
| `serious` | On the runway itself, a lit stop bar crossed, a level bust of more than 1000 ft |

## Events

Each event (`ViolationEvent`) has these fields:

- `ID`, `Kind`, `Callsign`
- `Player` (the user aircraft's)
- `At`, `ICAO`, `Position`, `AltFt`
- `Severity`
- `Rule`: the rule and its source
- `Detail`
- `Value` and `Limit` (feet, knots or metres, where there is one)
- `Controller`: `ai` or `player`
- `Corrected`, `CorrectedAt`, `Said`

The World keeps the last 500 events.

## HTTP

| Request | What it does |
|---------|--------------|
| `GET /api/violation-ops` | The config, the shares and checks in force, the player's clearances, the events |
| `PUT /api/violation-ops` | A `ViolationOps`. `{"mode":"off"}` turns them off. A refused config changes nothing |
| `PUT /api/violations/player` | A `PlayerATC` |
| `GET /api/violations?since=N` | The events newer than ID `N` |
