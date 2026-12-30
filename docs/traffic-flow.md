---
title: "Flow Operations"
description: "Opt-in air traffic flow management for the traffic: departure slots (CTOT) from regulations, the host or a seeded generator, start-up times worked back from them, the departure window, missed slots revised or cancelled."
order: 11.5
section: "traffic"
---

# Flow Operations

The World's departures can fly to slots the way they do under air traffic flow management in Europe. Each departure has an EOBT (its push time). A regulated one gets a CTOT (calculated take-off time) in its departure clearance. Ground works its start-up time back from the CTOT and holds it on the stand until then. The tower lines it up no sooner than its window allows, and a slot it can no longer make is revised or cancelled. All of this is **opt-in**. With no flow operations set (`nil`, the default) the traffic behaves exactly as before: no slots, no start-up times, nothing said of them.

```go
import (
	"github.com/mrlm-net/simconnect/pkg/traffic"
	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

err := w.SetFlowOps(&world.FlowOps{Mode: traffic.FlowScripted, Regulations: []world.FlowRegulation{
	{ID: "LKPR01", Airport: "LKPR", RatePerHour: 10, Reason: traffic.FlowReasonAerodromeCapacity}}})
ops := w.FlowOps()     // the config as set; nil when off
now := w.FlowOpsNow()  // the config and every departure's slot
```

Numbers marked *estimate* below have no source. The others give the section they come from:

- EUROCONTROL ATFCM Users Manual, Wave 2.6 ("ATFCM" below)
- UK CAA CAP 413 (Radiotelephony Manual), edition 24, chapter 4
- UK CAA CAP 493 (Manual of Air Traffic Services Part 1), edition 12

## Config

