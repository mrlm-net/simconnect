---
title: "In-sim add-on API"
description: "Run code in the simulator's own JavaScript with pkg/insim: one Community package, one CommBus protocol, handlers by name (simvar, weather, metar, airport, magvar, boundaries, ping), a generic Go Client.Call with typed wrappers, and profile entries in pkg/systems."
order: 10
section: "aircraft"
---

# In-sim add-on API

Some things SimConnect cannot do. Some variables read wrong over it, MSFS 2024 gives it no way to set the weather, no METAR of other stations and no airspace records. The simulator's own JavaScript can do all of these. `pkg/insim` is one API for running such code there. It is MSFS 2024 only and opt-in: nothing changes until a host installs the package and uses a client.

The API has three parts:

- **The package:** one Community package. Its core script is loaded by the EFB with every flight and shows no app. The core loads the **handlers**, one file each.
- **The protocol:** one ask and answer format over SimConnect's CommBus. An ask names its handler.
- **The Go side:** `insim.Client` with a generic `Call`, and typed wrappers on top. The wrappers are `insim.SimVars` (handler `simvar`), `weather.Weather` (`pkg/insim/weather`: `weather`, `metar`) and `facility.Facility` (`pkg/insim/facility`: `airport`, `magvar`, `boundaries`).

## Handlers

| Handler | Version | Go wrapper | Does |
|---|---|---|---|
| `ping` | 1 | `Client.Refresh`, `Client.Need` | Answers the core's version and its handlers. It is part of the core. |
| `simvar` | 1 | `insim.NewSimVars(c)`: `Run`, `Get`, `Set` | Reads and writes A:, L: and B: vars and K: events, as ordered steps. Some vars need a setup var first. |
| `weather` | 1 | `weather.New(c)`: `List`, `Set` | Lists the sim's weather presets and applies one, or live weather. |
| `metar` | 1 | `weather.New(c)`: `Metar`, `MetarAt` | Any station's METAR, by ICAO or the nearest to a position, raw and decoded. |
| `airport` | 1 | `facility.New(c)`: `Airport` | An airport's facility data: position, names and city, runways with ILS, frequencies, magnetic variation. |
| `magvar` | 1 | `facility.New(c)`: `MagVar` | An airport's magnetic variation, its ILSs' first. |
| `boundaries` | 1 | `facility.New(c)`: `Boundaries` | The airspaces near a point, as `pkg/airspace` records. |

`metar`, `airport`, `magvar` and `boundaries` are a generic port of an in-sim bridge that has run since 2026-12. Its measured facts are below.

**How the handlers are split:**

- **`weather` and `metar`:** separate handlers, because one sets the sim's weather and the other reads station reports. One Go package, `pkg/insim/weather`, wraps both.
- **`metar`:** one handler takes `{"icao"}` or `{"lat", "lon"}`. It replaces the separate `metar` and `metarAt` asks.
- **Facility handlers:** `airport`, `magvar` and `boundaries` share one file (`facility.js`) and its facility listener. `pkg/insim/facility` wraps them. `magvar` is also a field of `airport`; its own handler keeps the answer small.

## What was measured

Measured live on the MSFS 2024 stock C172 G1000, 2027-01-01:

- Avionics buses 6 and 7 are fed from bus 1 by links (`ELECTRICAL_BUS_TO_BUS_CONNECTION_TOGGLE` bus, 1).
- Over SimConnect, BUS CONNECTION ON:6, :7, :6:1 and :1:6 all read 1 while the links are off. `ELECTRICAL BUS CONNECTION ON:…` gives exception 7. BUS LOOKUP INDEX cannot be set (it reads back 0). Bus 6's voltage does not follow its link.
- Power is not the cause. With the battery on and both links off (as read in the sim), BUS CONNECTION ON:6, :7, :6:1, :7:1, :1:6 and :1:7 all read 1 over SimConnect, the same as with the battery off.
- Voltage tells nothing about a link: ELECTRICAL BUS VOLTAGE:6 read 24.5 V with link 6 off. Do not use a bus's voltage as a fallback for its link's state.
- In the sim's JS the link reads right: `SimVar.SetSimVarValue('A:BUS LOOKUP INDEX','number',1)`, wait 150 ms, then `SimVar.GetSimVarValue('BUS CONNECTION ON:6','bool')`. The aircraft's XML does the same with `(A:1:BUS CONNECTION ON:n)`, the bus pushed first.

