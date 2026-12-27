---
title: "Build Games"
description: "Start here for games on the SDK: ATC games, VFR challenges with difficulty levels, scored flights, a living airport as the game world, films, and home and party rigs. Which package does what, and where to read on."
order: 1
section: "games"
---

# Build Games

The SDK is more than a wrapper over SimConnect.dll. It ships the parts a game on Microsoft Flight Simulator needs: traffic with its own ATC that a player can take over, a scored ATC game, VFR routes and circuits with difficulty levels, landing and flight scoring, a camera director, and instructor-style control of the user aircraft. You write the game; the SDK does the simulator side.

## What you can build

| Game | The SDK gives you | Guide |
|---|---|---|
| An ATC game: the player is the tower, ground or approach | Staffed stations, clearances over Go or HTTP, alerts and a safety net, a scored ground-and-tower game, network play | [ATC Games](game-atc.md) |
| VFR fun flights, circuits and landing challenges | Routes and guidance, circuits, spawns on final or downwind, touchdown metrics, difficulty levels | [VFR Challenges](game-vfr.md) |
| Scored flights, a logbook, a debrief | A flight recorder, milestones, `Assess` with findings and a score, replays and ghosts | [Score a Flight](game-scoring.md) |
| A living airport the player flies into | Scheduled airline and GA traffic with its ATC, scripted scenarios, emergencies | [A Living Airport](game-living-airport.md) |
| Films, spotting and replays | A camera director, drone moves, spotting, scripted camera scenes | [Films & Spotting](game-films.md) |
| A home or party rig with an instructor panel | Systems read by generic name, failures, radios, spawns, hotkeys, auto-reconnect | [Rigs & Instructor Panels](game-rigs.md) |

## First steps

1. Install the library and connect: [Getting Started](getting-started.md).
2. For anything that runs longer than a test, use the [manager](usage-manager.md): it reconnects when the simulator restarts.
3. Run the [airport map](examples.md#the-airport-map). It is built only on the SDK and runs most of what these guides describe, the ATC game included, so you can try a feature before you write code for it.

## Who does what

The SDK keeps to the generic parts. The game's content is yours: the tours and landmarks, how many points a landing is worth, career and progress, the look of your UI. Where the SDK gives a number (a score, a difficulty's radius), it says where the number comes from and you can change it.

Built something? See [Built with simconnect](showcase.md).
