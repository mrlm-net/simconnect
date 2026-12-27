---
title: "Rigs & Instructor Panels"
description: "Build for a home or party cockpit rig: a connection that survives simulator restarts, an instructor panel that reads the aircraft and fails its systems, sets radios and spawns the aircraft on final, and rig buttons bound to your actions."
order: 7
section: "games"
---

# Rigs & Instructor Panels

A cockpit rig at home or at a party needs software around the simulator: an instructor station on a tablet, a quick way to start the next guest on final, a failure to make it interesting. The SDK has the pieces. For a rig built this way, see [Built with simconnect](showcase.md).

## A connection that stays up

A rig runs for hours and the simulator gets restarted. The [manager](usage-manager.md) reconnects by itself and tells you when the state changes:

```go
mgr := manager.New("Instructor", manager.WithAutoReconnect(true))
mgr.OnConnectionStateChange(func(old, current manager.ConnectionState) { /* show it on the panel */ })
mgr.Start()
```

## Read the aircraft

[pkg/systems](systems.md) reads the user aircraft by generic name: battery, avionics, engines, lights, parking brake, doors, transponder, flaps and gear. Per-model profiles and local override files cover aircraft that keep their state elsewhere, so the panel shows the same fields for every aircraft.

## Instructor actions

| Action | Package |
|---|---|
| Fail an engine, the electrics, the pitot or the vacuum; restore it | [Failures](failures.md) |
| Set COM frequencies and the squawk | [Radios and Transponder](avionics.md) |
| Put the aircraft on final or downwind, airborne | [VFR Flights](vfr.md#circuits-and-spawns) (`vfr.Place`) |
| Load a VFR route into the GPS | [VFR Flights](vfr.md#autopilot-and-gps) |
| Show where to fly, and how the landing went | [VFR Challenges](game-vfr.md) |
| Fill the airport with traffic | [A Living Airport](game-living-airport.md) |

## The rig's own buttons

[pkg/hotkeys](hotkeys.md) binds keys and joystick buttons the pilot presses in the simulator to your actions ("reset to final" on a yoke button), with hold actions for push-to-talk. The bindings are by name, so a settings file can rebind them.

## A panel on a tablet

Serve the panel from the sim PC over HTTP on the local network, and any tablet or phone with a browser is the instructor station. The traffic World's HTTP API (`World.Register(mux)`) shows the pattern: every Go call has an HTTP twin a remote page can use ([What a host sees and asks](traffic-world.md#what-a-host-sees-and-asks)).

## Between flights

Let the camera film the airport on the rig's screens while the next guest gets in: [Films & Spotting](game-films.md).
