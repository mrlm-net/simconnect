---
title: "Special Flights"
description: "Opt-in VIP movements (a head of state's flight) and military movements (formations, fast jets crossing the zone), with the other traffic planned around them."
order: 11.8
section: "traffic"
---

# Special Flights

Special flights come in two kinds:

- **VIP movements.** An arrival or departure carrying a head of state or government (in the UK, a "Royal Flight"). It is sequenced with priority, and its runway is its own for a window before and after its landing or take-off. The rest of our traffic is planned around it early: arrivals by speed and path, departures held on their stands.
- **Military movements.** A formation of 2 to 8 aircraft flown as one unit, or a fast jet (or formation of them) crossing the zone at a level planned clear of ours. Our crews near it are told of it.

Special flights are **opt-in**. With none set (`nil`, the default) or mode `off`, the traffic behaves exactly as without them.

```go
err := w.SetSpecialOps(&world.SpecialOps{Mode: traffic.SpecialScripted, Level: traffic.WxStandard})
vip, err := w.VIPMovement(world.VIPMovement{Kind: "arrival", ICAO: "LKPR"})
jets, err := w.MilitaryMovement(world.MilitaryMovement{Kind: "transit", ICAO: "LKPR", Formation: 2})
events := w.SpecialEvents(0) // every movement kept, oldest first
```

Numbers marked *estimate* below have no source. The others give the section they come from. These are the sources:

- UK CAA CAP 493, Manual of Air Traffic Services Part 1 (Section 1 Chapter 9 Royal Flights; Chapter 4 §10C flight priority categories, §15 formation procedures; Chapter 6 §16 traffic information)
- UK CAA CAP 413, Radiotelephony Manual (§2.38 high speed flights, §2.40–2.44 military call signs, §4.10–4.11 start-up and push delays, §5.22–5.28 traffic information, §7.17 delays, §10.54 formation clearances)

## Config

