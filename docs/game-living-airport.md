---
title: "A Living Airport"
description: "Use the traffic World as a game world: scheduled airline and GA traffic with its own ATC, flights timed around the player, the player on a stand and in the landing sequence, scripted scenarios and emergencies."
order: 5
section: "games"
---

# A Living Airport

A game feels alive when the airport around the player is busy. The traffic [World](traffic-world.md) fills any airport the simulator knows with airline and GA traffic and works it with its own ATC: boarding, pushback, taxi, take-off, STARs, approaches, landings, taxi in. The overview is [Traffic Overview](traffic-overview.md).

## Turn it on

```go
w := world.New(world.Options{OnTransmission: say}) // say: your voice, or a radio log
go w.Run(ctx)
w.SetSchedule(world.ScheduleSettings{Enabled: true, Airports: []string{"LKPR"}})
```

`ScheduleSettings` sets the density and whether IFR and VFR flights fly. The timetable is deterministic for a seed, so a level plays the same every time ([Traffic Schedules](traffic-schedules.md)). Overflights cross overhead and talk to the centre ([Traffic over the airport](traffic-world.md#traffic-over-the-airport)).

## Around the player

- **Start on a stand:** `w.PlaceUser("LKPR", stand)` (a stand label from `GET /api/stands?icao=LKPR`) puts the user aircraft on a stand, as an aircraft parks there.
- **Traffic on cue:** `AddFlights` times an arrival before the player's ETA or a departure after its off-block ([Flights at a chosen time](traffic-world.md#flights-at-a-chosen-time)).
- **Your ATC, its traffic:** the World never calls the user aircraft. Tell it what your ATC cleared (`ClearPlayer`), ask it before clearing the player onto a runway (`PlayerRunway`), and the traffic fits around the player ([Beside the host's own ATC](traffic-world.md#beside-the-hosts-own-atc)).
- **In cruise:** `SetCorridor` keeps a few airliners ahead, opposite and crossing the player's route ([Traffic along the user's route](traffic-world.md#traffic-along-the-users-route)).
- **TCAS:** each of the World's aircraft carries TCAS II and reacts to the player too ([TCAS](traffic-world.md#tcas)).

## Make something happen

- **Emergencies:** an arrival declares a MAYDAY or PAN PAN, gets priority, and fire and rescue vehicles meet it ([Emergencies](traffic-emergencies.md#emergencies)).
- **Closures:** `CloseRunway` closes a runway and the runway in use changes at once ([Runway closures](traffic-world.md#runway-closures), [The runway in use](traffic-world.md#the-runway-in-use)).
- **Scenarios:** `w.StartScenario(sc, hooks)` plays a scripted situation: a cast of aircraft pinned to roles, steps that wait for cues (a distance, a state, a height, a time) and actions (spawn, push, go around, an emergency, a runway closed, a custom call) ([Scenarios](traffic-emergencies.md#scenarios)).

A scenario is the core of a mission: "engine failure on approach while a departure waits", with the hooks telling the game what happened for its score.

## On the ground

Jetways dock to the World's traffic ([Jetways](traffic-jetways.md)), tugs push it back and fuel trucks drive to it ([Ground services](traffic-world.md#ground-services)). Ground keeps everyone apart and gives way at junctions ([Ground Decisions](traffic-decisions-ground.md)).

## Without the simulator

`worldtest.Start` runs the same World offline, on a loopback client and offline airport data, about 100 times faster than the simulator: test your game's logic in seconds ([Running it](traffic-world.md#running-it)).