Measured earlier with a single-purpose script built the same way (2026-12-30 and 2026-12-31):

- Answers must go out by `Coherent.call('COMM_BUS_SIMCONNECT_CALLBACK', event, data)`. The CommBus listener's own call is never answered in this sim version.
- The listener made when the EFB loads goes deaf later. The core makes a fresh one every 20 s.
- The weather presets are set through the sim's UI library: `coui://html_UI/Global/lib.js`, its export that registers `JS_LISTENER_WEATHER`, then `ASK_WEATHER_LIST` and `CUSTOM_WEATHER_PRESET_CHANGED` with the preset's index (0 is live weather). The `weather` handler is a port of that script.

Measured with the in-sim bridge that `metar`, `airport`, `magvar` and `boundaries` are ported from (MSFS 2024 SU4, 2026-12):

- **METAR:** `GET_METAR_BY_IDENT` and `GET_METAR_BY_LATLON` give the sim's decoded METAR.
  - Its "no value" is −2147483648.
  - Wind units are coded 0 kt, 1 m/s, 2 km/h; visibility units 0 metres, 1 statute miles.
- **Airport:** `LOAD_AIRPORT` with the ICAO as the sim writes it (`"A      LKPR "`) answers on the facility listener's `SendAirport`.
  - The keys it gives include `icao`, `name`, `lat`, `lon`, `altitude`, `region`, `city`, `magvar`, `towered`, `frequencies` (`name`, `freqMHz`), `runways` (`direction`, `designation`, the ILS frequencies with `magvar`), `transitionAlt`, `transitionLevel` and `iata`.
  - Names and cities can be translation keys (`TT:…`).
- **Magnetic variation:** an airport's own and its ILS's can disagree. EDDM's own says 2.7° W, its ILS 3.4° E.
- **Airspaces:** `START_NEAREST_SEARCH_SESSION` 5, then `SEARCH_NEAREST`, answers on `NearestSearchCompleted`.
  - That answer can come before `SEARCH_NEAREST` has given its search ID. The handler keeps an early answer until its ID is known, and finishes each search once.
  - A search can list one airspace several times.
  - A 50 km search over Czechia held 375; at a cap of 60 the Ruzyne CTR was left out, so the cap is 500.
- **The facility listener:** its ready callback may never fire, so the handlers go on after 1 s.

Everything else on this page is **not checked live**. That covers:

- this package: its core, the loading of handler files by `<script>` elements beside the core, and the handlers as shipped here;
- B: vars and K: events;
- every profile entry that uses the API.

## The package

| | |
|---|---|
| Folder in Community | `mrlm-simconnect-insim` (`insim.Folder`). **Stable:** it keeps this name in every version, so a host can find it, check it and remove it |
| Version | `insim.PackageVersion` (1.0.0) |
| Core | `html_ui/efb_ui/efb_apps/mrlm_insim/mrlm_insim.js` (`insim.ScriptPath`) |
| Handlers | `html_ui/efb_ui/efb_apps/mrlm_insim/handlers/<name>.js` (`insim.HandlersPath`) |

`addons.Find` gives the packages path, and `insim.Install` writes the package under it:

```go
in, err := addons.Find()
if err != nil { /* no simulator installed */ }
if insim.Installed(in.Packages) != insim.PackageVersion {
    err = insim.Install(in.Packages) // the sim closed: it loads the package with its next start
}
```

`Install` writes the files, `layout.json` and `manifest.json`:

- An older copy, or one with no readable version, is replaced whole.
- The current version and a newer one are left as they are, so `Install` can be called on every start. Two programs built on different SDK versions don't replace each other's copy: the newest stays. `InstallForce` replaces a newer copy too.
- A folder of that name that holds another package is left alone (`ErrForeignFolder`).

`Uninstall` removes the package, and `Installed` gives the version installed ("" none).

