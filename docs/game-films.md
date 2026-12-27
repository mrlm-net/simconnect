---
title: "Films & Spotting"
description: "Take the MSFS 2024 camera for cinematic shots: drone moves on any aircraft, a spotting director that films the airport by itself, scripted camera scenes, and shots cued on a replay."
order: 6
section: "games"
---

# Films & Spotting

MSFS 2024 lets an add-on take the camera. `pkg/camera` turns that into shots: a drone move round an aircraft, a camera on a rail beside the runway, a slow travel from one spot to the next. Use it for a cinematic replay, an attract mode on a rig's screens between flights, or a spotting game. The reference is [Camera](camera.md).

## A shot

```go
p := camera.Pose{
	Eye:    camera.On(obj, 40, 6, -60), // right, up, forward of the aircraft
	Target: camera.On(obj, 0, 2, 0),    // look at it
}
```

A `Shot` is the camera over time: `Hold`, `Move` (eased), `Path` (keyframes on a curve), `Orbit`, `Chase`, `Track`. Ready-made drone moves (`RevealRise`, `Flyover`, `SpiralDescend`, `HeroLowPushIn`, `TopOrbit`, `EngineDetail`, `NoseGearDetail` and more) are scaled to the aircraft's size ([Drone moves](camera.md#drone-moves)). A shot is at most 10 s unless stretched.

## Let it film by itself

`World.StartSpotting(world.SpottingRequest{ICAO: "LKPR"})` turns the camera into a plane spotter: it picks an aircraft landing, taking off or taxiing, films it from a fitting spot, and moves on. With `travelMaxM` set it is one drone that flies between its spots, so the scenery is loaded before it gets there ([Spotting director](camera.md#spotting-director)).

## Cut on the moment

`World.OnMoment(f)` hands over the instants worth a cut: `flare`, `touchdown`, `reversers`, `vacated`, `rotate`, `liftoff`, `gearup` ([Moments](camera.md#moments)). A game can cut to a slow-motion-style shot of the player's touchdown, or celebrate a lift-off.

## Scripted films

A camera scene is a scenario that films: it spawns its cast, listens to one of them on the radio and plays beats, each with its shots. Scenes are JSON files, so they are written without code ([Camera scenes](traffic-emergencies.md#camera-scenes), [On the airport map](camera.md#on-the-airport-map)).

## On a replay

Record a flight and the traffic around it, replay both, and cue shots on the replay's clock with a `camera.Timeline` ([Shots on a replay](camera.md#shots-on-a-replay), [Scenes](flight.md#scenes-the-traffic-around-a-flight)).