| Field | What it does |
|-------|--------------|
| `Mode` | `off` (the default: none), `scripted` (only the movements the host asks for), or `random` (movements at random by the level, the host's on top) |
| `Level` | `fun`, `standard` (the default), or `simulation`: the VIP runway window, and in `random` how often |
| `Seed` | The same seed gives the same random movements |
| `VIP` | `Off` (no random ones), `BeforeMin` and `AfterMin` (the runway window), `Reason` (said for the delays, default "special flight"), `EveryMin`, `Callsign`, `Type`, `Airports` |
| `Military` | `Off`, `EveryMin`, `Designator` (an air force's, e.g. `CEF`), `Formation` (the most aircraft in a random one, default 4), `LevelFt` and `Kts` (a crossing's), `InfoNM` and `InfoFt` (traffic information range), `HoldNM` (take-offs held), `Airports` |

Every field set overrides the level's value on its own.

| Level | VIP runway window (*estimate*) | A random VIP every (*estimate*) | A random military movement every (*estimate*) |
|-------|------------------|-------------------|-------------------------------|
| `fun` | 2 min before, 2 min after | 40 min | 20 min |
| `standard` | 3 min before, 3 min after | 90 min | 45 min |
| `simulation` | 5 min before, 5 min after | 180 min | 90 min |

In `random`, each kind is drawn on its own clock (half to one and a half times its mean, seeded), at one of `Airports` or, with none, one of the scheduled airports and those our traffic flies at. A random VIP is an arrival or departure; a random military movement a transit (60%), an arrival (25%) or a departure (15%), a formation of 1, 2 or 4 (*estimates*).

## VIP movements

`VIPMovement` (and `POST /api/special/vip`) starts one:

| Field | What it does |
|-------|--------------|
| `Kind` | `arrival` (spawned now on a STAR, `Star` or one for its runway) or `departure` (its push `InMin` from now, default 10) |
| `ICAO`, `Runway` | Where; no runway: the one in use |
| `Callsign` | Default: the airport's air force designator and a number (`CEF001` at LKPR, said "CZECH AIR FORCE 001"). Countries by ICAO region, designators from the built-in telephony list. An airport with none known needs one. No head of state's name is used |
| `Type`, `Model` | Default type `A319`. The model is an installed title named VIP, BBJ or ACJ of its type or size; else the type's generic model; else the designator itself (offline) |
| `BeforeMin`, `AfterMin` | This movement's own window |

What ATC does for it, and where that comes from:

| What | How | Source |
|------|-----|--------|
| Priority | Category C, above normal flights (an emergency, A, stays above it). An arrival lands at its own predicted time, number 1 of those not yet established | CAP 493 S1 Ch4 §10C.1 Table 2 ("Royal Flights", "Flights carrying visiting Heads of State") |
| Its runway its own | No other arrival not yet established lands from `Before` ahead of its landing to `After` past it; none takes off then either. For a departure the window is round its take-off estimate (its push and taxi time), then its take-off roll | The window is an *estimate*. CAP 493 asks for a temporary control zone, not a runway window |
| Temporary control zone | Reported with the event (`ZoneFrom`, `ZoneTo`): 15 minutes before until 30 minutes after its ETA or ETD | CAP 493 S1 Ch9 §2A.2 (1) |
| Arrivals planned around it | The sequencer moves those due in the window behind it as soon as it is sequenced, far out, so each loses the time by speed and path (dog-legs) like any delay. Those due before its window starts land ahead of it. Holds are left to the sequencer's usual rules for long delays. Their `SpacingWhy` is "special flight CEF001" | — |
| Arrivals told | One delayed a minute or more, still with approach, is told once: "CSA1, expect 3 minutes delay due special flight" | The reason given where not self-evident: CAP 413 §7.17; the words §4.11's; the reason's wording ours |
| Departures held on the stand | One asking for push or start-up whose take-off estimate (as for its slot: push, taxi, line-up) falls in the window, or within a minute (*estimate*) of its start, is held: "CSA1, negative. Expect 4 minutes delay due special flight", asked again every 15 s, approved once its take-off would come after the window | CAP 413 §4.10–4.11 |
| Departures held at the runway | None is lined up or cleared for take-off if it would be rolling (90 s, *estimate*) inside the window. One cleared already goes on | — |
| No slot | A VIP departure has no flow slot and is never held for one | — |

The window moves with its estimate. It never moves earlier at once: off its stand, a departure's estimate stays where it was, or a minute from now if later. Until a departure rolls, its window ends 2 minutes later still (*estimate*: a take-off estimate runs late more often than early). A VIP that has landed or rolled keeps its window till `After` past that, then its event ends.

Arrivals established inside the freeze range when it came keep their times. A VIP spawned far out finds none.

## Military movements

`MilitaryMovement` (and `POST /api/special/military`) starts one:

| Field | What it does |
|-------|--------------|
| `Kind` | `transit` (crossing the zone with no simulator object), `arrival` or `departure` |
| `Callsign` | Default: the airport's air force designator and a number (`CEF21`) |
| `Formation` | Its aircraft, 1 to 8 (*estimate*) |
| `Type`, `Model` | An arrival or departure's: see the models below |
| `LevelFt`, `Kts`, `Track`, `OffsetNM` | A transit's level asked for (default 8000 ft), speed (default 420 kt), true track (default the seed's) and how far right of the airport it passes (default 3 NM). All *estimates* |

### Formations