**Moving from an app's own in-sim package:** once this package is installed, remove the app's old package folder from Community (with the sim closed), so two packages never answer the same sim. An old package listening on other CommBus events does no harm to this protocol, but it runs a second listener and a second set of searches in the sim.

## The protocol

Both events carry JSON strings. Asks go on `mrlm.insim.ask` (`insim.AskEvent`) to JavaScript. Answers and the hello come back on `mrlm.insim.answer` (`insim.AnswerEvent`).

```json
{"id": "17", "handler": "simvar", "req": {"steps": [{"op": "get", "var": "BUS CONNECTION ON:6", "unit": "bool"}]}}
{"id": "17", "handler": "simvar", "version": 1, "ok": true, "res": {"values": [0]}}
{"id": "18", "handler": "radar", "version": 1, "ok": false, "code": "unknown_handler", "error": "no handler radar"}
{"kind": "hello", "version": 1, "ok": true, "handlers": {"ping": 1, "simvar": 1, "weather": 1}, "failed": []}
```

- `version` in every message is the core's protocol version (`insim.ProtocolVersion`).
- A large answer comes in parts (see below).
- `handlers` maps each handler to its own version.
- `failed` lists the handler files that did not load.
- The hello goes out once the handler files are loaded.
- Asks that arrive before then wait for the loading.

Core rules:

- It runs asks one at a time, whatever their handler, so another ask cannot change a setup var such as BUS LOOKUP INDEX half way.
- It runs an ID only once. If the same ID comes again, it sends the answer again, or sends nothing while the ask is still running. It forgets an ID after 60 s.
- It makes a fresh CommBus listener every 20 s.
- It answers an ask that runs longer than 20 s with `"ok": false, "code": "timeout"`, so a handler stuck on a sim call cannot hold up the asks after it.
- The EFB loads every script in the app folder itself, and the core loads the handlers too (seen live in MSFS 2024). Each handler file starts with the core's `once` guard, so it runs only once.

### Answers in parts

One `Coherent.call` of several MB is lost on the way: a 3.9 MB boundaries answer never reached Go (measured live, MSFS 2024, 2027-01-01). So the core sends an answer whose JSON is longer than `PART_SIZE` characters (`insim.PartSize`, 16000) in parts, one call each. Smaller answers go as before.

```json
{"kind": "part", "partOf": "17", "handler": "boundaries", "version": 1, "part": 0, "parts": 3, "data": "{\"id\":\"17\",\"handler\":\"boundaries\",\"ok\":true,\"res\":{\"boundaries\":[..."}
```

- `data` is a slice of the whole answer's JSON. `part` counts from 0 up to `parts` − 1. Joined in order, the slices are the answer.
- The limit of 16000 characters is an estimate, not measured. Small answers always arrived and 3.9 MB did not. Nothing in between was tried.
- A cut never falls between the two halves of a surrogate pair.
- When an ask is resent with the same ID, the core sends every part again.
- A part carries no `id`, so a client from before parts leaves it alone. Such a client gets `ErrTimeout` for a large answer, as before. The protocol version stays 1: the ask and answer formats are unchanged, and a new client works with a 1.0.0 core, which never splits.

The Go client joins the parts by ask ID and count, and then decodes the answer:

- It keeps only the parts of an ask still waiting. Duplicates and parts out of range are dropped. A part that gives another count starts the join again.
- Parts can come in any order.
- It holds at most 16 answers at a time, up to `insim.MaxAnswerBytes` (32 MiB) each. A larger answer is dropped, and the ask ends in `ErrTimeout`.
- The parts of an ask are forgotten when the ask ends. An answer with a part missing ends in `ErrTimeout`.
- While parts keep coming, the ask is not resent. A resend would have the core send every part again.

## The Go client

```go
c := insim.New(eng, 0x7C00, insim.Options{}) // eng: *engine.Engine; 0x7C00: a free client event ID for the answers
c.Start()                                    // subscribes to the answers; again after c.Reset(newEng) on a new connection

// the message loop:
if c.Handle(msg) { continue }

// another goroutine (the answers come through the message loop):
var res struct{ Said string }
err := c.Call(ctx, "echo", map[string]string{"say": "hi"}, &res) // any handler: req and res as JSON
v, err := insim.NewSimVars(c).Get(ctx, "BUS CONNECTION ON:6", "bool")
p, err := weather.New(c).Set(ctx, "CLEAR")
```

