---
title: "Aircraft Systems Profiles"
description: "Read the user aircraft's power, radios, engines, lights, doors, transponder, flaps and gear with pkg/systems: standard SimVars, per-model profiles as data, local overrides."
order: 1
section: "aircraft"
---

# Aircraft Systems Profiles

`pkg/systems` reads the user aircraft's systems through a **profile**. A profile is plain data: which variables give each value. There are three layers:

1. **Default:** the standard SimVars, for every aircraft that follows them.
2. **Shipped per-model profiles:** go on top for aircraft that run their systems on their own variables. The first one is the Fenix A320 family, on L:vars.
3. **Local override files:** the application's own, on top of both. They win per value.

```go
a := systems.Aircraft{Package: pkg.Folder, Title: title, ATCType: atcType} // addons.AircraftPackage gives the folder
p := systems.For(a, localOverrides...)
r := systems.NewReader(client, defID, reqID)
r.Use(p)
r.Request(types.SIMCONNECT_PERIOD_SECOND)
// in the message loop:
if s, ok := r.Handle(msg); ok { /* s.Battery, s.Powered, s.ExtOn, s.Squawk, … */ }
```

After a reconnect, call `Reset`. When another aircraft loads, call `Use` with its profile; the next `Request` registers the new variables.

## Values

| Value | State field | Default (standard SimVar) |
|---|---|---|
| `battery` | Battery | ELECTRICAL MASTER BATTERY |
| `volts` | Volts | ELECTRICAL MAIN BUS VOLTAGE |
| `powered` | Powered | ELECTRICAL MAIN BUS VOLTAGE ≥ 10 V |
| `avionics` | Avionics | AVIONICS MASTER SWITCH |
| `extAvailable`, `extOn` | ExtAvailable, ExtOn | EXTERNAL POWER AVAILABLE:1, EXTERNAL POWER ON:1 |
| `com1`, `com2` | COM1, COM2 (working) | COM STATUS:1/2 = 0 |
| `engines`, `engineRunning1–4`, `starter1–4` | Engines, Running, Starter | NUMBER OF ENGINES, GENERAL ENG COMBUSTION:n, GENERAL ENG STARTER:n |
| `parkingBrake` | ParkingBrake | BRAKE PARKING INDICATOR |
| `lightBeacon`, `lightNav`, `lightStrobe`, `lightLanding`, `lightTaxi` | Beacon, Nav, Strobe, Landing, Taxi | LIGHT BEACON / NAV / STROBE / LANDING / TAXI |
| `door0–3` | Doors | EXIT OPEN:0–3 |
| `xpdrState`, `xpdrCode` | XPDRState, Squawk ("4521") | TRANSPONDER STATE:1, TRANSPONDER CODE:1 (Bco16) |
| `flapsPct`, `gearDown` | FlapsPct, GearDown | FLAPS HANDLE PERCENT, GEAR HANDLE POSITION |
| `weightKg`, `flapsIndex` | (for the speed table) | TOTAL WEIGHT (kilograms), FLAPS HANDLE INDEX |
| `v1Kt`, `vrKt`, `v2Kt`, `mdaFt` | V1Kt, VRKt, V2Kt, MDAFt | none: a model whose FMS gives them (its L:vars) |
| `daFt`, `dhFt` | DAFt, DHFt | DECISION ALTITUDE MSL, DECISION HEIGHT |
| `fuelGal` | (Values; pkg/pilot.Ready) | FUEL TOTAL QUANTITY (gallons) |
| `starterVolts`, `starterReady` | StarterVolts, StarterReady (HasStarterVolts, HasStarterReady) | none: a model that reads its starter battery (the C172) |

`starterVolts` is the volts of the battery that cranks the engine. `starterReady` is true when they are enough to crank (`atLeast`, like `powered`). The default has neither. So the app reads `HasStarterReady` first: false means unknown, not a flat battery. `StarterReady` and `StarterVolts` count only when their `Has…` field is true.

`State.Values` holds every resolved value by name, including any that a profile adds.

**Take-off speeds.** `State.V1Kt`, `VRKt` and `V2Kt` are in knots, 0 when unknown. `SpeedsFrom` says where they came from:

- **"fms":** from the aircraft, when its profile reads `v1Kt` and V1 is set (the speeds the crew entered).
- **"table":** otherwise from the profile's `takeoffSpeeds` table by `flapsIndex` and `weightKg`, interpolated between its weights and held at its ends.
- **"handbook":** otherwise the profile's handbook VR (`vSpeeds.vr`), V1 and V2 0: a light aircraft rotates only (the C172 G1000: VR 55 KIAS).
- **"calc":** otherwise computed from the aircraft's design speeds (see *Computed* below).
- **""**: none of these.

`SpeedCheckKt` is the profile's speed check on the take-off roll: 80 by default (Boeing-style procedures), 100 for the A320 family.

