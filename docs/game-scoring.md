---
title: "Score a Flight"
description: "Record the player's flight with pkg/flight, judge it with Assess (findings and a score), mark its milestones for a timeline, check the checklists, and replay it or race its ghost."
order: 4
section: "games"
---

# Score a Flight

A score, a logbook entry and a debrief all start from a recording. `pkg/flight` records the user aircraft every sim frame and judges the flight against common airline practice. The reference is [Flight Recording](flight.md).

## Record

```go
rec := flight.NewRecorder(client, 0)
rec.Start(types.SIMCONNECT_OBJECT_ID_USER, flight.RecordOptions{Title: title, Model: "A320"})
// in the message loop:
if rec.Handle(msg) {
	continue
}
// at the end of the flight:
track := rec.Stop(types.SIMCONNECT_OBJECT_ID_USER)
track.WriteFile(id + ".jsonl.gz")
```

`OnSample` hears each sample as it comes, for a live HUD or a stream to a phone.

## Judge

```go
a := flight.Assess(track, flight.AssessOptions{Runway: &flight.AssessRunway{Lat: thr.Lat, Lon: thr.Lon, Heading: hdg}})
fmt.Println(a.Score) // 100, less 5 for each minor finding and 15 for each major one
for _, f := range a.Findings {
    fmt.Println(f.Phase, f.Severity, f.Text) // what happened and what to do
}
```

`a.Profile` holds the key figures for a debrief card: taxi speed, rotation and lift-off, the speed and sink rate at 1000 ft and 500 ft, and the touchdown (sink rate, speed, pitch, bank, bounces, and with the runway given, where it touched down). The findings and their limits are in the [table on the reference page](flight.md#judging-a-flight). Use `Score` as it is, or weigh the findings your own way.

With [pkg/checklist](checklist.md#on-a-recorded-flight), `ForAssess(set, track)` gives `AssessOptions.Checklists`, and `Assess` then checks them: a take-off before the before-take-off checklist was done is flagged too.

## A timeline

`flight.Events(track)` lists the milestones (engines start, pushback, taxi, take-off roll, rotate, lift-off, gear up, touchdown, vacate, park), each with its time. Put them on a replay's scrub bar or in the logbook ([Milestones](flight.md#milestones)).

## Replay and ghosts

- `flight.NewPlayer(track)` is the playback clock: play, pause, seek and rate.
- `UserReplay` flies the user aircraft as recorded, for an instant replay.
- `GhostReplay` flies a recording as an AI aircraft beside the player: race your best landing, or the instructor's.
- `SceneRecorder` and `GhostFleet` record and replay the traffic around the flight too ([Scenes](flight.md#scenes-the-traffic-around-a-flight)).

Film a replay with the camera: [Films & Spotting](game-films.md).

## Landings only

For a quick landing challenge you do not need a whole flight: [`vfr.TouchdownDetector`](game-vfr.md#judge-the-landing) measures one touchdown from the samples you feed it.
