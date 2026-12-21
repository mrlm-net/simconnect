---
title: "Dictionaries"
description: "Replace the library's embedded tables at runtime with pkg/dict: airlines, aircraft types, wake, performance, airport names and limits, ATC units, GA types, stand rules, VFR points, jetway door offsets, systems profiles and take-off speeds."
order: 21
section: "packages"
---

# Dictionaries

The library's embedded tables can be replaced at runtime. The shipped copy stays the default; a host's data (fed from its own API and a local cache) is merged over it by id. Replacing is safe while other goroutines look things up.

```go
names := dict.Names()                    // the tables
b, _ := dict.Export("traffic.telephony") // the shipped copy as JSON, to seed a store
err := dict.Use("traffic.telephony", b)  // the host's data, merged by id
dict.Reset("traffic.telephony")          // back to the shipped copy
```

A table's JSON is an envelope; `Use` also takes the bare items array:

```json
{"name": "traffic.telephony", "id": "icao", "source": "Wikipedia, \"List of airline codes\" …", "licence": "CC BY-SA 4.0 …",
 "items": [{"icao": "CSA", "telephony": "CSA LINES", "name": "Czech Airlines"}]}
```

| Table | Id | Items |
|---|---|---|
| `traffic.telephony` | `icao` | airline radio call signs (`TelephonyItem`); source and licence CC BY-SA 4.0 |
| `traffic.initialisms` | `word` | words said letter by letter ("CSA") |
| `traffic.aircraftTypes` | `type` | known types: title matches, airframe, approach and ground figures, take-off profile, flaps (`AircraftTypeItem`) |
| `traffic.wake` | `type` | ICAO and RECAT-EU wake categories (`WakeItem`) |
| `nav.performance` | `type` | cruise, climb, descent, fuel (`nav.Performance`) |
| `traffic.airportNames` | `icao` | airports as ATC names them in a clearance |
| `airport.limits` | `ICAO` | transition altitude, climb hand-over, preferential runways, tower, de-icing (`airport.Limits`, Go field names) |
| `traffic.aipUnits` | `icao` | ATC unit call signs by frequency (`AIPUnitItem`) |
| `traffic.airlines` | `icao` | the schedule's airlines with fleets and bases (`traffic.Airline`) |
| `traffic.gaTypes` | `kind` | the types each kind of GA operator flies, by weight |
| `traffic.intersectionClasses` | `class` | intersection departures by class: the runway left needed, full length only, the crews' decline share (`IntersectionClassItem`) |
| `traffic.noJetway` | `type` | types boarding by their own airstairs (CRJ, ATR, bizjets): no jetway, no stairs vehicle, remote stands first (`NoJetwayItem`) |
| `traffic.modelProviders` | `provider` | model providers by package folder and title patterns (`ModelProviderItem`) |
| `traffic.modelRules` | `title` | simulator models our traffic never uses (`ModelRuleItem`); local rules in the World's `model-rules.json` |
| `traffic.intersectionAirports` | `icao` | an airport's own intersection entries per runway and class, and whether the clearance says the runway left (`IntersectionAirportItem`); none shipped |
| `traffic.standRules` | `stand` | where our aircraft stop on a stand, "ICAO LABEL" ("LKPR B14"): forward and right offsets up to a wingspan, or the stand closed to traffic (`StandRuleItem.Closed`: LKPR C19 shipped); local rules over them, like GSX airport profiles |
| `traffic.standAreas` | `area` | which flights take which stands, "ICAO PREFIX" ("LKPR C"): airlines and/or the Schengen or non-Schengen side (`StandAreaItem`); LKPR A, B and C shipped |
| `traffic.overflightFlows` | `area` | overflight streams and volume per area: a box, the peak per hour, streams by region with weights and hourly profiles in UTC (`OverflightArea`, #1483); LKAA and London shipped, the generic fallback elsewhere |
| `nav.routeStructure` | `area` | the route structure per area: a box, free route from `freeRouteFt`, `airwaysOnly`, named entry and exit points (`RouteStructure`, #1484); LKAA (free route from FL245) and London (airways only) shipped, airways only elsewhere |
| `airport.vfr` | `icao` | VFR reporting points, FIS unit and frequency per airport (`airport.VFRAirport`); Czech VFR Manual |
| `jetway.doorOffsets` | `type` | where a jetway helper meets the visible door, per type: ahead and right in metres (`jetway.DoorOffset`); none shipped |
| `systems.profiles` | `name` | aircraft systems profiles (`systems.Profile`; Windows builds) |
| `systems.speeds` | `type` | take-off speed tables by type, with aliases and the speed check (`systems.SpeedsItem`); fed from the `aircraft-speeds` set |

An item of a shipped id is read onto a copy of the shipped item, so it replaces only the fields it gives; the others keep their shipped value. Items with a new id are added after the shipped ones. An item without an id is refused. A name not in `Names()` gives `dict.ErrNoTable`.

## API sets

`UseSet(set, data)` feeds a set from a host's aviation API (for example `GET /v1/aviation/{set}`) to every table fed from it and returns the tables fed; `Sets()` lists the sets in use. The set's items are `{"key": "A319", "closed": false, "deprecated": false, "payload": {…}}`: closed and deprecated items are left out, `key` is the item's id, and each payload field replaces the shipped item's field (null or empty strings keep the shipped value). `Use` takes this form too. Three tables are fed from sets: `systems.speeds` from `aircraft-speeds` (take-off speeds by type, see [Aircraft Systems Profiles](systems.md)), `traffic.wake` from `aircraft-types` (its `wtc` and `recatEU` fields), and `traffic.telephony` from `airlines` (its `callsign` as the spoken call sign, and `name`), over the shipped list.