The tables by type are the dict table `systems.speeds` (`speeds.json`, fed from a host's `aircraft-speeds` set (see [API sets](dictionaries.md#api-sets)); a local override wins). Its items look like `{"type": "A319", "aliases": ["A19N", "A318"], "speedCheckKt": 100, "measured": "…", "weightsKg": […], "flaps": {"1": {"v1": […], "vr": […], "v2": […]}, "*": {…}}}`.

- `SpeedsFor` picks a type by the ATC type, else by a type code in the title ("FenixA319": the A319's). A profile's own `takeoffSpeeds` and `speedCheckKt` win.
- The "*" row serves a flaps position without its own row. Flaps given in a correction replace the rows whole.
- Shipped today: the A319 (A19N, A318), A320 (A20N) and A321 (A21N), approximate figures (not from an FCOM) for CONF 1+F, 2 and 3.
- The Fenix profile reads its MCDU speeds from `L:N_MISC_PERF_TO_V1`, `L:N_MISC_PERF_TO_VR` and `L:N_MISC_PERF_TO_V2` (from the FSUIPC7 L:var list, 0 before speeds are entered; entered speeds not yet seen live). It falls back to the table while they read 0.

A profile's own table and speed check:

```json
"speedCheckKt": 100,
"takeoffSpeeds": {
  "weightsKg": [50000, 60000, 70000],
  "flaps": { "1": { "v1": [120, 132, 144], "vr": [121, 133, 145], "v2": [126, 137, 148] } }
}
```

**Computed** (`SpeedsFrom` "calc"), when there are no FMS speeds and no table: from the aircraft's own design speeds, read as SimVars (DESIGN SPEED VS0, VS1, MIN ROTATION, DESIGN TAKEOFF SPEED and MAX GROSS WEIGHT; all filled live on the Fenix A319), scaled by √(weight / max weight). VR is the minimum rotation speed, V2 the design take-off speed (at least VR + 4), V1 two knots under VR. Without a rotation speed, VR is 1.1 and V2 1.2 times the stall speed a quarter of the way from VS0 to VS1. An aircraft under 5700 kg maximum weight (`LightAircraftKg`) gets VR only. Source order: fms, table, handbook, calc, none.

**Aircraft class and take-off data.** `State.Class` is `airliner` (business jets too), `ga` or `helicopter`: the profile's `class` where it gives one, otherwise from the sim's `ENGINE TYPE` (jet: airliner; helo turbine: helicopter; piston: ga; turboprop: airliner above 5,700 kg `MAX GROSS WEIGHT`, else ga), "" when the sim gives none. `TakeoffComputer` is where take-off data goes in (`MCDU` Airbus, `FMC` Boeing, "" none), `ReducedThrust` the reduced take-off thrust (`FLEX` Airbus, `SEL TEMP` Boeing assumed temperature, "" none) and `ChecklistFamily` the pkg/checklist family set's name ("A320 family", "" none); profile keys `class`, `takeoffComputer`, `reducedThrust`, `checklistFamily`. The A320 family and 737 bases set them; a model's profile or a local override changes them.

## The profile format

```json
{
  "name": "Fenix A320 family",
  "match": { "packagePrefix": ["fnx-aircraft"], "titleContains": ["FNX"], "atcType": [] },
  "measured": "how and where it was measured",
  "values": {
    "battery":     { "vars": ["L:S_OH_ELEC_BAT1", "L:S_OH_ELEC_BAT2"], "combine": "any", "note": "measured" },
    "volts":       { "vars": ["L:N_ELEC_VOLT_BAT_1", "L:N_ELEC_VOLT_BAT_2"], "combine": "max" },
    "lightStrobe": { "vars": ["L:S_OH_EXT_LT_STROBE"], "trueAt": [2] }
  }
}
```

**Frequencies.** `com1Active`, `com1Standby`, `com2Active` and `com2Standby` are the COM frequencies in MHz (State.COM1Active and the others). The default reads them from `COM ACTIVE/STANDBY FREQUENCY:n`.

**Match.** A profile applies when any one rule matches:
- `packagePrefix`: the start of the aircraft's package folder (`addons.AircraftPackage`);
- `titleContains`: part of the title, any case;
- `atcType`: the ATC TYPE.

**Values.** Each value lists its `vars` in `unit` (default `number`, as L:vars are read), then:
- `combine` joins several vars: `any` is true when any is not 0; `max` and `min` take the largest or smallest; `bits` adds 1 for the first var not 0, 2 for the second, 4 for the third (the magnetos right and left as 0–3); no `combine` takes the first var;
- `trueAt` makes a var true only at those positions, e.g. a three-position switch on only at 2;
- `scale` multiplies the result, e.g. kHz as MHz with 0.001 (applied before `atLeast`);
- `atLeast` makes the result true at that value or more, e.g. volts as powered;
- `note` says whether the value was measured or assumed.

`ReadProfile` reads a profile from JSON and refuses a value with no vars or an unknown `combine`.

**Order and overrides.** `For(aircraft, overrides...)` builds the profile in three steps:
1. starts from `Default()`;
2. puts the matching type base on top, then the first matching model's profile (`Profiles()`; see [Type bases](#type-bases-cabin-signs-and-counted-buttons));
3. puts each matching override on top, in the order given.

`Profiles()` is the shipped set, replaceable at runtime as the `systems.profiles` table of [pkg/dict](dictionaries.md).

An override wins per value: values it doesn't name stay as they were. The same applies to an override without a `match` that has the matched profile's `name`. `Merge(base, over)` is that step on its own.

Values keyed `"inst."` are for [pkg/instruments](instruments.md#per-model-overrides): they may give no vars (the instrument field is absent), and the `Reader` and `State` skip them.

## The Fenix A320 family

`profiles/fenix-a320.json` matches package folders starting with `fnx-aircraft`. It was measured live in MSFS 2024 at LKPR on the A319 by toggling each switch while tracing both sets of variables. The standard battery, avionics and external power values don't follow the Fenix:
- battery and avionics read on with the aircraft dark;
- the main bus reads 28 V, battery 2's own voltage;
- external power reads "not feeding" with EXT PWR on.

So the profile reads these from the Fenix's L:vars:
- **battery:** BAT1 or BAT2;
- **volts:** the higher of the two battery voltages;
- **powered:** any AC or DC bus powered;
- **avionics:** AC ESS bus powered;
- **external power:** its AVAIL and ON lights.

Lights, parking brake, EXIT OPEN:0 and the transponder follow the standard variables and stay as they are. Live, the two profiles disagreed only where the Fenix differs: external power on, and the volts.

**Radios.** These come from the RMPs, measured powered and dark:
- COM working: `L:B_PED_RMP1_POWER` and `RMP2_POWER`.
- The frequencies: `L:N_PED_RMP1_ACTIVE` and `_STDBY`, in kHz scaled to MHz (`scale`: 0.001). `COM STANDBY FREQUENCY:1` does not follow the RMP.
- RMP 2 is assumed to work as RMP 1, and marked so.

The profile's **actions** give the COM swap as the RMP transfer key, `L:S_PED_RMP1_XFER` (see [Radios and Transponder](avionics.md)).

**Audio control panel.** The values `acpVhf1Volume` … `acpPaVolume` (0…1) and `acpVhf1Receive` … `acpPaReceive` (on 1) are the captain's ACP knobs and receive keys for VHF 1–3, INT, CAB and PA, so an add-on can play its own voices on a channel at the cockpit's volume. The default profile has none: absent is full volume, received. The Fenix maps them to `L:A_ASP_<channel>_VOLUME` and `L:S_ASP_<channel>_REC_LATCH` (the first officer's are `ASP2_`), from the FSUIPC7 L:var list; the knobs sit at 0.5 there, and the full range is still to check live.

## Actions

`actions` names how a control is operated on a model where the standard key events do not do it: `{"com1Swap": {"press": "L:S_PED_RMP1_XFER"}}` presses that variable (1, then 0). `pkg/avionics` takes them with `Radios.Use(profile.Actions)`. They merge like values: an override wins per action.

An action is one of: `press` (a button variable clicked), `set` (a variable set to the state wanted, 1 or 0), `event` (a key event; with `toggle` sent only when the state differs, with `data` for its parameter), `efb` (a boolean data ref written through the aircraft's tablet API, `Profile.EFB`; `Controls.SetEFBHost` for an app on another machine), or `counter` (a counted push button, see below). `note` documents it.

**In the sim.** A value's `inSim` and an action's `inSim` and `exact` are read and operated in the simulator's own JavaScript, through the in-sim bridge (`pkg/insim`). They are for variables SimConnect reads wrong, such as the C172's avionics bus links. Without the bridge, everything works as before. See [In-sim add-on API](insim-bridge.md).

## Ground controls

`Controls` operates the user aircraft's ground controls by name, the same way for every aircraft: `Door(n)`, `Chocks`, `GPU`, `ParkingBrake`. The profile says how:

- **Default:** the exits by `TOGGLE_AIRCRAFT_EXIT` with their index from 1, toggled only when not as wanted; the parking brake by `PARKING_BRAKES`, likewise. No chocks or GPU.
- **Fenix A320 family** (measured live on the Fenix A319, 2026-10-04): the main door and the parking brake by the default key events; chocks and its GPU through its EFB API (`efb` actions: `fenix.efb.chocks`, `groundservice.groundpower`, GraphQL `writeBool` on port 8083, as its EFB does; a write to `L:B_CONFIG_CHOCKS` or `L:B_CONFIG_GPU` does not stick); read back from those L:vars. With the chocks off the Fenix reads its parking brake released.

```go
ctl := systems.NewControls(client, 0)
ctl.Use(profile) // systems.For(the aircraft)
if ctl.Can(systems.Chocks) {
	ctl.Set(systems.Chocks, false, reader.State()) // remove them
}
ctl.Set(systems.Door(0), true, reader.State()) // open the main door
```

A profile's `doors` names its exits. As names (`["Door 1", "Door 2"]`) they go in the order of EXIT OPEN and TOGGLE_AIRCRAFT_EXIT (`Door(0)` is exit 1): "Door 1"…"Door 4" by default. As objects they name each door's exit (`Profile.Exits`): the Fenix A319's passenger doors `[{"name":"L1","exit":1},{"name":"L2","exit":4},{"name":"R1","exit":5},{"name":"R2","exit":8}]` (measured 2026-10-05; exits 2, 3, 6, 7, 12 and 13 move but are no passenger door, not named yet). TOGGLE_AIRCRAFT_EXIT k toggles EXIT OPEN:k-1, so each door reads and toggles its exit. Their number is how many it has. `State.DoorsOpen` and `DoorNames` are all of them (`Doors` keeps the first four).

`State` reads `Chocks` and `GPU`, with `HasChocks` and `HasGPU` when the model has them. `Can` tells the app which buttons to show; a control the profile does not give returns `ErrNoControl`.

`NewControls(client, 0)` takes its client event and data definition IDs from `DefaultControlBase` (0x7B00), a block of `ControlIDs` (64); past that, `ErrNoIDs`. After a reconnect call `Reset(client)` (nil keeps the client); `Reader.Reset(client)` works the same way.

## Ground services

The sim's own ground services for the user aircraft are requested by name with `Controls.Request`: `Jetway` (`TOGGLE_JETWAY`, at a parking spot; asked again, sent away), `Stairs` (`TOGGLE_RAMPTRUCK`), `Baggage` (`REQUEST_LUGGAGE`), `Catering` (`REQUEST_CATERING`), `PowerSupply` (`REQUEST_POWER_SUPPLY`), `FuelTruck` (`REQUEST_FUEL_KEY`, at a parking spot) and `Pushback` (`TOGGLE_PUSHBACK`): the standard key events (MSFS 2024 SDK Key Events) by default, a model's own way where its profile gives one. `State` reads the pushback: `PushbackAttached`, `PushbackAvailable`, `PushbackWait` (Services Variables). An app that drives GSX uses it instead where GSX runs. A profile gives an empty action (`{}`) for a service its aircraft does not have, so `Can` reports false and `Request` / `Set` return `ErrNoControl`: the C172 G1000 has the fuel truck only (no jetway, stairs, baggage loader, catering, ground power unit or pushback tug).

## Copilot callouts

`State` carries what a copilot calls on the take-off roll and the landing roll:

- `SpoilersArmed` and `SpoilersPct`, the higher of the left and right ground spoilers deployed (`spoilersArmed`, `spoilersPct`; `SPOILERS ARMED`, `SPOILERS LEFT/RIGHT POSITION`): "spoilers" on touchdown.
- Per engine 1–4: `Reverser[i]` engaged and `ReverserPct[i]` nozzle deployed (`Reverser(n)`, `ReverserPct(n)`; `GENERAL ENG REVERSE THRUST ENGAGED:n`, `TURB ENG REVERSE NOZZLE PERCENT:n`): "reverse green".
- Per engine 1–4: `N1[i]` (`N1(n)`; `TURB ENG N1:n`, percent): "thrust set" once stable.
- `FlapsSaid`: the flap lever's position as said, from the profile's `flapDetents` by `FLAPS HANDLE INDEX`. The A320 family has "zero", "one", "two", "three", "full", and the 737 base profile "up", "1", "2", "5", "10", "15", "25", "30", "40". It is "" when the profile gives none.
- `DAFt` (`DECISION ALTITUDE MSL`) and `DHFt` (`DECISION HEIGHT`, radio minimums): "one hundred above" and "minimums". A model with its own (an MCDU's) overrides them.
- The landing lights are a control: `Controls.Set(LightLanding, on, state)` sends `LANDING_LIGHTS_ON` or `LANDING_LIGHTS_OFF`. The Fenix sets its switch `L:S_OH_EXT_LT_LANDING_BOTH` to 2 (on) or 1 (off), not yet measured. An action may give its own `on` and `off` values (a switch of more positions) and an `offEvent`.

These are the default SimVars and have not been measured live yet. A model that drives its own (the Fenix may) overrides them in its profile like any other value.

## Autopilot and flight controls

`State.AP` is the autopilot, and `Controls` operates it, by generic names. The default profile uses the standard SimVars and key events (SDK: Autopilot/Assistant Variables; Autopilot/Flight Assist, Flight Control, Engine and Landing Gear events). An add-on with its own FCU (the Fenix) overrides the same names in its profile JSON.

| Name | Read (`State.AP`) | Operate |
|---|---|---|
| `apMaster`, `fd`, `athr` | `AUTOPILOT MASTER`, `…FLIGHT DIRECTOR ACTIVE`, `…THROTTLE ARM` | `Set`: `AUTOPILOT_ON`/`OFF`, `TOGGLE_FLIGHT_DIRECTOR`, `AUTO_THROTTLE_ARM` (toggled when it differs) |
| `athrActive` | `AUTOPILOT MANAGED THROTTLE ACTIVE` | — |
| `apHeadingSel`, `apAltitudeSel`, `apVSSel`, `apSpeedSel`, `apMachSel` | `…HEADING LOCK DIR`, `…ALTITUDE LOCK VAR`, `…VERTICAL HOLD VAR`, `…AIRSPEED HOLD VAR`, `…MACH HOLD VAR` | `SetValue`: `HEADING_BUG_SET`, `AP_ALT_VAR_SET_ENGLISH`, `AP_VS_VAR_SET_ENGLISH`, `AP_SPD_VAR_SET`, `AP_MACH_VAR_SET` (Mach × 100) |
| `apHeadingManaged`, `apSpeedManaged`, `apAltitudeManaged`, `apVSManaged` | the slot index is 2 | `Set`: on pushes (slot 2), off pulls (slot 1): `HEADING_SLOT_INDEX_SET` … |
| `apHeadingHold`, `apAltitudeHold`, `apVSHold`, `apFLC`, `apSpeedHold`, `apMachHold`, `apNav`, `apApproach`, `apGlideslope` | the holds engaged | `Set`: `AP_HDG_HOLD_ON`/`OFF`, `AP_ALT_HOLD_…`, `AP_VS_…`, `FLIGHT_LEVEL_CHANGE_…`, `AP_AIRSPEED_…`, `AP_MACH_…`, `AP_NAV1_HOLD_…`, `AP_APR_HOLD_…` |
| `apLoc` | none by default | `Set`: `AP_LOC_HOLD_ON`/`OFF` |
| `apApproachArmed`, `apGSArmed`, `apAltitudeArmed` | `…APPROACH ARM`, `…GLIDESLOPE ARM`, `…ALTITUDE ARM` | — |

The flight controls are actions for a pilot flying by hand: `SetValue(Elevator, …)`, `Aileron` and `Rudder` take −100…100 (nose up, right roll, right yaw positive) as `AXIS_ELEVATOR_SET`, `AXIS_AILERONS_SET` and `AXIS_RUDDER_SET`. `Throttle` (all engines) or `ThrottleN(n)` take 0…100, clamped, as `AXIS_THROTTLE_SET` or `AXIS_THROTTLEn_SET` −16383 (idle) to +16383 (full): `scale` 327.66, `offset` −16383, `min` 0, `max` 100. The axis range was measured live on the stock C172 (0 sent put the lever at 50 %). `FlapsLever` takes 0…100 of its travel (`FLAPS_SET`, the nearest detent). `FlapsUp` and `FlapsDown` move one detent. `Set(GearDown, …)` sends `GEAR_DOWN` or `GEAR_UP`, and `Set(SpoilersArmed, …)` sends `SPOILERS_ARM_ON` or `SPOILERS_ARM_OFF`.

An action whose event carries a value has `"value": true`, with `"scale"` multiplying it. A negative value is sent as its two's complement. Not measured live yet: which slot means managed (2 as the stock Airbus uses it is assumed), negative vertical speeds, and the elevator axis's sign.

### Cockpit controls

Controls for a light aircraft's panel (Stream Deck keys), by generic name (`cockpit.go`). The default profile gives the generic actions on every aircraft. The stock C172 G1000 adds the magnetos, the standby battery and the take-off trim, and reads every value. The default reads none of these values: a SimVar the sim rejects would cost every aircraft its reading, and they are not checked live.

| Name | Do | Operate | Read (`State.Values`, C172) |
|---|---|---|---|
| `magnetos` | `SetValue` 0 off, 1 right, 2 left, 3 both, 4 start; `Set` on = both, off = off; `Press` = both | C172: `MAGNETO1_OFF`, `_RIGHT`, `_LEFT`, `_BOTH`, `_START` (data 1) | `RECIP ENG RIGHT MAGNETO:1` + `RECIP ENG LEFT MAGNETO:1` as 0–3 (`"combine": "bits"`); start reads 3 with `starter1` on |
| `battery` | `Set` | C172: `MASTER_BATTERY_ON` / `MASTER_BATTERY_OFF` | `battery` (the default's) |
| `avionicsBus1`, `avionicsBus2` | `Set` | C172: `ELECTRICAL_BUS_TO_BUS_CONNECTION_TOGGLE` (6, 1) and (7, 1), toggled only when the bus' power differs | the bus volts ≥ 1 V (above) |
| `fuelPump` | `Set` | C172: `FUELSYSTEM_PUMP_ON` / `_OFF` 1 | `fuelPump` |
| `fuelSelector` | `SetValue` 1 all (BOTH, assumed), 2 left, 3 right | C172: `FUEL_SELECTOR_SET` | `fuelSelector` |
| `mixture1` | `SetValue` 0…100 | C172: `MIXTURE_SET` 0…16383 | `mixture1` (percent) |
| `xpdrState` | `Set` on ALT (4), off standby (1); `SetValue` 0–4 | C172: `TRANSPONDER STATE:1` written | `xpdrState` (the default's) |
| `alternator` | `Set` | `ALTERNATOR_ON` / `ALTERNATOR_OFF` | `GENERAL ENG MASTER ALTERNATOR:1` |
| `standbyBattery` | `Set` | C172: `TOGGLE_MASTER_BATTERY` 2, toggled when it differs (assumed; conflicts with `starterVolts` on battery 2, live 2027-01-01; to check live) | `ELECTRICAL MASTER BATTERY:2` |
| `pitotHeat` | `Set` | `PITOT_HEAT_ON` / `PITOT_HEAT_OFF` | `PITOT HEAT` |
| `elevatorTrim` | `SetValue` −100…100 (nose up positive) | `ELEVATOR_TRIM_SET` −16383…16383 | `ELEVATOR TRIM PCT` (percent) |
| `elevatorTrimUp`, `elevatorTrimDown` | `Press` | `ELEV_TRIM_UP`, `ELEV_TRIM_DN` | — |
| `elevatorTrimTakeoff` | `Press` | C172: `ELEVATOR_TRIM_SET` 0 | — |
| `throttle` | `SetValue` 0…100 | `AXIS_THROTTLE_SET` −16383…16383 (as above; live) | `GENERAL ENG THROTTLE LEVER POSITION:1` (percent) |
| `baro` | `SetValue` hPa | `KOHLSMAN_SET` (hPa × 16) | `KOHLSMAN SETTING MB:1` (millibars) |
| `apHeadingSel`, `apAltitudeSel`, `apVSSel`, `apSpeedSel` | `SetValue` | as in the table above | as in the table above (the default's) |

An action's `"args"` gives its event two to five data (`[6, 1]`), sent as `TransmitClientEventEx1` for on and off alike; with `toggle`, only when the state differs. The client needs `ControlClientEx1`, else `ErrNoEx1`.

An action's `"positions"` is a rotary switch with one key event per position, each sent with `data` (default 1). `SetValue(name, v)` sends position v (`ErrNoPosition` outside them), `Set` sends position `on` (default 1) or `off` (default 0), and `Press` sends position `on`.

Checked live on the stock C172: `MAGNETO1_OFF`, `MAGNETO1_BOTH`, `MAGNETO1_START` (2026-12-31); `MASTER_BATTERY_ON`/`OFF`, `ALTERNATOR_ON`/`OFF`, the avionics bus links, `FUELSYSTEM_PUMP_ON`/`OFF` 1, `MIXTURE_SET` and `TRANSPONDER STATE:1` = 4 (sim-remote, 2026-12-16). Not checked live: the fuel selector, `MAGNETO1_RIGHT` and `MAGNETO1_LEFT`, the standby battery as battery 2, the pitot heat, the trim events and the trim's sign, the take-off trim as neutral (0, assumed), `KOHLSMAN_SET` and every value read here, and the autopilot modes and values on the C172.

## EFB

A profile's `efb` is where the aircraft serves its tablet over HTTP: the Fenix's EFB on port 8083 (`{"port": 8083, "path": "/"}`, plain HTTP, all interfaces); none in the default.

## Type bases, cabin signs and counted buttons

Profiles come in layers: the default for any aircraft, then a base for the aircraft's type, then the model's profile where it differs. A base has `"base": true` and matches by type (`a320-family.json`: ATC TYPE A318 to A321, A20N, A21N, or the title). It is used alone when no model's profile matches. A model's profile names its base with `"extends"`: the Fenix extends "A320 family".

| Name | Base (A320 family) | Fenix A319 (measured 2026-10-05) |
|---|---|---|
| `seatbelts` | CABIN SEATBELTS ALERT SWITCH; CABIN_SEATBELTS_ALERT_SWITCH_TOGGLE | read the standard variable (it follows); set L:S_OH_SIGNS 0/1 |
| `noSmoking` | CABIN NO SMOKING ALERT SWITCH; CABIN_NO_SMOKING_ALERT_SWITCH_TOGGLE | L:S_OH_SIGNS_SMOKING 0 off, 1 auto, 2 on (the standard stays 0) |
| `extPower` | EXTERNAL POWER ON:1; TOGGLE_EXTERNAL_POWER 1 | the ON light L:I_OH_ELEC_EXT_PWR_L; pressed on the counted L:S_OH_ELEC_EXT_PWR |
| `cabinCall` | none | pressed on the counted L:S_OH_CALLS_ALL |
| cargo doors | none | "FWD cargo" exit 9 (EXIT OPEN:8), "AFT cargo" exit 10 (EXIT OPEN:9), moved through the EFB: `doors.cargo.forward`, `doors.cargo.aft` |

A door object may carry `"efb"`: that door moves through the tablet (`Profile.DoorEFB`), not TOGGLE_AIRCRAFT_EXIT. An action's `"counter"` is a push button counted up, as FSUIPC's presets press it: from an even count to +1 (press), then +2 (release). Its count is read as the value `<action>Counter`. `Controls.Press(name, now)` presses a control once whatever its state (`cabinCall`). `Controls.SetValue(name, v, now)` sets a many-way switch (`noSmoking` 2).

### Knobs: push and pull, relative encoders

An FCU knob pushed and pulled on one variable (for example the Fenix's `S_FCU_SPEED`: +1 push, −1 pull, 0 released) is a press with values: `{"press": "L:S_FCU_SPEED", "on": 1, "off": -1}`. `Set(name, true)` presses it with `on`, `Set(name, false)` with `off`, and each is released to 0. Without `on`/`off`, a press writes 1.

A relative encoder (for example the Fenix's `E_FCU_SPEED`, a counter turned a click at a time) is set with `SetValue`. Its action names the counter, the value showing the setting and its step: `{"encoder": "L:E_FCU_SPEED", "display": "fcuSpeed", "step": 1}`. The profile reads both as values: the display (`"fcuSpeed": {"vars": ["L:N_FCU_SPEED"]}`) and the counter as the action's name with `Encoder` (`"apSpeedSelEncoder": {"vars": ["L:E_FCU_SPEED"]}`). `SetValue` moves the counter by the clicks from the value shown to the one wanted. With `"wake": true`, a display that reads 0 is taken as dashed (the Fenix's managed heading shows nothing until turned). One click wakes it, and `SetValue` returns `ErrEncoderWoken`: call it again with a state read after it.

### Reversers and brakes

`Set(Reversers, on)` puts the thrust reversers out or stows them on all engines (`SET_REVERSE_THRUST_ON` / `_OFF`). The throttles then set the reverse thrust. `SetValue(ReverseThrust, v)` sets it 0…100 (reverse idle to full; the default writes the throttles); the pilot uses it, never the throttles, while the reversers are out, so an aircraft whose lever is both (the Fenix: 1 reverse idle, 0 full) maps it on its own (`"set"` with `"scale": -0.01, "offset": 1`). Pressing a `set` action writes its `on` value. The value reads as any engine's `GENERAL ENG REVERSE THRUST ENGAGED`. `SetValue(BrakeLeft, v)` and `SetValue(BrakeRight, v)` set the wheel brakes 0…100 (`AXIS_LEFT/RIGHT_BRAKE_SET`, −16383 for none to +16383 for full: `scale` 327.66 and `offset` −16383). An action's `offset` is added after its `scale`. A `set` action takes them too: `SetValue` writes the value times `scale` plus `offset`, and `also` lists further variables it writes the same value to. For example, the Fenix's thrust levers are one L:var each (0 max reverse, 1 reverse idle, 2 idle, 3 CL, 4 FLX/MCT, 5 TOGA): `{"set": "L:A_FC_THROTTLE_LEFT_INPUT", "also": ["L:A_FC_THROTTLE_RIGHT_INPUT"], "scale": 0.03, "offset": 2}` maps throttle 0…100 to idle…TOGA.

## Airbus cockpit controls and named positions

Controls for an airliner's overhead, pedestal and FCU, as a tablet or a Stream Deck presses them, by generic name (`airliner.go`). The default and the A320 family base give none, so `Can` is false on other aircraft. Three profiles give them: the Fenix A320 family (`fenix-a320.json`, new names added), and two new ones, `flybywire-a32nx.json` ("FlyByWire A32NX": package `flybywire-aircraft-a320-neo`, or a title with `A320neo FlyByWire` or `A32NX`; it extends "A320 family") and `flybywire-a380x.json` ("FlyByWire A380X": package `flybywire-aircraft-a380`, or a title with `A380X`, `A380 FlyByWire` or `A380-800 FlyByWire`; no base). The packages and titles are assumed.

**Nothing in this section is checked live.** Sources: the Fenix mappings come from FSUIPC7's `events.txt` (third party). The earlier Fenix measurements were on the A319 only. The FlyByWire mappings come from FlyByWire's [A32NX](https://docs.flybywiresim.com/aircraft/a32nx/a32nx-api/a32nx-flightdeck-api/) and [A380X](https://docs.flybywiresim.com/aircraft/a380x/a380x-api/a380x-flight-deck-api/) flight deck API pages, which describe the development versions.

Names that already had an action keep it on every profile: `apMaster`, `fd`, `athr`, `apLoc`, `apApproach`, the managed pushes, `gearDown`, `flapsUp`/`flapsDown`, `spoilersArmed`, `pitotHeat`, `lightLanding`, and the base's `extPower` and `seatbelts`. The FCU's keys are new names of their own.

| Name | Do | Fenix (L:vars) | A32NX | A380X |
|---|---|---|---|---|
| `battery` | `Set` | `S_OH_ELEC_BAT1`, `BAT2` | `A32NX_OVHD_ELEC_BAT_1_PB_IS_AUTO`, `_2_` | also `_ESS_`, `_APU_` |
| `extPower` | `Set` | (as before) | (the base's) | `A32NX_OVHD_ELEC_EXT_PWR_1_PB_IS_ON` to `_4_` |
| `seatbelts` | `Set` | (as before) | (the base's) | `CABIN_SEATBELTS_ALERT_SWITCH_TOGGLE` |
| `apuMaster`, `apuBleed` | `Set` | `S_OH_ELEC_APU_MASTER`, `S_OH_PNEUMATIC_APU_BLEED` | `A32NX_OVHD_APU_MASTER_SW_PB_IS_ON`, `A32NX_OVHD_PNEU_APU_BLEED_PB_IS_ON` | as A32NX |
| `apuStart` | `Press` | `S_OH_ELEC_APU_START` counted | `A32NX_OVHD_APU_START_PB_IS_ON` 1 | as A32NX |
| `apuAvailable` | read | — | `A32NX_OVHD_APU_START_PB_IS_AVAILABLE` | as A32NX |
| `adirs` | named `off` 0, `nav` 1 | `S_OH_NAV_IR1_MODE` to `IR3` | `A32NX_OVHD_ADIRS_IR_1_MODE_SELECTOR_KNOB` to `_3_` | as A32NX |
| `emerExit` | named `arm`, `off` | `S_OH_INT_LT_EMER` 1, 0 | `XMLVAR_SWITCH_OVHD_INTLT_EMEREXIT_POSITION` 1, 2 | as A32NX |
| `fuelPumps` | `Set` | `S_OH_FUEL_LEFT_1`, `_2`, `CENTER_1`, `_2`, `RIGHT_1`, `_2` | — | — |
| `pack1`, `pack2` | `Set` | `S_OH_PNEUMATIC_PACK_1`, `_2` | `A32NX_OVHD_COND_PACK_1_PB_IS_ON`, `_2_` | as A32NX |
| `antiIceEng` | `Set` | `S_OH_PNEUMATIC_ENG1_ANTI_ICE`, `ENG2` | — | `ANTI_ICE_SET_ENG1` to `4` |
| `antiIceWing` | `Set` | `S_OH_PNEUMATIC_WING_ANTI_ICE` | — | — |
| `lightNose` | named `takeoff`, `taxi`, `off` | `S_OH_EXT_LT_NOSE` 2, 1, 0 | `LIGHTING_LANDING_1` 0, 1, 2 | — |
| `lightRwyTurn`, `lightWing` | `Set` | `S_OH_EXT_LT_RWY_TURNOFF`, `S_OH_EXT_LT_WING` | — | — |
| `engMode` | named `start` 2, `norm` 1 | `S_ENG_MODE` | `TURBINE_IGNITION_SWITCH_SET1`, `SET2` | `SET1` to `SET4` |
| `engMaster1` … `4` | `Set` | `S_ENG_MASTER_1`, `_2` | `FUELSYSTEM_VALVE_OPEN` / `_CLOSE` with the engine's number | as A32NX; 3 and 4 are not on the page (to check) |
| `flapsHandle` | named `zero` … `full` | `S_FC_FLAPS` 0–4 | — | — |
| `autobrake` | named | `lo`, `med`, `max`: `S_MIP_AUTOBRAKE_LO`, `_MED`, `_MAX` pressed | `lo`, `med`, `max`: `A32NX.AUTOBRAKE_BUTTON_LO`, `_MED`, `_MAX` | `off` 0, `btv` 1, `lo` 2, `hi` 5: `A32NX_AUTOBRAKES_SELECTED_MODE` |
| `autobrakeRto` | `Press` | — | — | `A32NX_OVHD_AUTOBRK_RTO_ARM_IS_PRESSED` |
| `toConfig` | `Press` | `S_ECAM_TO` | `A32NX_BTN_TOCONFIG` | as A32NX |
| `ecam` | named `eng`, `bleed`, `elec`, `hyd`, `fuel`, `apu`, `door`, `wheel` | `S_ECAM_BLEED` … `S_ECAM_WHEEL` pressed; no `eng` (`S_ECAM_ENGINE` is counted) | `A32NX_ECAM_SD_CURRENT_PAGE_INDEX` 0, 1, 3, 4, 5, 6, 8, 9 | the same L:var, 0, 2, 6 (AC), 10, 8, 1, 5, 9 |
| `tcas` | named `tara` 2, `ta` 1, `standby` 0 | `S_XPDR_MODE` | `A32NX_SWITCH_TCAS_POSITION` | — |
| `xpdrMode` | named `standby` 0 | `S_XPDR_OPERATION` | `A32NX_TRANSPONDER_MODE` | — |
| `ndMode`, `ndRange` | named `ils` … `plan` (0–4), `10` … `320` (0–5) | `S_FCU_EFIS1_ND_MODE`, `_ND_ZOOM` | `A32NX_FCU_EFIS_L_EFIS_MODE`, `_RANGE` | — |
| `ndModeInc`/`Dec`, `ndRangeInc`/`Dec` | `Press` | — | — | `A32NX.FCU_EFIS_L_MODE_INC`, `_DEC`, `_RANGE_INC`, `_DEC` |

The mode and range names follow the knobs' order, which is assumed.

**FCU keys** (`Press`; `Set` follows the lamp read as a value of the same name where there is one):

| Name | Fenix | FlyByWire |
|---|---|---|
| `fcuAp1`, `fcuAp2`, `fcuAthr`, `fcuLoc`, `fcuAppr` | `S_FCU_AP1` … counted; lamps `I_FCU_AP1` … | `A32NX.FCU_AP_1_PUSH` …; lamps `A32NX_FCU_AP_1_LIGHT_ON` … (named by the page's pattern) |
| `fcuExped` | `S_FCU_EXPED` counted | A32NX `A32NX.FCU_EXPED_PUSH` |
| `fcuAltButton` | — | A380X `A32NX.FCU_ALT_PUSH`, lamp `A32NX_FCU_ALT_LIGHT_ON` |
| `fcuFd`, `fcuLs` | `S_FCU_EFIS1_FD`, `_LS` counted | `A32NX.FCU_EFIS_L_FD_PUSH` (A380X `A32NX.FCU_FD_PUSH`), `A32NX.FCU_EFIS_L_LS_PUSH` |
| `FCUKnob(knob, op)`: `fcuSpdInc` … `fcuBaroPull` | up and down: a click on `E_FCU_SPEED`, `_HEADING`, `_ALTITUDE`, `_VS`, `E_FCU_EFIS1_BARO` from its count; push −1, pull +1 on `S_FCU_SPEED`, `_HEADING`, `_ALTITUDE`, `_VERTICAL_SPEED`, `S_FCU_EFIS1_BARO_STD` (pull is STD) | `A32NX.FCU_SPD_INC`, `_DEC`, `_PUSH`, `_PULL`, the same for `HDG`, `ALT`, `VS`, and `A32NX.FCU_EFIS_L_BARO_INC`, `_DEC`, `_PUSH`, `_PULL` |

The knob-push values here (−1 push, +1 pull) come from FSUIPC7's list. They are the reverse of the "+1 push" example under "Knobs" above, and neither is measured.

Not mapped, with no way that reads or sets their state: the FlyByWire fuel pumps (the A32NX's `FUELSYSTEM_PUMP_TOGGLE` and `FUELSYSTEM_VALVE_TOGGLE`, the A380X's circuit toggles), the A32NX's engine and wing anti-ice toggles, the A32NX's runway turn-off and wing lights, and the A380X's lights (input events). Also not mapped: the Fenix ECAM ENG key (counted), which Fenix `A_FC_SPEEDBRAKE` value means armed, and the Fenix's own gear and flap L:vars, since those names keep their standard events.

**Named positions.** An action's `"named"` maps position names to the values `SetValue` takes: `{"off": 0, "nav": 1}`. `Controls.SetNamed(name, position)` sets one, and an optional state can follow for a toggle or a counted button. `Controls.Positions(name)` lists the names in the order of their values. `ErrNoPosition` means the control has no such name; its message lists the names it has. Numbers keep working through `SetValue`. On a `positions` switch, each named value must be one of its positions, and `ReadProfile` checks that. A named action with `inSim` steps writes the position's value as the arg.

Also new in the actions:

- A `positions` entry `"L:<var>"` is a button of its own, pressed (1, then 0).
- `Press` on a `press` action writes its `on` value (before: always 1).
- `Press` on an `encoder` action moves the counter `on` clicks (default 1) from its count (`<name>Encoder`).
- An event action's `also` lists further events sent with the same data (not with `offEvent`).

`Controls.SetIDs(n)` gives Controls more than 64 IDs. Operating every control of one of these cockpits maps more than 64 events and variables. Keep `base … base+n-1` free.

## Power-up

`Controls.PowerUp(now)` powers the aircraft up by its profile's `powerUp`: key events in order, each sent only in the state it says, and returns the events sent. Call it with a fresh state (a `Reader`'s) until it sends nothing: a step that waits for another's effect goes on a later call. `ErrNoControl`: the profile has none.

```json
"powerUp": [
  { "event": "AVIONICS_MASTER_2_SET", "data": [1], "unless": ["avionics2"] },
  { "event": "ELECTRICAL_BUS_TO_BUS_CONNECTION_TOGGLE", "data": [7, 1], "if": ["powered", "avionics2"], "unless": ["avionicsBus2"], "once": true }
]
```

- `if`: every value named reads on; `unless`: none does.
- `data`: one datum goes as `TransmitClientEvent`, two to five as `TransmitClientEventEx1` (the client needs `ControlClientEx1`, as pkg/engine's and pkg/manager's have; else `ErrNoEx1`).
- `once`: sent at most once from `Use` or `Reset` on, for a toggle that a state read late would toggle back.

The default: `MASTER_BATTERY_SET 1` unless `battery`, then `AVIONICS_MASTER_SET 1` unless `avionics`. A model's `powerUp` replaces it whole. The stock C172 G1000's guards both avionics buses the same way: avionics bus 1 (electrical bus 6) toggled to bus 1 with (6, 1) while `avionics` is on and `avionicsBus1` dark, avionics bus 2 (bus 7) with (7, 1) while `avionics2` is on and `avionicsBus2` dark.

## The stock C172 G1000

`c172-g1000.json` ("Cessna 172S G1000") matches the stock C172 with the G1000 by its title (`C172SP G1000`, `Skyhawk G1000`, `172 G1000`, `172S G1000`; the titles are to check live). A C172 without "G1000" in its title keeps the default. It gives `class` `ga`, `checklistFamily` "Cessna 172S G1000" and the flap detents `up`, `10`, `20`, `full` (FLAPS HANDLE INDEX 0–3; the lever's stops at 10°, 20° and 30°, Information Manual section 7).

| Value | Read |
|---|---|
| `avionics2` | AVIONICS MASTER SWITCH:2 (avionics switch BUS 2; assumed) |
| `volts` | ELECTRICAL BUS VOLTAGE:1 (over the default: ELECTRICAL MAIN BUS VOLTAGE reads 0 V on a powered C172, live 2026-12-31; the main bus as index 1 is to confirm live) |
| `powered` | ELECTRICAL BUS VOLTAGE:1 ≥ 10 V (as `volts`) |
| `starterVolts` | ELECTRICAL BATTERY VOLTAGE:2 (the starter battery as battery 2: seen live 2027-01-01 at 10.9 V, flat after hours parked with the master on, and the engine did not crank; to check live) |
| `starterReady` | ELECTRICAL BATTERY VOLTAGE:2 ≥ 22 V (an estimate from that live check; no read source) |
| `avionicsBus1` | ELECTRICAL BUS VOLTAGE:6 ≥ 1 V (avionics bus 1 is electrical bus 6, live 2026-12-31) |
| `avionicsBus2` | ELECTRICAL BUS VOLTAGE:7 ≥ 1 V (avionics bus 2 is electrical bus 7; BUS VOLTAGE:n is rejected, exception 7) |
| `apPowered` | CIRCUIT AUTOPILOT ON (assumed) |
| `mixture1` | GENERAL ENG MIXTURE LEVER POSITION:1 (percent) |
| `fuelSelector` | FUEL TANK SELECTOR:1 (1 all, BOTH assumed; 2 left, 3 right) |
| `fuelPump` | GENERAL ENG FUEL PUMP SWITCH:1 |

**In-sim bus links.** With the in-sim bridge, `avionicsBus1` and `avionicsBus2` read the links from bus 1 to buses 6 and 7 instead, and their actions are exact. Over SimConnect the links read wrong (live 2027-01-01). The bridge path is not checked live. See [In-sim add-on API](insim-bridge.md#the-stock-c172-g1000).

**Power-up.** `AVIONICS_MASTER_SET` alone leaves avionics bus 2 dark, and the autopilot (`AP_MASTER`) then does nothing. The C172's power-up is the battery, the avionics master, `AVIONICS_MASTER_2_SET 1`, and, while avionics switch 2 is on with the main bus powered and bus 7 under 1 V, `ELECTRICAL_BUS_TO_BUS_CONNECTION_TOGGLE` (7, 1) once: it toggles, so only in that state.

**Autopilot power.** A profile that reads `apPowered` sets `State.AP.PowerKnown` and `Powered`; `AP.Usable()` is false only when the power is read and off. pkg/pilot does not trust an autopilot that is not usable.

**Handbook speeds.** A profile's `vSpeeds` are its type's operating speeds (`State.VSpeeds`, KIAS): `vr`, `vx`, `vy`, `cruiseClimbMin`/`Max`, `approachFlapsUpMin`/`Max`, `approachFlapsFullMin`/`Max`, `bestGlide`, `vno`, `vne`, and `vfe` by detent as said. The C172's are from the Cessna Model 172S Nav III Information Manual (original issue 25 February 2005, revision 3 12 October 2006, 172SPHAUS-03; [kerrville.cap.gov copy](https://kerrville.cap.gov/media/cms/C172SP_IM_2005_navIII_B45C89F810DC8.pdf)) at 2550 lb:

| Speed | KIAS | Where |
|---|---|---|
| VR (lift nosewheel) | 55 | Section 4, Normal Takeoff (p. 4-19) |
| VX, VY (sea level) | 62, 74 | Section 4, Airspeeds for Normal Operation (p. 4-5) |
| Normal climb, flaps up, sea level | 75–85 | same |
| Normal approach, flaps up / flaps full | 65–75 / 60–70 | same |
| Best glide (maximum glide) | 68 | Section 3, Airspeeds for Emergency Operation (p. 3-5) |
| VFE flaps 10° / 10° to full | 110 / 85 | Section 2, Figure 2-1 Airspeed Limitations (p. 2-4) |
| VNO, VNE | 129, 163 | same |

None of the C172 profile is measured live yet.