| Call | Does |
|---|---|
| `Call(ctx, handler, req, res)` | Sends `req` as JSON and decodes the answer's `res` into `res` |
| `CallExtra(…, extra)` | `Call` with a longer wait, for a handler that waits in the sim |
| `Need(ctx, handler, min)` | Checks that the package has `handler` at version `min` or newer. It pings when the handlers are not known yet. Wrappers call it first |
| `Handlers()`, `Has(name)` | The handlers from the hello or a ping (nil: not known yet) |
| `Refresh(ctx)` | Pings for the version and handlers |
| `Present()`, `Version()` | Whether the core was heard since `Start`, and its protocol version |
| `Handle(msg)`, `HandleData(eventID, data)` | Takes the answers, from the message loop |

**It never hangs:**

- **Waiting:** an ask waits `Timeout` (3 s) plus any extra, and is sent again every `Resend` (1 s) with the same ID. A cancelled context ends the wait at once.
- **No package:** if the core was never heard, the ask ends in `ErrNotInstalled` ("bridge not installed"). For `Backoff` (30 s) after that, asks fail at once. They are still sent, so a package that loads later is found by its answer.
- **Lost ask:** if the core was heard before, a lost ask ends in `ErrTimeout`.
- **Old package:** `ErrUpdatePackage` ("update the in-sim package") comes at once when the handler is missing, older than needed, or the core is older. It comes from the handlers known, or from the core's `unknown_handler` answer. Nothing is sent to a handler known to be missing.
- **Handler failure:** a handler's own failure gives `ErrFailed` with its message.

For tests, `pkg/insim/insimtest` plays the core in Go. It is a `Bus` with handlers registered as Go functions, the ping, unknown handlers, a deaf listener, lost answers, no package, an older core, and the one-ID-once rule. It sends an answer over `insim.PartSize` bytes in parts, as the core does. `SetPartSize` changes the size, `SetPartFilter` reorders, repeats or loses parts, and `PartsSent` counts them.

