---
title: "Realism Extras"
description: "Opt-in realism for the traffic: a noise-abatement runway preferred at night, transmissions blocked by two stations at once, and crews asking for a longer runway."
order: 11.6
section: "traffic"
---

# Realism Extras

Three small things a real field has that the traffic can do too:

- a runway preferred at night for noise abatement
- transmissions blocked when two stations talk at once
- crews asking for a longer runway

All of them are **opt-in**. With no realism extras set (`nil`, the default) the traffic behaves exactly as before.

```go
import (
	"github.com/mrlm-net/simconnect/pkg/traffic"
	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

err := w.SetRealismOps(&world.RealismOps{Mode: traffic.RealismRandom, Level: traffic.WxStandard, Seed: 7,
	Noise: map[string]world.NoiseRunways{"LKPR": {Departure: []string{"06"}, Arrival: []string{"06"}, From: "21:00", Until: "05:00"}}})
ops := w.RealismOps()     // the config as set; nil when off
now := w.RealismOpsNow()  // the config, the noise runways in force, the longer-runway requests
```

Numbers marked *estimate* below have no source. The others give the section they come from:

- UK CAA CAP 493 (Manual of Air Traffic Services Part 1), Section 2 Chapter 1 §23A, "Out of Wind Runway"
- UK CAA CAP 413 (Radiotelephony Manual), edition 24, chapter 2 §2.79–2.81, "Simultaneous Transmissions", and the chapter 4 taxi examples

## Config

| Field | What it does |
|-------|--------------|
| `Mode` | `off` (default: none), `scripted` (only what the host sets), `random` (blocked transmissions and longer-runway requests at the level's shares, the host's settings on top) |
| `Level` | `random` only: `fun`, `standard` (default), `simulation` |
| `Seed` | the same seed gives the same blocks and requests |
| `Noise` | by airport, its noise-abatement runways (`NoiseRunways`, below). In either mode they apply only where set, because the traffic knows no airport's noise runways itself |
| `BlockedCrews` | the share of crew calls made over another crew's call that are blocked. Not set: by the level in `random`, none in `scripted` |
| `BlockedController` | the share of clearances blocked for their crew. Not set: by the level in `random`, none in `scripted` |
| `LongerRunway` | the share of departures with a reason that ask for a longer runway. Not set: by the level in `random`, none in `scripted` |
| `LongerRunwayFlights` | call signs whose crew asks for a longer runway where there is one, with a reason or not |

Every item set takes precedence over the mode on its own. A share must be 0 to 1.

The shares by level (all *estimates*):

| | fun | standard | simulation | function |
|---|---|---|---|---|
| crew calls blocked | 10% | 25% | 50% | `traffic.BlockedCrewShare` |
| clearances blocked | 0.2% | 0.5% | 1% | `traffic.BlockedControllerShare` |
| longer runway asked | 20% | 50% | 80% | `traffic.LongerRunwayShare` |

### HTTP

`GET /api/realism-ops` returns the `RealismOpsView`. `PUT /api/realism-ops` sets it from a `RealismOps` JSON body. A body of `null` or `{"mode": "off"}` turns it off. An unknown mode or level, a share outside 0 to 1, a time not `HH:MM`, a negative wind limit or a noise entry without runways is refused with 400, and nothing changes.

```json
{"mode": "random", "level": "simulation", "seed": 7,
 "noise": {"LKPR": {"departure": ["06"], "arrival": ["06"], "from": "21:00", "until": "05:00"}},
 "blockedController": 0.02, "longerRunwayFlights": ["CSA123"]}
```