| What | How | Source |
|------|-----|--------|
| One unit | A formation is one aircraft of ours, the leader: one call sign, one place in the sequence, one squawk. `ControlView.Formation` says how many | CAP 493 S1 Ch4 §15A.1 (one unit within 1 NM and 100 ft of the leader), §15A.3 (the code to the leader), §15A.4 (instructions to the leader) |
| Its call sign | Said with "flight": "CEF21 flight" | CAP 493 S1 Ch4 §15C.4–15C.5; CAP 413 §2.42 |
| First call | The leader: "Prague Approach, CEF21 flight, formation of 4 aircraft"; the controller: "CEF21 flight, roger, formation of 4 aircraft" (a departure's to ground) | CAP 493 S1 Ch4 §15A.2, §15A.5 (1); the order of the words ours |
| Landing | After the leader's landing clearance, each other element: "CEF21 2, cleared to land in turn", up to the last | CAP 413 §10.54 |

The wingmen have no simulator object. Flying several AI objects in formation would move them frame by frame against each other, and a formation is one unit for ATC anyway.

### Fast jets crossing

A transit is a track flown by the World with no simulator object, like a virtual overflight: straight across the zone from 40 NM before to 40 NM past where it passes the airport (*estimate*), at a steady speed. The map shows it (`GET /api/traffic`, `Virtual`, state `crossing`).

| What | How | Source |
|------|-----|--------|
| Its level, planned up front | The level asked for where its way meets none of ours (their planned ways: SIDs, STARs and approaches, as for the transits); else the nearest 1000 ft step that does, above first, between 4000 and 15 000 ft (*estimates*). Every 10 s it is planned again; a new one is flown at 4000 fpm (*estimate*), never jumped to | — |
| Ours kept clear | The conflict watch sees it as other traffic: never steered, ours kept clear of it | — |
| No take-off into it | No departure lines up or takes off while it is within `HoldNM` (15 NM, *estimate*) of the airport, or closing within twice that. A ground hold, never an orbit | — |
| Traffic information | Each of ours in the air within `InfoNM` (10 NM) and `InfoFt` (5000 ft) of it, closing, is told once: "CSA1, traffic, 2 o'clock, 8 miles, crossing left to right, formation of 2 fast jets, 2 thousand feet above, fast moving" | CAP 413 §5.22–5.25 (o'clock, distance, movement, "fast moving"); CAP 493 S1 Ch6 §16.2 (separated traffic: "(number) thousand feet above/below"); CAP 493 S1 Ch4 §15A.5 (1) (the number of aircraft); CAP 413 Ch6 ("fast jet reported"). The ranges are *estimates* |

### Models

There are no military models among the traffic models (FSLTL has none), and the timetable never takes a title named MILITARY, AIR FORCE, VIP or BBJ. A special flight looks for those first:

| Flight | Model |
|--------|-------|
| VIP | A title named VIP, BBJ or ACJ of its type or size; else the type's generic model (`ModelFallback: "generic"`) |
| Military arrival or departure | A title named MILITARY or AIR FORCE of its type or size; else the type's generic model. The default type is `C25C`, a light business jet about a fast jet's size (*estimate*) |
| Nothing installed fits | The type designator itself (`ModelFallback: "type"`), as offline |
| Transit | No object (`ModelFallback: "none"`) |

## Events

Each movement (`SpecialEvent`) has these fields:

- `ID`, `Kind` (`vip`, `military`), `Movement` (`arrival`, `departure`, `transit`), `Callsign`, `Said`, `ICAO`, `Runway`
- `Type`, `Model`, `ModelFallback`, `Formation`, `Priority`
- `State` (`active`, `ended`), `Start`, `End`
- `WindowFrom`, `WindowTo`: its runway its own; `ZoneFrom`, `ZoneTo`: the temporary control zone
- `LevelFt`, `Conflicting`: a transit's level and the one of ours it would have met at the level asked for
- `Delays`: each of ours it delayed, `Where` (`approach`, `stand`, `runway`) and `Sec`
- `Informed`: the crews told of a crossing

The World keeps the last 200 events.

## HTTP

| Request | What it does |
|---------|--------------|
| `GET /api/special-ops` | The settings and the events |
| `PUT /api/special-ops` | New settings (`{"mode": "off"}` or `null`: none) |
| `POST /api/special/vip` | A `VIPMovement`; its event |
| `POST /api/special/military` | A `MilitaryMovement`; its event |
| `GET /api/special/events?since=id` | The events newer than `id` |
