---
title: "ATC Games"
description: "Build an ATC game on the traffic World: hand the player chosen stations, give clearances from Go or HTTP, choose what the AI does about conflicts, score the session and play it over a network."
order: 2
section: "games"
---

# ATC Games

In an ATC game the player is the controller. The traffic [World](traffic-world.md) already runs an airport's traffic with its own ATC; a game hands chosen positions to the player and lets the AI keep the rest. This page is the path through it. The details are on [ATC Game & Staffed Stations](atc-game.md).

## 1. Run the World

```go
w := world.New(world.Options{LogDir: "."})
go w.Run(ctx) // its own connection; RunOn(ctx, client) on yours
w.SetSchedule(world.ScheduleSettings{Enabled: true, Airports: []string{"LKPR"}})
```

The schedule fills the airport with airline and GA flights ([Traffic Schedules](traffic-schedules.md)). The game can also bring its own flights: `POST /api/game/flight`, or a [scenario](traffic-emergencies.md#scenarios).

## 2. Give the player stations

```go
w.SetStaffed([]world.StaffedStation{
    {ICAO: "LKPR", Position: "tower"},
    {ICAO: "LKPR", Position: "ground"},
})
```

An aircraft on a staffed station gets nothing from the AI: it calls, flies its last clearance and waits for the player. Leaving the staffed stations, it goes back to the AI. A position can be split into stations (Ground North and South) and several stations make a band-box ([Staffed stations](atc-game.md#staffed-stations)).

## 3. Show the picture, take the clearances

- `w.Snapshot()` lists our aircraft as `ControlView`s: state, position, the clearances offered now (`Actions`) and what the crew asked for (`Request`).
- `w.Clear(id, action)` gives a clearance; `w.Approach(icao, callsign, action)` works an arrival on its STAR. Both are said on the radio with the readback.
- `w.Phrase(id, action)` is what a clearance would say, for a "you say" button or a speech check.
- Every call has an HTTP twin under `/api` (`w.Register(mux)` serves it), so the game's UI can be a web page or run on another machine.

[ATC Commands](traffic-commands.md) lists every clearance. [Radio](traffic-radio.md) gives each transmission as data, ready for your own voice through `Options.OnTransmission`.

## 4. Choose the AI's part

`StaffedStation.Mode` sets what the AI does when an aircraft on the player's station is predicted to lose separation:

| Mode | The AI |
|---|---|
| `assist` (default) | raises an alert with what it would say (`World.Alerts()`), does nothing |
| `silent` | says nothing; the player is on their own |
| `safetynet` | alerts, and resolves the conflict itself if it is still there at the deadline |

These map well onto difficulty levels: an easy game with the safety net, a hard one silent ([Modes](atc-game.md#staffed-stations)).

## 5. Score it

The [airport map's game](atc-game.md#the-airport-maps-game) is a ready ground-and-tower game: it spawns flights, scores flights handled, waits, lost separation, runway incursions and go-arounds, and serves a debrief (`GET /api/game`: `tally`, `eventLog`). Its rules (`world.DefaultGameRules`) can be changed per game with `"rules"`, and `"emergencyMeanMin"` adds emergencies. Use it as is, or read its events and score your own way.

Try it first on the map:

```bash
go run -C cmd/airport-map .
# open http://127.0.0.1:8080/?icao=LKPR, then Schedule → ATC game → Start game
```

## 6. Play together

Each player staffs their own stations (`World.SetStaffedBy(player, list)`, or `PUT /api/stations/staffed?as=tower`). On a station a player staffs, only that player clears. See [Network play](atc-game.md#staffed-stations) and [Multiplayer](traffic-world.md#multiplayer-local-first-one-director-for-several-sims).

## Also useful

- [Emergencies & Scenarios](traffic-emergencies.md): MAYDAYs, held runways and scripted situations to put the player under pressure.
- [Airborne Separation](traffic-separation.md) and [Runway & Air Decisions](traffic-decisions-air.md): the rules the AI uses, for judging the player against them.
- [Phraseology](traffic-phraseology.md): ICAO and FAA wording with sources.