The view has the config, `sharesInUse` (the shares in force, the host's or the level's), `noiseNow` (each airport's noise window in force and its runways then, arrivals with glide path guidance only), `longerRunwayAsks` (the latest 200 requests: call sign, from, runway, reason, time, `given` or `unable`) and `noiseDefaultNight`.

## Noise-abatement runway

A runway may be nominated for noise abatement, so that aeroplanes avoid noise-sensitive areas on the initial departure and the final approach (CAP 493 §23A.1). A `NoiseRunways` entry is:

| Field | What it does |
|-------|--------------|
| `Departure` | the runway ends nominated for departures, in order |
| `Arrival` | the same for arrivals. Not set: the `Departure` ends. An empty list: none for arrivals |
| `From`, `Until` | the window, `HH:MM` UTC, past midnight when `Until` is earlier. Both empty: 22:00–06:00 UTC (`traffic.NoiseNightFrom`, `NoiseNightUntil`; *estimate*: CAP 493 gives no hours, and each aerodrome has its own) |
| `MaxCrosswindKts`, `MaxTailwindKts` | the wind beyond which noise abatement is not a factor; 0: 15 and 5 kt |

The window is read on the traffic's clock, the simulator's time once connected.

In the window, each noise end is put first among the airport's preferred runways while its crosswind is 15 kt or less and its tailwind 5 kt or less, gusts included: "Noise abatement shall not be the determining factor in runway nomination when it is known that the crosswind component, including gusts, exceeds 15 kt, or the tailwind component, including gusts, exceeds 5 kt" (§23A.3). Beyond them, or outside the window, the runway is chosen as without noise runways.

The noise limits apply only to the noise preference. The wind limits that choose the runway in use (25 kt crosswind, 5 kt tailwind, gusts included, in `nav.RunwayLimits`), the margin a choice is made with and the way the runway in use is kept through wind shifts are the same with noise runways as without. A change to the noise runway at the start of the window, and back at its end, goes through the runway in use like any other change: once the better choice has held for 10 minutes, at a gap in the traffic (`nav.RunwaySelector`). A runway made the one in use by the host (`World.UseRunway`) wins over the noise runways.

An arrival end is nominated only with glide path guidance: "A runway shall not be selected for noise abatement purposes for landing operations unless visual or instrument glide path guidance is available to that runway" (§23A.2). The traffic takes an ILS or a PAPI in the layout, or an approach procedure to the end, as guidance. That an approach procedure counts is an *estimate*, because the data does not say which approaches have vertical guidance.

In `nav`, the noise ends are `RunwayLimits.NoiseDeparture` and `NoiseArrival` with `NoiseMaxCrosswindKts` and `NoiseMaxTailwindKts` (defaults `nav.DefaultNoiseMaxCrosswindKts` 15, `DefaultNoiseMaxTailwindKts` 5). `RunwayLimits.NoiseWithin` tells whether an end is within the noise limits. `ActiveRunways` and `RunwaySelector.Choose` take them into account. Without them, the choice is as before.

## Blocked transmissions

"Direct communications between pilots and ATSUs can be adversely affected by simultaneous transmissions which effectively block all or part of intended messages" (CAP 413 §2.79). Whoever hears it says `blocked`. Two cases are carried:

**Two crews at once (§2.80).** A crew calls (a request, a check-in, a report) while another crew's call is still being said on the frequency, with nothing queued after it. At the share, its call goes out over the other's, marked `Transmission.Blocked`, and the controller says, after it:

> Transmission blocked, say again

(§2.80: "Transmission Blocked, (callsign if known) say again"; the traffic's controller knows neither call sign.) Both crews then call again in turn, word for word, and are answered as usual. Without the block, the second call waits for the first, as before.

**A clearance blocked for its crew (§2.81).** At the share, a clearance's crew says, instead of its readback:

> Transmission blocked, Ruzyne Ground say again, CSA1

(§2.81: "Transmission Blocked, Wrayton say again, BIGJET 345"). The controller says the clearance again, and the crew reads it back. The station that blocked it is not heard (*estimate*: a carrier or a call from outside the traffic). A clearance said again is never blocked a second time, nor is a correction.

Nothing is blocked on a station a player works, for an aircraft with priority (an emergency), or at a field without ATC, where the crews announce themselves. The draws are the radio's own, seeded by `Seed`, so they never change the variety's (`traffic.Variety`).

In `traffic`, `Radio.SetBlocking(*traffic.RadioBlocking)` sets them on any radio: `Crews` and `Controller` (the shares by airport), `StationOf` (the station's name the crew says) and `Skip`. The words are `traffic.TransmissionBlocked` (intent `transmission_blocked`) and `traffic.PilotTransmissionBlocked` (intent `pilot_transmission_blocked`).

## Longer runway

"If the pilot, prompted by safety concerns, considers that a runway offered, including those for noise abatement purposes, is not suitable, they may refuse that runway and request permission to use another" (CAP 493 §23A.4 (4)). A departure's crew asks with its taxi request when it has a reason:

- `performance`: its take-off run available is less than 1.4 times its type's take-off run there (`traffic.RunwayEndTight`, `LongerRunwayTightFactor`; *estimate*)
- `wet`: its runway is wet or contaminated by the [weather operations](traffic-weather.md)
- `heavy`: a heavy or super wake category

At the share (`traffic.LongerRunwayRoll`, seeded by call sign), or always for a call sign in `LongerRunwayFlights`, the crew asks for the nearest take-off end with at least 400 m more take-off run available than its own (`traffic.LongerRunwayMinGainM`; *estimate*). That end must be open, its runway must suit the type, it must have a SID to the same fix if the departure flies one, and it must have no more tailwind than the wind limits allow, gusts included. With none, the crew does not ask.

> CSA1, request taxi, request runway 06 for departure, due to performance

The request is worded like CAP 413's taxi example ("G-CD, request runway 14", after §4.12). "Due to performance" is an *estimate*: no source read words the reason, and the reason itself is kept in the transmission's `reason` parameter, not said. Ground answers as any runway a crew asks for: the departure is re-cleared to it when that runway crosses no runway in use and takes no arrivals, and otherwise:

> CSA1, unable, runway 30 in use

The crew then takes off from its own runway. CAP 493 asks controllers to "inform pilots of the expected delay necessary to facilitate a change of runway" (§23A.4 (4)). The traffic does not change the runway in use for one departure, so it gives no such delay.