Where node is installed, `pkg/insim/facility` also runs the real core and `facility.js` in node (`testdata/core.js`, with the sim's calls stubbed). Without node those tests are skipped, and text checks of the scripts stand in, so CI does not need node.

## Adding a handler

1. **The JS file:** `pkg/insim/package/html_ui/efb_ui/efb_apps/mrlm_insim/handlers/<name>.js`. It registers itself with a version and a function that takes the ask's `req` and returns its `res`, or a Promise of it. A thrown error or a rejection becomes the answer's `error`. Its first statement is the `once` guard, before anything with a side effect such as a listener; `TestHandlersRunOnce` checks it. Time every sim call yourself: an unanswered one holds the ask until the core's 20 s timeout.

   ```js
   (function () {
       'use strict';
       if (!window.__mrlmInsim || !window.__mrlmInsim.once('<name>')) return;
       window.__mrlmInsim.register('<name>', 1, function (req) {
           return { echo: req.say };
       });
   })();
   ```

2. **The list:** add the name to `HANDLERS` in `mrlm_insim.js`. `TestScriptContract` fails when the list and the files differ.
3. **The Go wrapper:** a type over `*insim.Client`. It calls `c.Need(ctx, "<name>", version)` and then `c.Call` or `c.CallExtra` with typed request and answer structs, like `pkg/insim/weather`.
4. **Versions:** raise the handler's version in both places when its format changes. Raise `insim.PackageVersion` so hosts reinstall it. A host with the old package then gets `ErrUpdatePackage`.
5. **Tests:** register the handler on an `insimtest.Script` as a Go function, and test the wrapper against it.

## Handler `simvar`

- **Request:** `{"steps": [{"op", "var", "unit", "value", "ms"}]}`, run in order.
  - `op` is `get` (read `var` in `unit`), `set` (write `value`) or `wait` (`ms`, 0–10000).
  - `unit` is "number" when left out.
  - `var` is passed as the JS API takes it: `A:…`, a plain SimVar name, `L:…`, `B:…` (input events), or `K:…` (a key event, `value` as its data).
- **Answer:** `{"values": [...]}`, one number per get, in order. A bool reads as 1 or 0. A failed step fails the ask with "step N: …".
- **Go:** `insim.NewSimVars(c)` with `Run(ctx, steps)`, `Get` and `Set`. `Run` checks the steps first (`insim.Validate`) and waits the sum of its wait steps beyond the timeout.

## Handler `weather`

- **Request `{"list": true}`:** answers `{"presets": [{"index", "name", "live"}]}`, the sim's presets now.
- **Request `{"preset": "CLEAR"}`:** applies the first preset whose name holds the text, any case. `"LIVE"` (`weather.Live`) applies live weather. It answers `{"index", "name"}`.
  - A preset the sim does not list fails the ask with "no weather preset …".
- **Go:** `weather.New(c)` with `List(ctx)` and `Set(ctx, preset)`, both returning `weather.Preset`. They allow 6 s beyond the timeout: the handler waits up to 3 s for the sim's weather listener and 3 s for its list.

## Handler `metar`

- **Request:** `{"icao": "LKPR"}`, or `{"lat", "lon"}` for the nearest station.
- **Answer:** `{"icao", "raw", "wx"}`. `wx` holds:
  - `windDir`: true degrees; null when the wind is variable.
  - `windKt`, `gustKt`: knots.
  - `visM`: metres; 10,000 with CAVOK.
  - `qnh`: hPa, from inches where the METAR gives those.
  - `tempC`, `dewC`: °C.
  - `cavok`.

  Any value the METAR lacks is null. A station with no METAR fails the ask with "no METAR".
- **Go:** `weather.New(c).Metar(ctx, icao)` and `MetarAt(ctx, lat, lon)` give `weather.Metar`: `ICAO`, `Raw`, and `Wx` (`weather.Decoded`, a nil pointer where the value is null).

## Handlers `airport`, `magvar`, `boundaries`

- **`airport` `{"icao"}`:**
  - The airport: `icao`, `name`, `city` (translation keys translated), `lat`, `lon`, `altitude`, `region`, `iata`, `towered`, `transitionAlt`, `transitionLevel`, `magvar` and `magvarFrom`.
  - `runways`: `designation`, `direction`, `latitude`, `longitude`, `elevation`, `length`, `width`, `surface`, and `primaryILS` / `secondaryILS` with `name`, `freqMHz`, `magvar` and `icao`.
  - `frequencies`: `name`, `freqMHz`, `type` and `icao`.
  - Only fields of the expected type are sent, so a field the sim gives differently is left out rather than breaking the answer. The runway fields beyond `designation`, `direction` and the ILS frequencies, the units of `altitude` and `length`, and the frequency `type` are not checked live.
  - Go: `facility.New(c).Airport(ctx, icao)` gives `facility.Airport`.
- **`magvar` `{"icao"}`:**
  - `{"icao", "magvar", "from"}`: east positive, the median of the runways' ILS variations (`"ils"`), else the airport's own (`"airport"`).
  - Go: `MagVar(ctx, icao)`.
- **`boundaries` `{"lat", "lon", "radius"}`:**
  - The radius is in metres, 20,000 by default.
  - The answer is `{"boundaries": [...]}`, the sim's boundary records, at most 500, each once.
  - Positions (the vectors, `topLeft`, `bottomRight`) are rounded to 5 decimals, about 1 m. Empty fields (`0`, `""`, such as `originId` 0 or `radius` 0) are left out, which Go reads as the same zero. The sim's `"__Type"` is dropped. This halves the answer: 21 real records near LOWI went from 262 KB to 128 KB, and a typical one from 2.1 KB to 1.1 KB.
  - A search near LOWI (20 km) gives 231 boundaries, 3.9 MB before rounding. It comes in parts.
  - Go: `Boundaries(ctx, lat, lon, radiusM)` gives `[]airspace.Airspace`, the record type of `pkg/airspace`. `Type` is the class or kind (`IsClass`, `String`); `MinAlt` and `MaxAlt` with their types give the floor and ceiling (`Floor`, `Ceiling`); `Shape()` gives the polygon (`Rings`, `Inside`, `Contains`).

## In profiles (pkg/systems)

A profile's value or action can say how it is read or operated in the sim, as data, with no Go code per aircraft. The same scheme fits a default SimVar, an add-on's L:var switch (Fenix, FlyByWire and others), and vars that need a setup var first (BUS CONNECTION ON, CIRCUIT CONNECTION ON, and other "A:1:" indexed vars). It uses the `simvar` handler:

```go
sv := insim.NewSimVars(c)
reader.SetInSim(sv)   // then reader.RefreshInSim(ctx) off the message loop, e.g. every second
controls.SetInSim(sv)
```

**Values:** `"inSim"` is a list of simvar steps. The gets' values are taken as `vars` are: `combine`, `trueAt`, `atLeast` and `scale` apply.

- With the API, the next `Handle` uses the value read in the sim in place of its SimConnect reading.
- A value read in the sim counts for `systems.InSimFresh` (10 s). After that, or without the API, the value reads `vars` as before.
- A value with `inSim` and no `vars` is left out of `State.Values` without the API.

**Actions:**

- `"exact": true`: with the API, `Set` reads the control's state in the sim (the value of the same name's `inSim`). While that state is wrong, `Set` operates the control, at most `ExactTries` (3) times, `ExactGap` (700 ms) apart, and reads the state again. It gives `ErrNotExact` when the state stays wrong.
  - Without the package (`ErrNotInstalled`), without a client, or when the value has no `inSim`, `Set` works as before.
  - Any other error, `ErrUpdatePackage` included, is returned, and no blind toggle is sent.
