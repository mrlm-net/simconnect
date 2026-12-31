---
title: "Pilot Flying"
description: "pkg/pilot flies the user aircraft as the copilot, pilot flying on the autopilot: the speed schedule, flaps and gear asked of the player as pilot monitoring, the approach armed when cleared, the controls handed back at minimums."
order: 1
section: "flights"
---

# Pilot Flying

`pkg/pilot` is a copilot flying the user aircraft. It is logic only: each tick it takes the aircraft's state and gives back what to do. The app sends the actions, voices what is said, and routes the requests to the player as pilot monitoring.

## On the autopilot

The player flies the take-off and the landing. The engine flies everything between on the autopilot:

1. **Take-off.** Climbing through the engage height (1000 ft above the ground), the engine engages the autopilot and the autothrust and says "I have control".
2. **Climb.** It selects the cleared altitude (the plan's cruise without a clearance) in level change, with NAV or an assigned heading. It flies 250 kt below 10,000 ft and 290 kt above. Above the acceleration height (1500 ft) it asks for the flaps up step by step as the speed allows, and asks for the gear up if it is still down.
3. **Cruise** at the cleared or cruise level.
4. **Descent** from the 3-to-1 rule (three miles a thousand feet, plus ten). It says "Top of descent" and asks the player to ask ATC for descent when no lower level is cleared yet. It flies 280 kt, then 250 kt below 11,500 ft.
5. **Approach** below 5000 ft, within 20 NM, or once cleared for the approach. Each flap setting is flown 10 kt under the next detent's limit, so the next one comes in turn. The gear goes down by 2000 ft or on the glideslope, the landing flaps by 1500 ft with the gear down. The approach is armed once cleared. The landing flaps are flown at the approach speed: 1.3 × VS0 + 5 from the aircraft's design speeds.
6. **Minimums** (the decision height or altitude set, else 200 ft): it says "Autopilot off" and "Your controls" and gives the aircraft back.
7. **Go-around** (`Clearance.GoAround` on the approach, or the pilot monitoring calls it: `Engine.GoAround()`): on the autopilot it says "Go around, flaps" (one flap step asked), sets TOGA (`systems.TOGA`, and the throttles to 100), drops the approach mode, holds the runway heading (or ATC's), and climbs by level change to ATC's altitude (else 3000 ft above the field) at the approach speed + 10. It asks "Positive climb, gear up", and above the acceleration height, with the autothrust on, goes on in the climb; the next approach is armed and descent asked for anew.

```go
e := pilot.New(pilot.Config{CopilotActs: true}, profile.FlapDetents)
// each tick:
out := e.Update(pilot.Input{Now: now, State: state, Air: sample, Plan: plan, ATC: clearance})
for _, a := range out.Actions { /* controls.Set(a.Name, *a.On, state) or SetValue(a.Name, *a.Value, state) */ }
for _, s := range out.Say { /* the pilot flying says it */ }
for _, r := range out.Requests { /* ask the player: r.Say ("Flaps one", "Gear down") */ }
```

A request is done when the aircraft shows it (`Output.Done`). If the player does nothing for `PMTimeout` (8 s) and `CopilotActs` is set, the copilot does it (`Output.TimedOut`, its actions in `Output.Actions`). An action is not sent again within `Resend` (3 s) while it has not shown yet.

Every height and speed is in `Config`, so a per-type profile can tune them. `Config.WithLearned` takes them from the player's recorded flights of the type (`flight.Learn`). With `Config.HandFly` the copilot also flies the take-off and the landing by hand; see below.

**The ground phase.** `PhaseGround` ("ground") is reported (`Output.Phase`, `Phase()`) on the ground below 30 kt while the engine waits for the take-off or has handed back: at the stand, taxiing, after a rejected take-off, and once the landing roll is over. `PhaseTakeoff` ("takeoff") is reported from the take-off roll past 30 kt (with `HandFly`, `PhaseRoll` from the roll's start). Lists due by phase (`checklist.Set.Due`) therefore do not come due at the gate. Only the reported phase changes: the engine flies and hands back as before.

## Handovers

The engine takes the controls at the first `Update` where the aircraft is airborne above the engage height: climbing after the take-off, or anywhere in the flight when the copilot is switched on in cruise. It picks the phase from where the flight is: the approach when low and close in, the descent going down, the cruise at the target level, else the climb. `HandBack()` gives the controls to the player mid-flight ("Your controls"; the autopilot is left as it is), and `TakeControl()` has the engine take them again from where the flight is ("I have control").

## Hand flying

With `Config.HandFly` the copilot flies the take-off and the landing too, through the flight controls (`systems.Elevator`, `Aileron`, `Rudder`, `Throttle` as `SetValue`). Give it `Input.Runway` (the threshold, its true heading, the elevation and the length of the runway end) and the clearances `Clearance.Takeoff` and `Clearance.Land`. Update it every sim frame while it flies by hand.

- **Take-off.** Once cleared, it says "Takeoff" and sets the thrust (50 % for two seconds, then `TakeoffThrust`, 90 %). The rudder holds the centreline (the line it lined up on: see the take-off roll's line below). At VR (the aircraft's, else learned, else V2 − 5) it rotates at 3°/s to the rotation pitch (learned, else 12.5°). In the air it flies the climb pitch (learned, else 15°), adjusted for V2 + 10, wings level on the runway heading, and asks "Positive climb, gear up". At the engage height it engages the autopilot and goes on as on the autopilot above.
- **Landing.** At minimums, cleared to land, it disconnects the autopilot and the autothrust ("Autopilot off") and flies on by hand:
  - On final it holds the 3° glide path through 50 ft over the threshold by pitch (the sink rate for the ground speed, corrected for the height off the path), the approach speed by throttle, and the centreline by bank. The centreline correction is slow next to the turn, so it does not overshoot.
  - It flares at the learned height (else 30 ft), or 3 s before touching down if that is higher. The flare flies a sink rate that eases with the height (100 ft/min plus 8 a foot), and the thrust goes to idle at 20 ft ("Retard").
  - It flies the ground track from the positions, not the heading, so a crosswind gives the crab by itself. Below 10 ft it straightens the nose with the rudder and holds a wing down into the wind to keep the track on the line.
  - After touchdown it lowers the nose gently and holds the centreline with the rudder. Once the nose is down it puts the reversers out (reverse thrust to 70 kt, idle reverse, stowed by 60 kt) and brakes for 4 kt a second from 2 s after touchdown. Below 40 kt it releases the brakes and says "Your controls".
- **Go-around** (not cleared to land at minimums, or `Clearance.GoAround` or `Engine.GoAround()` on the approach or the landing): it disconnects the autopilot, sets TOGA, says "Go around, flaps" (one flap step asked of the player), pitches up for the approach speed + 10 on the runway track, asks "Positive climb, gear up", and at the engage height engages the autopilot to the cleared altitude.

The loops were tuned on a simple model, so their gains and signs need a live check. The model landing touches down at about −260 ft/min, 740 m past the threshold, on the centreline. The elevator axis sign is assumed: pushed forward is positive (`systems.Elevator`).

**The take-off roll's line.** The roll keeps the line the aircraft is lined up on, parallel to the runway heading, when it starts within the runway's half width (`Runway.WidthM`, else 30 m) of the data's centreline, so a runway whose data lies off its painted strip (LKJI 10: 29 m) is not steered to. Further off, it steers to the runway's centreline. The landing rollout keeps the data's centreline.

## Taking over

When the engine takes the controls (the take-off roll by hand, or a take-over in the air) its first actions centre the elevator, ailerons and rudder (`SetValue` 0: `AXIS_ELEVATOR_SET`, `AXIS_AILERONS_SET`, `AXIS_RUDDER_SET` by default), for every class. It refuses to take them with no fuel on board (`FUEL TOTAL QUANTITY` read as 0: an engine start would wait forever), and in the air with an autopilot that has no power where the profile reads it (`systems.AutopilotState.Usable`). A refusal is `Output.Refused`, a `*pilot.RefusedError` with its `Reason` (`ReasonNoFuel`, `ReasonAPUnpowered`; `errors.Is(err, pilot.ErrRefused)`); nothing is sent, and the next `Update` tries again. `pilot.Ready(state)` is the same check for the app to ask first, before it starts the engines. A profile that reads neither value never refuses.

## Light aircraft

The class (`systems.State.Class`: the profile's, else the sim's engine type and weight) picks how the engine flies; `Config.Class` overrides it. A light aircraft (`systems.ClassGA`, the stock C172 G1000 first) has no TOGA, FLEX, thrust detents, autothrust or MCDU. The airliner path above is unchanged.

- **Take-off** (with `Config.HandFly`, cleared, `Input.Runway` given; `Runway.WidthM`, else 30 m). It says "Takeoff" and sets full throttle (the handbook's "Throttle Control - FULL"). On the ground `vfr.RunwayKeeper` holds the centreline (the line it lined up on: see the take-off roll's line below) with the rudder and the aileron into the wind (`Input.WindDirTrue`, `Input.WindKt`; calm without). The elevator stays neutral until VR, then the nose comes up at 3°/s toward 8°; in the air the pitch is flown for VY, the wings on the runway heading. VR and VY are the profile's handbook speeds (`systems.State.VSpeeds`: C172S 55 and 74 KIAS), else the aircraft's VR and VR + 20.
- **On the autopilot** at the engage height (1000 ft above the ground): "Autopilot on", the flaps up asked for, then heading hold on the heading held since the take-over (or the cleared or ordered one) and the altitude selected (the cleared, else the plan's cruise). A new altitude is flown in vertical speed (500 ft/min up or down, easing to the level: twice the feet to go a minute, at least 200; at most 200 up below VY − 5) and altitude hold within 100 ft. The throttle: full in the climb, 75 % in the cruise, 40 % in the descent (less near VNO). The heading bug is magnetic: give `Input.MagVar`.
- **The approach** once cleared (`Clearance.Approach`) or within 10 NM along the plan: down to 200 ft below the hand-back height, the speed flown by the throttle at the handbook's normal approach, flaps up (70 KIAS mid range), the first flap step asked for below its VFE (the profile's, by detent). A go-around there ("Going around") climbs again.
- **Hand-back.** The first release lands no light aircraft: on the approach at `Config.HandbackAGLFt` (1000 ft above the ground) it says "Autopilot off", "Your controls", disconnects the autopilot and hands back with `Output.HandbackReason` `ReasonGALanding`. Taken off by hand with the autopilot unpowered, it hands back at the engage height instead (`ReasonAPUnpowered`, "No autopilot").

The rotation and climb pitches, the climb and descent rates, the cruise and descent throttles, the 10 NM and the 200 ft are estimates (`Config.GAClimbFPM`, `GADescentFPM`, `GAClimbThrottle`, `GACruiseThrottle`, `GADescentThrottle`). None of it is flown live yet.

## Orders

`Engine.Order(pilot.Order{...})` gives the pilot flying an order, the way a speech grammar hears it: `Intent` (`OrderHeading`, `OrderAltitude`, `OrderLevelOff`, `OrderAPOn`, `OrderAPOff`; the crew grammar's strings `heading`, `altitude`, `level_off`, `autopilot_on`, `autopilot_off`, so `pilot.Intent(result.Intent)` converts), `Heading` (magnetic) with `Turn` (`TurnLeft`, `TurnRight`, "" the shorter way), `AltitudeFt` or `FL`, and `Vertical` (`VerticalClimb`, `VerticalDescend`). A bad order (no heading or altitude, an unknown turn, a climb to below the altitude now) is `ErrBadOrder`. Applied at the next `Update`:

- a heading and an altitude go over ATC's clearance until ATC's changes; a turn the long way round leads the bug 90° ahead in its direction until the heading is within 150° (the autopilot turns the shorter way to a bug);
- level off holds the altitude of that moment;
- autopilot off disconnects it and hands back (`ReasonAPOff`); autopilot on takes the controls again (as `TakeControl`).

In a light aircraft they fly through the autopilot's heading, altitude and vertical speed; in an airliner as its heading and altitude clearance.