| Field | What it does |
|-------|--------------|
| `Mode` | `off` (default: none), `scripted` (only the host's regulations and slots), `random` (departures regulated at random by the level, the host's on top) |
| `Level` | `random` only: `fun`, `standard` (default), `simulation` |
| `Seed` | `random` only: the same seed gives the same slots |
| `Regulations` | the host's regulations (`FlowRegulation`, below) |
| `Flights` | by call sign, a slot of the host's (`ctot`), none (`exempt`), or the missed-slot answer for it (`missed`) |
| `TaxiMin` | the taxi time a start-up time is worked back with, in minutes, by runway (`"LKPR 24"`), airport (`"LKPR"`) or `"*"`. With none, each flight has its own estimate ([start-up](#start-up)) |
| `Missed` | what a missed slot gets: `srm` (default) a new CTOT, `slc` out of the regulation; in `random` with none set, 25% `slc` (`traffic.FlowCancelShare`; estimate) |

Every item set takes precedence over the mode on its own. A flight's own slot wins over a regulation, and a regulation wins over the random roll.

A `FlowRegulation` is `{id, airport, to, ratePerHour, from, until, reason}`. It takes the departures from `airport` (`""` any of ours) to one of `to` (none: any destination) with a take-off estimate before `until` (zero: open). Its slot list starts at `from` (zero: when it is set), with `ratePerHour` slots an hour spread evenly (ATFCM 8.1.2.1: "a basic rate of 28 flights per hour, would result in a Slot List made up of 112 slots separated from one another by approximately 2 minutes"). Flights take the first free slot at or after their estimate, first come first served (8.1.1, 8.1.2.2). A slot list in take-off times is a simplification: a real regulation of a destination or a sector places flights by their time over it (8.1.2.2). The `reason` is one of the NM regulation reasons (ATFCM Annex D: `ATC capacity`, `ATC staffing`, `ATC equipment`, `weather`, `aerodrome capacity`). It is shown in the view and never said, because no source gives the words.

In `random`, a departure is regulated with a share of fun 10%, standard 20%, simulation 30%, with a delay past its estimate of fun 5–15, standard 10–30, simulation 15–45 minutes and one of four reasons, seeded by call sign (`traffic.FlowRoll`; all estimates).

### HTTP

`GET /api/flow-ops` returns the `FlowOpsView`. `PUT /api/flow-ops` sets it from a `FlowOps` JSON body. A body of `null` or `{"mode": "off"}` turns it off. An unknown mode, level or missed answer, a regulation without a rate, or a taxi time not above 0 is refused with 400, and nothing changes. `PUT /api/flow-ops/regulations` adds a regulation or replaces the one with its ID (`World.SetRegulation`). `DELETE /api/flow-ops/regulations/{id}` lifts one (`World.CancelRegulation`).

```json
{"mode": "scripted", "regulations": [{"id": "LKPR01", "airport": "LKPR", "to": ["EGLL", "EGKK"], "ratePerHour": 10, "reason": "weather"}],
 "flights": {"CSA123": {"ctot": "2026-12-30T14:35:00Z"}, "OKVFR": {"exempt": true}}}
```

A regulation set or changed gives the slots of its flights anew, in the order of their estimates (a rate change gives an SRM, ATFCM 2.2). Lifting it leaves them unregulated (an SLC) unless another regulation takes them. Flights are slotted as they come, and again at once for flow operations set after they did ("if a regulation is applied after this time a slot will be issued immediately", ATFCM 2.2).

## The slot

| Term | What it is |
|------|------------|
| EOBT | the departure's push time: its STD, or the push time of a spawned departure (`pushInMin`); now for one due already |
| taxi time | its push and start, the drive along its taxi route and the line-up ([start-up](#start-up)) |
| ETOT | EOBT plus taxi time |
| CTOT | its slot, whole minutes UTC |
| COBT | the CTOT less the taxi time (ATFCM 8.4.3: "the COBT (CTOT -Taxi time)"), rounded up to the minute: when it starts up |
| window | CTOT −5 to +10 minutes (ATFCM 7.3 "the CTOT tolerance window (-5, +10)", 8.2.2.1 d). The tolerance is ATC's only, to organise the departure sequence |

The CTOT is part of the departure clearance (ATFCM 8.2.2.1 a: "States shall ensure that CTOT, if applicable, is included as part of the ATC clearance"; CAP 493 S1 Ch4 §14.1): "…, squawk 4521, slot time 1435" (words: estimate), read back with it. Delivery staffed by a player gets it in the clearance it gives.

## Start-up

A crew asking for pushback, or for start-up on a stand it taxis out of, before its COBT is held on the stand: "CSA1, expect start up at time 35" (CAP 413 §4.10), said once. Ground looks at it again every 15 s, and at its COBT the crew calls again ("CSA1, request pushback and start up") and is approved in the usual words. An unregulated flight is approved as before. The hold comes before every other ground hold. Once approved, the others (traffic passing behind, a way in, a ground stop) can still hold it.

The taxi time is the host's (`TaxiMin`), or each flight's own estimate: its push and start (150 s, the push-pass planner's `pushStartS`) or its start alone on a stand it taxis out of (1 min, `traffic.FlowStartUpTime`; estimate), the drive along its taxi route as its mover drives it, and 2 min from the holding point to airborne (`traffic.FlowLineUpTime`; estimate). The line-up figure was set so that the departures at LKPR and EDDF took off within about 3 minutes after their CTOT in the World's tests. ATFCM 8.1.10.1 gives the idea (a default taxi time per runway, overridden by the flight's own) but no number. With no route, the taxi time is 10 min (estimate).

At an airport with no ATC in the data, the crew keeps its slot itself (ATFCM 8.2.1): held on the stand till its COBT, with nothing said.

With flow operations in force, a push held for traffic taxiing behind is told in CAP 413 §4.11's words, "CSA1, negative. Expect one minute delay due B738 taxiing behind": the minutes until it is by, rounded up, at least one, and the traffic's type. Without them it is "standby, traffic passing behind" as before.

## The window

The tower does not line up or clear for take-off a regulated departure before its CTOT −5 minutes. It waits at the holding point, "slot CTOT 1435" in the tower's wait log and the runway view. Conditional line-ups behind an arrival or a departure wait the same way. Held on the stand till its COBT, it rarely has to.

A departure still on the ground past CTOT +10 gets one extension of 10 minutes (ATFCM 2.2 "a CTOT extension of maximum 10 minutes"; 8.4.3 "a 10 minute slot extension may be given", and no second one). Past that too, it is given a new CTOT 5 minutes ahead, which takes it out of its slot list (estimate).

## Missed slots

A crew asking for start-up later than its COBT +10 minutes can no longer take off inside its window (`traffic.SlotMissed`). ATC may deny its start-up until a revised CTOT is issued (ATFCM 8.2.2.1 e), and the flight gets an SRM or an SLC (2.2: "You will receive either: SRM, SLC or FLS"):

- SRM: a new CTOT, its regulation's next free slot after the earliest it can now make, or that estimate plus the level's delay for a slot of its own or a random one (`traffic.FlowRevisedDelay`; estimate). "CSA1, slot revised, new slot time 1512, expect start up at time 58" (the slot's words estimate, the start-up's CAP 413 §4.10). It is held till the new COBT.
- SLC: out of the regulation, "CSA1, slot cancelled" (estimate), and approved at once.

A flight told its start-up time whose slot changes (a regulation set, changed or lifted) is told the change when it next calls: the new slot and start-up time, or "slot cancelled".

The FLS (flight suspension) is not modelled.

## Flow operations now

`FlowOpsNow()` (`GET /api/flow-ops`) is the config and `flightsNow`, every departure since the flow operations were set, in the order they came:

| Field | What it is |
|-------|------------|
| `callsign`, `airport`, `to`, `runway` | the flight |
| `eobt`, `etot`, `taxiMin` | its estimate |
| `ctot`, `cobt` | its slot and start-up time; none unregulated |
| `regulation`, `reason`, `source` | what gave the slot: `regulation`, `flight` (the host's) or `random` |
| `state` | `unregulated`, `exempt`, `regulated` (a slot, not asked yet), `held` (on its stand till its COBT), `started` (approved), `cancelled` (an SLC), `airborne` |
| `revisions`, `misses`, `extended` | SRMs, missed slots, the extension given |
| `startUpAt`, `offBlockAt`, `tookOffAt` | when it was approved, left its stand, began its take-off roll |
| `window` | the take-off against the CTOT: `in`, `early`, `late` |

The log has a line per slot ("CSA1 flow: EOBT 1401:02, taxi 6 min, CTOT 1412 (regulation LKPR01 aerodrome capacity), start up at 1406") and per take-off ("CSA1 flow: took off at 14:13:34, CTOT 1412: in the window").

## Radio

| Function | Said |
|----------|------|
| `ClearedDeparture(cs, DepartureClearance{…, Slot: "1435"})` | "…, squawk 4521, slot time 1435" (estimate); read back with it |
| `ExpectStartUp(cs, at)` | "CSA1, expect start up at time 35" (CAP 413 §4.10) |
| `SlotRevised(cs, ctot, startUp)` | "CSA1, slot revised, new slot time 1512, expect start up at time 58" |
| `SlotCancelled(cs)` | "CSA1, slot cancelled" (estimate) |
| `PushbackHeldFor(cs, minutes, type)` | "CSA1, negative. Expect one minute delay due B747 taxiing behind" (CAP 413 §4.11) |

None of them is read back. CAP 413 shows no reply to them.

## Rules in `traffic`

`traffic.SlotWindow`, `SlotCompliance`, `COBT`, `SlotMissed`, `SlotInterval`, `NextSlot`, `FlowRoll`, `FlowRevisedDelay`, `FlowCancels`, `FlowRegulatedShare`, `FlowDelayRange`. Constants: `SlotEarly` 5 min, `SlotLate` 10 min, `SlotExtension` 10 min (ATFCM), `FlowStartUpTime` 1 min and `FlowLineUpTime` 2 min (estimates), `FlowCancelShare` 0.25 (estimate).