- `"inSim"`: simvar steps that operate the control in the sim. A set step with `"arg": true` writes the value wanted: `Set` writes `on` or 1 / `off` or 0; `SetValue` writes the value after `min`, `max`, `scale` and `offset`; `Press` writes `on` or 1.
  - Without the client, or without the package, the action's other way is used (`set`, `event`, …). An action with no other way gives `insim.ErrNotInstalled`.
  - `Controls.SetNamed(name, position)` on such an action writes the named position's value as the arg (see [named positions](systems.md#airbus-cockpit-controls-and-named-positions)).

`ReadProfile` checks the steps. A value's steps need a get, and `arg` is allowed only on an action's set steps.

An L:var switch written in the sim (the names are examples):

```json
"actions": {
  "battery": { "set": "L:MY_BAT_SWITCH", "inSim": [ { "op": "set", "var": "L:MY_BAT_SWITCH", "arg": true } ] }
}
```

### The stock C172 G1000

`c172-g1000.json` declares the avionics bus links as data. This follows the measured JS sequence; the path through the API is not checked live.

| Entry | In the sim |
|---|---|
| value `avionicsBus1` | set `A:BUS LOOKUP INDEX` 1, wait 150 ms, get `BUS CONNECTION ON:6` (bool): the link from bus 1 to bus 6 |
| value `avionicsBus2` | the same with `BUS CONNECTION ON:7` |
| actions `avionicsBus1`, `avionicsBus2` | `"exact": true` on their `ELECTRICAL_BUS_TO_BUS_CONNECTION_TOGGLE` (6, 1) and (7, 1) |

- **With the API:** these values read the links.
- **Without it:** they read the buses' volts as before (ELECTRICAL BUS VOLTAGE:6 and :7 ≥ 1 V), which keeps existing users unchanged. That reading says whether a bus has power, not whether its link is on: bus 6 read 24.5 V with its link off (live 2027-01-01). A toggle decided on it can be wrong, so install the package when a link's state matters.

## Needs a live check

- The package loading from `mrlm-simconnect-insim`, the handler files loading beside the core, and the hello.
- The C172 links through `simvar`, and the exact toggle loop.
- `weather` as ported: the list and a preset applied.
- `metar`, `airport`, `magvar` and `boundaries` in this package: their answers as sent, and the runway and frequency fields beyond those measured.
- B: vars, K: events, and L:var writes through `simvar`.
- The 20 s re-listen with this core.
