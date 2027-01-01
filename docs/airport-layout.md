---
title: "Airport Layout & Taxi Routing"
description: "Load an airport's ground layout with pkg/airport and compute taxi routes between stands and runways."
order: 0
section: "nav"
---

# Airport Layout & Taxi Routing

`pkg/airport` turns SimConnect facility data into a typed model of an airport's ground layout (runways, parking stands, taxi points, taxi paths and taxiway names) and builds a routable taxi graph from it.

The JSON shape of the layout and procedures is described in [data-model.openapi.yaml](https://github.com/mrlm-net/simconnect/blob/main/docs/data-model.openapi.yaml) (OpenAPI 3.1, schemas only).

```go
import "github.com/mrlm-net/simconnect/pkg/airport"
```

| Type | What it is |
|------|-----------|
| `Loader` | Requests an airport's facility data and assembles it from your message loop |
| `Layout` | The decoded ground layout of one airport |
| `Graph` | The routable taxi network of a `Layout` |
| `Route` | A taxi route: points, length, taxiway names, runway crossings |
| `Cache` | Layouts by ICAO code, each with a lazily built `Graph` |

## Loading a layout

`Loader` never reads `engine.Client.Stream()` itself. You call `Request`, then hand it every message your loop receives; `Handle` reports the airport when all of its data has arrived. This lets it run alongside any other code that consumes the same stream, including `pkg/manager`.

```go
cache := airport.NewCache()
loader := airport.NewLoader(client, airport.LoaderWithCache(cache))
if err := loader.Request("LKPR"); err != nil {
    return err
}

tick := time.NewTicker(time.Second)
defer tick.Stop()
for {
    select {
    case msg := <-client.Stream():
        if res, done := loader.Handle(msg); done {
            if res.Err != nil {
                return res.Err
            }
            fmt.Println(res.Layout.Name, len(res.Layout.TaxiPaths), "taxi paths")
        }
        // ... the rest of your message handling
    case now := <-tick.C:
        for _, res := range loader.Expire(now) {
            fmt.Println("timed out:", res.ICAO) // res.Err wraps airport.ErrTimeout
        }
    }
}
```

With `pkg/manager`, feed the loader from a message handler. The manager satisfies `airport.FacilityClient`:

```go
loader := airport.NewLoader(mgr, airport.LoaderWithCache(cache))
mgr.OnMessage(func(msg engine.Message) {
    if res, done := loader.Handle(msg); done {
        // res.Layout or res.Err
    }
})
```

### Loader details

| | |
|---|---|
| Frequencies | `Layout.Frequencies`: the airport's radio frequencies (kind, MHz, name) and `FrequencyFor(kind)` with ATC's fallbacks; `Controlled()`, `SelfAnnounceFrequency()` and `ControlledFrequency(kind)` for fields without a tower ([Radio](traffic-radio.md#fields-without-a-tower)). |
| IDs | 7 facility definition IDs from `DefaultLoaderDefinitionBase` (7100) and 112 request IDs from `DefaultLoaderRequestBase` (7200). Move them with `LoaderWithIDs(defBase, reqBase)` if they clash with your own. |
| Concurrency | Up to 16 airports in flight at once. `Pending()` lists them. |
| Timeout | `LoaderWithTimeout` (default 30 s). SimConnect sends **nothing** for an unknown ICAO code, so an unknown airport ends in `ErrTimeout` via `Expire`. |
| Reconnect | Call `Reset(newClient)` so the definitions are registered again on the new connection. |
| Raw data | `Result.Raw` holds the decoded facility records (`RawAirport`); save it as JSON to replay later with `BuildLayout`. |

## The Layout model

```go
l := res.Layout

rwy, end, ok := l.RunwayEnd("24")         // also "6", "06", "RW27R"
fmt.Println(rwy.Name(), end.Heading, end.Threshold)

idx, err := l.ParkingIndex("C22")         // ErrUnknownParking / ErrAmbiguousParking
stand := l.Parking[idx]
fmt.Println(stand.Label(), stand.Type, stand.Radius, stand.IsGate())

for _, hs := range l.HoldShortPoints() {
    fmt.Println(hs.Index, hs.Position, hs.IsILSHoldShort())
}
```

Every slice is indexed by SimConnect list index (`TaxiPoints[i].Index == i`), and positions carry both the raw `BiasX`/`BiasZ` offsets and the resolved `LatLon`. Enumerations use the existing `pkg/types` facility enums (`SIMCONNECT_FACILITY_TAXI_PATH_TYPE`, `…_TAXI_POINT_TYPE`, `…_TAXI_PARKING_TYPE`, `…_TAXI_PARKING_NAME`, `…_RUNWAY_DESIGNATOR`). In JSON they are written by name, the constant without its type prefix (`"GATE_HEAVY"`, `"HOLD_SHORT"`, `"PAINTED_LINE"`, `"LEFT"`; a leg type is its ARINC 424 code, `"TF"`), and read by name or by the number older files have; a value without a name stays a number.

Runways expose both ends (`Primary`, `Secondary`) with name, heading and threshold. `Threshold` is the end of the runway surface: a take-off starts there (TORA from the pavement end) and exits and entries are measured from it. A displaced landing threshold sits `DisplacedM` meters further along the heading; `LandingThreshold()` gives it (`Threshold` when not displaced), and the final approach, glide path, aim point, touchdown, landing distance (`ExitFor`, exit choice) and an arrival's distance to go are measured from it. The simulator does not send displacements: offline data sets them on the raw record as `primaryDisplacedM` / `secondaryDisplacedM` (meters, omitted when 0; a value not shorter than the runway is ignored).

Declared distances and use per end (#1660, #1661) come the same way, from the AIP; the simulator sends none. On the raw runway record, each optional, 0 or absent keeping what the runway geometry gives:

| JSON (raw record) | `RunwayEnd` | Meaning |
|---|---|---|
| `primaryTakeoffStartM` / `secondaryTakeoffStartM` | `TakeoffStartM`, `TakeoffStart()` | The take-off roll starts this far in from the pavement end. Departures line up no nearer the end than this (a backtrack turns round there) |
| `primaryToraM` / `secondaryToraM` | `TORAM`, `TORA(length)`, `TakeoffRunAhead(along, length)` | Take-off run available, from the take-off start. Entries' `Remaining`, the take-off configuration (#1566) and the "runway too short" checks use it |
| `primaryAsdaM` / `secondaryAsdaM` | `ASDAM`, `ASDA(length)` | Accelerate-stop distance available (the TORA when 0). Read and kept; nothing in the traffic uses it yet |
| `primaryLdaM` / `secondaryLdaM` | `LDAM`, `LandingDistance(length)`, `LandingEnd(length)` | Landing distance available, from the landing threshold. A roll to the end and the short-field touchdown are planned within it |
| `primaryUse` / `secondaryUse` | `Use`, `ForTakeoff()`, `ForLanding()` | 0 take-offs and landings, 1 take-offs only, 2 landings only, 3 not used |
| `primaryPreferred` / `secondaryPreferred` | `Preferred` | `true`: the airport's preferential end (the AIP's preferred runway or QFU, e.g. TFFJ 10, AD 2 TFFJ 22.1.3). `LimitsFor` lists the marked ends as `PreferredRunways` where `KnownLimits` has none (see [Airport limits](#airport-limits)) |

A **turning pad** per end comes the same way (the simulator sends none): `primaryTurnPad` / `secondaryTurnPad` on the raw record (`RawRunway.PrimaryTurnPad`, `SecondaryTurnPad`), read into `RunwayEnd.TurnPad` (`airport.TurnPad`, JSON `turnPad` in a layout). Absent: no pad, and everything is as before. Live, the simulator's layout gets the pads through `world.Options.Overlay` (airport-map: `-overlay <dir>`), a simconnect-data root: see [Airport data overlay](traffic-world.md#airport-data-overlay).

| Field | Meaning |
|---|---|
| `pad` | the pad's full-strength pavement outline, `[{"lat", "lon"}, …]`, at least 3 points. It should meet or overlap the runway's edge, so the runway and pad together have no gap |
| `guide` | optional: the painted turn line, `[{"lat", "lon"}, …]`, from where it leaves the centreline round to where it rejoins it. Both of its ends lie on the runway (within half its width, and up to 5 m past its end for measuring error); given either way round (`GuideLine()` gives it from the end nearer the runway's middle) |
| `side`, `startM`, `endM`, `depthM` | a shorthand for `pad`: a rectangle on `side` (`"left"`, `"right"` or `"both"` as seen landing on that end; `TurnPadLeft`, `TurnPadRight`, `TurnPadBoth`; `Left()`, `Right()`), from `startM` to `endM` meters in from that end's pavement end (`Threshold`, not a displaced landing threshold), `depthM` beyond the runway's edge. Used only without `pad` |

`PadPolygon(width)` gives the outline (the rectangle as one outline per side). LOWI 08 and 26, measured in the simulator, are in `pkg/airport/testdata/LOWI-turnpads.json`:

```json
"primaryTurnPad": {
  "pad": [{"lat": 47.2587507, "lon": 11.3322893}, {"lat": 47.2583511, "lon": 11.3319631}, {"lat": 47.2582418, "lon": 11.3307145}, …],
  "guide": [{"lat": 47.2589812, "lon": 11.3327598}, …]
}
```

`airport.CheckTurnPads(raw)` reports a pad `Build` leaves out (`ErrBadTurnPad`): neither an outline nor a rectangle, an outline of fewer than 3 points, a guide of one point or with an end off the runway, or a rectangle with a side other than those three, a negative start, an end not past the start or past the runway's far end, or a depth that is not positive. How the traffic uses a pad: [Taxi: backtrack](traffic-taxi.md) and [Arrivals](traffic-arrival.md).

A value the layout cannot take is left out (0) and reported by `airport.CheckDeclared(raw)` as `ErrBadDeclared`: a TORA or LDA past the runway's end, an ASDA shorter than the TORA, a use other than 0–3, and a **negative take-off start**. A paved start before the runway's end (NZQN) is not part of the runway the layout has, so it is refused rather than lined up on; give it as part of the runway (a longer runway with a displaced threshold) instead.

The runway choice (`nav.ActiveRunways`, parallels in use together, the runway without weather) takes departures only from ends used for take-offs and arrivals only onto ends used for landings, so the sequencer, diversions and circuits get only those. A departure started for, or moved to, an end not used for take-offs, an arrival or circuit join onto one not used for landings, returns `airport.ErrRunwayEndUse`; a staffed controller's runway amendment to one is answered "unable". A circuit on an end used for landings only ends in a full stop: no touch-and-go. Conditional uses (by time or wind) and intersection-only ends are not covered.

Parking labels combine `NAME`, `NUMBER` and `SUFFIX`: `GATE_C` + 22 → `C22`, `S_PARKING` + 22 + suffix `GATE_A` → `S22A`. Labels are usually but not guaranteed unique, which is why `ParkingByLabel` returns every match.

A stand whose real name does not fit those fields ("H17-1", "FDX6", "1B A380", a bare "C") carries it as free text in `label` (`RawParking.Label`, `Parking.LabelText`; the sim never sends one, data from outside it does). When set, `Label()` returns it, so it is the name shown on the map, in World snapshots and logs, said on the radio ("taxi to stand H17-1"), and the key of the per-stand tables (stand rules, custom pushes, jetway helpers). `ComposedLabel()` keeps the name made of the sim's fields, and `ParkingByLabel` falls back to it when no label matches, so the sim's or GSX's name for the stand still finds it. On the radio a label is written in capitals with a hyphen kept and other marks as spaces (`1b` → `1B`, `H17/1` → `H17 1`), the tokens a voice library spells letter by letter and digit by digit. Without `label` nothing changes.

A vehicle depot (`TYPE` `VEHICLE`) becomes a fire station with `rescueVehicles`, its number of rescue and firefighting vehicles (`RawParking.RescueVehicles`, `Parking.RescueVehicles`; the sim never sends one, a layout builder sets it, for example from the airport's RFF category). `FireStations()` lists the depots that have one; on other parking types it is ignored. The traffic World's rescue crews use it: for any emergency but a medical every fire station sends all its vehicles (at most 10 a crew), the station nearest the landing threshold first, each vehicle to its own standby point beside the runway; vehicles from one station appear one after another, each once the one before is 30 m on its way. A medical gets an ambulance from the nearest station, or one fire truck there when the simulator has no ambulance. Without `rescueVehicles` on any depot nothing changes: 2 fire trucks (an ambulance for a medical) from the depot nearest their standby points.

Any parking becomes a bus staging area with `"busStaging": true` (`RawParking.BusStaging`, `Parking.BusStaging`; set by a layout builder). `BusStagings()` lists them. An apron bus with no stop of its own waits at the nearest one between its trips, not at its depot (#1772); with none marked, at its depot as before.

### Stands: size, conflicts, airlines

```go
for _, i := range l.SuitableStands(18) {   // RADIUS ≥ 18 m: an A320 (half span 17.9 m)
    p := l.Parking[i]
    fmt.Println(p.Label(), p.Size(), p.Airlines, l.ParkingConflicts(i))
}
heavy := l.SuitableStands(30, types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE_GATE_HEAVY)
ok := l.Parking[heavy[0]].ServesAirline("DLH")
```

- **`Parking.Size()`** classes a spot as `StandSmall`, `StandMedium` or `StandHeavy`: by `TYPE` where the scenery names a size (`GATE_SMALL`/`MEDIUM`/`HEAVY`/`EXTRA`, `RAMP_GA_SMALL`/`MEDIUM`/`LARGE`/`EXTRA`; `EXTRA` is heavy), otherwise by `RADIUS` (below 15 m small, below 25 m medium). Fuel and vehicle spots are `StandNone`.
- **`Layout.SuitableStands(minRadius, types...)`** lists the spots with at least that `RADIUS` and, if given, one of the `TYPE`s; never fuel or vehicle spots. `RADIUS` is half the space the spot offers, so pass half the aircraft span plus a margin. At an airport with published taxiway span limits (`KnownTaxiwayMaxSpan`), only the spots an aircraft of that half span can taxi to from a runway and from to a runway without going over one (`Layout.StandInLimits`): at LKPR a B757-200 (38.05 m) is not given A4-A7, B9-B11, B13, C24 or C26-C31, nor an MD-11 (51.97 m) C24, every way to or from them being over the code C (36 m) limit of B1, B2 or H1. `Layout.StandsWithin` is the circle alone (where an aircraft is seen standing, `StandAllocator.AssignNear`).
- **`Layout.ParkingConflicts(i)`** lists the spots whose `RADIUS` circles overlap spot `i` by more than half a meter: split and alternate stands (LKPR `S22`/`S22A`) and tightly packed gates. At LKPR 20 pairs overlap (two more only touch), at EDDM 4, at LROP 38. Whether two aircraft actually clash depends on their spans; the stand allocator decides that.
- **`Parking.Airlines`** are the airline codes the scenery assigns to the stand (`TAXI_PARKING_AIRLINE` child records; EDDM assigns 10–23 airlines to 119 of its 175 stands, LKPR none). `ServesAirline(code)` is true for a listed code (case-insensitive) and for stands without airlines.

### Facility data semantics

These were verified against MSFS 2024 data for LKPR (the fixture in `pkg/airport/testdata`) and differ from what older code in this repository assumed:

- **`TAXI_PATH.START` / `END` index the taxi point list, except for `PARKING` paths, whose `END` indexes the parking list.** At LKPR all 133 parking paths resolve that way (median 43 m); read as taxi points they would be 0.5–3.3 km phantom segments. `Layout.PathEndpoints` and `TaxiPath.EndsAtParking` apply this.
- **Hold-short points are identified by `TAXI_POINT.TYPE`**: `HOLD_SHORT` (2), `ILS_HOLD_SHORT` (4) and their `_NO_DRAW` variants (5, 6). LKPR uses only the `NO_DRAW` types. They sit on taxiways, never on runway paths.
- **Taxiways are `TAXI` (1) and `PATH` (4) paths**, and an airport may use only one of them: LKPR has no `TAXI` paths at all.
- **Parking `SUFFIX`** tells apart stands that share `NAME` and `NUMBER` (LKPR: `S22` and `S22A`).

## Taxi graph and routes

```go
g, err := airport.BuildGraph(l) // or cache.Graph("LKPR")

route, err := g.RouteToRunway(idx, "24", airport.RouteOptions{})
fmt.Printf("%.0f m via %v, crossing %v\n", route.Length, route.Taxiways, route.RunwayCrossings)
// 1595 m via [H1 H A], crossing []
```

The graph has one node per taxi point (node `i` = taxi point `i`) and one per parking spot (node `len(TaxiPoints)+k`).

| Path type | In the graph |
|---|---|
| `TAXI`, `PATH` | Taxiway edges |
| `PARKING` | Edge from its `START` taxi point to the parking spot at `END` |
| `RUNWAY` | Runway edges, used only with `RouteOptions.UseRunwayPaths` |
| `CLOSED`, `VEHICLE`, `ROAD`, `PAINTEDLINE` | Excluded |

Hold-short nodes are associated with the runway whose centreline is nearest (within 300 m), with `HoldShort.ILS`, the distance along the runway from the primary threshold and the offset from the centreline.

### Routing API

| Method | Route |
|---|---|
| `Route(from, to, opts)` | Shortest route between any two nodes |
| `RouteToRunway(parking, runwayEnd, opts)` | Stand → hold-short of a runway end (departure) |
| `RouteToParking(from, parking, opts)` | Any node → stand (taxi-in) |
| `RouteToRunwayEntry(parking, runwayEnd, entry, opts)` | Stand → hold-short of a runway end at a named entry: "24 at B" (empty entry = `RouteToRunway`) |
| `RouteFromRunway(exit, parking, opts)` | Runway exit → stand, continuing in the exit's direction |
| `RouteToRunwayFrom(from, prev, runwayEnd, entry, opts)` | From a node reached via `prev` (no turning back into it) → hold-short: a taxi-out after a pushback onto `prev` |
| `RouteToParkingFrom(from, prev, parking, opts)` | From a node reached via `prev` (-1: any heading) → stand: a taxi-in re-planned on its way |
| `RouteFromNodes(nodes)` | A route along given adjacent nodes, e.g. a pushback joined to its taxi-out |

`ExitFor(runwayEnd, rollout)` picks the first exit at least `rollout` meters past the landing threshold (the last exit when none is that far). `Fits(edge, opts)` checks one edge against the aircraft size as a search would, and `SpokenTaxiways(upto)` gives a route's taxiways as a controller says them, without stubs shorter than `SpokenMinMeters` (150 m) that only lead onto the next one.

`Route.Cost` is what the search minimised (length plus turn, crossing and apron penalties), to compare alternatives. `RouteOptions.OwnApronMeters` (default 250 m) waives the apron penalty around the start: an aircraft leaving its own apron uses its taxilanes (LKPR C17 leaves by JB, the nearest), while through traffic still keeps off them.

**Aircraft size.** With `RouteOptions.HalfSpan` (half the wing span, meters) a route keeps to taxiway edges the aircraft fits:

- `Edge.Clearance` is the free half-width beside each taxiway edge: the distance from its centreline to the nearest stand circle (`Parking.Radius`, the space of the largest aircraft the stand takes). An edge fits with `WingtipMargin` (default 3 m) to spare. `OwnStands`, the stands the aircraft leaves or enters, are not obstacles; the stand-based routing functions add theirs.
- `TaxiwayMaxSpan` limits taxiways by name to a largest span, for published restrictions the scenery does not carry. It defaults to the airport's entry in `KnownTaxiwayMaxSpan` (a first seed of the airport limits): LKPR's apron taxilanes JO and JB are code C (36 m), so a 777 leaves B14 by J while an A320 from C17 takes JB.
- When no route fits, the route is found without the size check and marked `Route.Tight`: of those, the one over the fewest published span limits (`KnownTaxiwayMaxSpan`), then the shortest. A [custom route](#custom-routes-via-points-and-taxiways) returns `ErrTooNarrow` instead.

`pkg/traffic` controllers set `HalfSpan` from the aircraft's `MotionProfile`.

**Aircraft in the way.** `RouteOptions.Occupied` lists places other aircraft take (`Occupied{Points, HalfSpan}`: a standing aircraft, or the path it pushes back along). The route keeps off taxiway edges that come within both half spans plus `WingtipMargin` of one. When no route does, it is found without them and marked `Route.Occupied`. `PassesOccupied(route, from, opts)` tells whether a route, from edge `from` on, comes too near any of them, e.g. to decide whether to re-plan.

**Fewer stands.** Between routes of about the same length, the one past fewer stands wins: a second search prices apron taxilanes at `FewerStandsApronPenalty` (4), and its route is taken when it passes fewer stands (`StandsPassed`) and is at most 15 % (`FewerStandsTolerance`, at least 150 m) longer. Not for custom routes.

`RouteToRunway` prefers runway holding points over ILS holds (ILS holds first with `RouteOptions.LowVisibility`; each `RunwayEntry` and `RunwayExit` names its `ILSHoldShort` beyond its `HoldShort`, -1 none), and among the hold-shorts within `RouteOptions.IntersectionTolerance` (default 300 m) of the one nearest the threshold, picks the shortest route, so aircraft depart from (or near) the full runway length.

A route never passes *through* a parking stand, and crossing a runway on a taxiway is allowed but reported in `RunwayCrossings`. Errors: `ErrNoTaxiNetwork`, `ErrUnknownParking`, `ErrAmbiguousParking`, `ErrUnknownRunway`, `ErrNoHoldShort`, `ErrNoRoute` (e.g. vehicle-only stands).

### Route cost: fewer turns, no crossings

Routes are not simply the shortest. Pilots and ATC prefer fewer and gentler turns even when a route is a little longer, so the search tracks which way the aircraft arrives at every node and adds a cost to the length:

| Cost | Default | `RouteOptions` field |
|---|---|---|
| Turn at a taxiway junction, per 90° above `TurnFreeAngle` (15°) | 60 m | `TurnPenalty` |
| Turning onto a differently named taxiway (unnamed connectors inherit the name; going straight on where the name changes is free) | 40 m | `TaxiwayChangePenalty` |
| Each runway crossing | 1000 m | `RunwayCrossingPenalty` |
| Taxiway edge running along a runway surface (e.g. crossing at a runway end, LROP) | ×20 its length | `UseRunwayPaths` removes it |
| Edge at a taxi point where a stand connects (apron taxilane), so through traffic keeps to taxiways without stands | +50 % of its length | `ApronPenalty` |
| Entering a stand through a lead-in ahead of it (turning round on the apron), so arrivals park nose-in | 3000 m | `StandTurnAroundPenalty` |
| Leaving a stand through a lead-in behind it (a pushback), so departures leave forward where the stand allows | 200 m | `PushbackPenalty` |
| Named taxiway off a `Taxiways` list, until its last one is joined | ×10 its length | `OffTaxiwaysFactor` (constant) |
| Turning back (≥ 150°) | 2000 m | — |

Zero selects the default and a negative value disables a cost. `Route.Length` is always the real length.

### Custom routes: via points and taxiways

Two `RouteOptions` fields shape the route itself. Every routing function honours them (`Route`, `RouteToRunway`, `RouteToRunwayEntry`, `RouteToRunwayFrom`, `RouteToParking`, `RouteToParkingFrom`, `RouteFromRunway`):

- `Via []NodeID`: the route passes these nodes in order. Every leg uses the same search and costs, and at a via point the route goes on the way it arrived. It never turns back there, so a via point at a dead end cannot be passed.
- `Taxiways []string` ("via F, L"): the names must appear in `Route.Taxiways` in this order, matched case-insensitively. Until the last one is joined, other named taxiways cost `OffTaxiwaysFactor` (×10) their length, so they serve only as connectors. After the last one the route goes on freely to its destination.

```go
route, err := g.RouteToRunway(c22, "30", airport.RouteOptions{Taxiways: []string{"F", "L"}})
// 2503 m via [F L] (the default is [H1 K L])

var re *airport.RouteError
_, err = g.RouteToRunway(b14, "24", airport.RouteOptions{Taxiways: []string{"JO"}, HalfSpan: 32.4})
if errors.As(err, &re) && errors.Is(err, airport.ErrTooNarrow) {
    fmt.Println("aircraft too big for", re.Taxiway) // JO
}
```

A custom route never skips the size check. Where only a route the aircraft does not fit would follow the request, the error is `ErrTooNarrow` and the route is not returned `Tight`. Failures come as a `*RouteError` naming the via point (`Via` index and `Node`) or the taxiway (`Taxiway`), so a UI can say "does not connect" or "too big for JO":

| Error | Meaning |
|---|---|
| `ErrViaUnreachable` | Via point `Via` cannot be reached in order without turning back at the previous one (or the node does not exist) |
| `ErrNoRoute` with `Via == len(opts.Via)` | The destination cannot be reached from the last via point |
| `ErrTaxiwaysNotFollowed` | No route follows the taxiways in order; `Taxiway` is the first one it cannot reach |
| `ErrTooNarrow` | Only a route the aircraft does not fit would work; `Taxiway` is where it does not fit |
| `ErrUnknownTaxiway` | The airport has no taxiway of that name (`TaxiwayNames()` lists them) |

All except `ErrUnknownTaxiway` wrap `ErrNoRoute`. These errors appear only when the request is at fault: a destination that cannot be reached at all returns the plain error. `ValidateRouteOptions(opts)` checks via nodes and taxiway names before routing. `RemainingOptions(opts, walked)` drops the via points and taxiways that a walk (a pushback, a runway exit) already passed, so a search can continue from the walk's end.

### Runway entries and exits

`RunwayEntries("24")` lists the taxiways onto a runway end for departures, nearest the threshold first (entries as far from it in taxiway name order, so the list is the same every time), with the runway remaining ahead of each (`Remaining`) and the turn onto the runway (`Angle`). `RunwayExits("24")` lists the exits for landings on it. An entry onto 24 is an exit for landings on 06 driven the other way. Exits turning more than `MaxExitAngle` (90°) point back along the runway and are left out. A departure at taxi speed turns sharper: entries may turn up to `MaxEntryAngle` (135°), because threshold entries often meet the runway square or slightly back (LKPR 12 at L, 120°).

Scenery data sometimes draws a taxiway ending on another node without sharing it: at LKPR the F lead-in ends on the 06 centreline beside the runway node. `BuildGraph` joins a dead end to another node within 3 m, so the lead-in reaches the runway.

```go
entries, _ := g.RunwayEntries("24") // A and Z (3510 m ahead), B (2406 m), L (1549 m) at LKPR
route, err := g.RouteToRunwayEntry(idx, "24", "B", airport.RouteOptions{})
// 965 m via [H1 H JO J D B]; route.Entry == "B"
```

An unknown entry name returns `ErrUnknownEntry`. When several entries share a name, the reachable one with the most runway ahead wins.

On LKPR, `BuildGraph` takes about 0.2 ms and a route a few milliseconds.

## GeoJSON

```go
b, err := l.GeoJSON()            // FeatureCollection: runway Polygons, taxiPath LineStrings,
                                 // parking and taxiPoint Points, raw fields in properties
f := route.Feature()             // a route as a LineString Feature
```

Coordinates are `[longitude, latitude]` per RFC 7946. Every feature has a `kind` property (`runway`, `taxiPath`, `parking`, `taxiPoint`, `route`).

## Procedures: SIDs, STARs, approaches

`ProcedureLoader` reads an airport's departures, arrivals and approaches with their runway, enroute and approach transitions and every leg (ARINC 424 leg type, fix and position, turn direction, course, distance, altitude and speed constraints, IAF/FAF/MAP). Feed it messages like the layout `Loader`:

```go
pl := airport.NewProcedureLoader(client)
pl.Request("LKPR")
for msg := range client.Stream() {
    if p, ok := pl.Handle(msg); ok {
        fmt.Println(len(p.Departures), "SIDs", len(p.Arrivals), "STARs", len(p.Approaches), "approaches")
    }
}
```

A SID is flown runway transition → `Legs` → enroute transition; a STAR enroute transition → `Legs` → runway transition. Courses are magnetic; `Procedures.MagVar` is the facility's MAGVAR (356 = 4° east, true = magnetic + 4).

`ProcedurePath(legs, start, startAlt, magVar, turnRadius)` turns legs into points for a map: straight between fixes, turns (Dubins, in the charted direction) where the aircraft turns by heading (a charted turn, a course intercept, a course reversal), open legs (to an altitude, manual termination) approximated from the climb gradient; a leg to a DME distance ends where its course reaches that distance from `Leg.Origin`, the recommended navaid (older dumps have none: that far from the leg's start, 20 km at most). `Leg.Constraint()` prints a leg's constraint as charts do (`≥4000`, `FL070`, `≤210KT`).

To fly a procedure rather than draw it, resolve it into `NavPoint`s: one per fix (ident, kind, position, IAF/FAF/MAP, fly-over) plus a computed point where a leg without a fix ends (a climb to an altitude at 5%, a DME distance, an intercept of the next course, or a heading to radar vectors, `Vectors`). Each carries its altitude window in meters (`AltMin`/`AltMax`, 0 = none: AT sets both, at-or-above the minimum, at-or-below the maximum, between `Alt2`–`Alt1`), `SpeedMax` and the true `Course` flown to it; the same fix twice in a row (a STAR ending at the approach's IAF) is merged. `ResolveSID(name, runway, enroute, start, startAlt)`, `ResolveSTAR(name, enroute, runway)`, `ResolveApproach(name, transition)` and `MissedApproach(name)` return `ErrNoProcedure` or `ErrNoTransition` when a name is unknown. For ATC-style assignment, `SIDsFor`, `STARsFor` and `ApproachesFor` list a runway's procedures, `SIDToward(runway, exitFix)` and `STARFrom(runway, entryFix)` pick one by the flight plan's first or last fix, `BestApproach(runway)` prefers ILS, then GLS, RNAV, LOC, VOR, NDB, and `Arrival(runway, entryFix)` chains the STAR and the best approach through the transition where the STAR ends:

```go
sid, enroute, _ := p.SIDToward("24", "VOZ")
dep, _ := p.ResolveSID(sid.Name, "24", enroute, der, elevation) // VOZ4A: PR402 PR403 PR404 VOZ
arr, _ := p.Arrival("06", "GOLOP")
// GOLO4T + ILS 06 via KUVIX: GOLOP PR711 PR712 PR513 KUVIX PR741 PR742 CI06 FF06 RW06,
// at or above 1219 m (4000 ft) from PR741 to FF06, the threshold RW06 the MAP.
```

### The flown route

`FlownRouteFor(FlownRequest)` lays out a whole flight as one line, for a map, a flight page or a copilot's navigation. You give it both layouts, the departure and arrival runway ends, both airports' `Procedures`, the filed enroute fixes (`RouteFix`: ident, position, optional altitude) and, optionally, the SID, STAR and approach (with transitions) ATC cleared. It returns `FlownRoute`:

- `Points`: one line from the runway to the threshold. Each fix carries its ident, `LegConstraint` (feet and knots), fly-over flag and phase (`sid`, `enroute`, `star`, `approach`). Points between fixes are turns and course legs drawn as `ProcedurePath` draws them.
- `Missed`: the missed approach, as its own line from where the final ends.
- The procedures taken: `SID`, `STAR`, `Approach` (`"synthetic"` for a made-up final), and their transitions.

How each part is chosen:

1. **Departure.** The SID is the one cleared, else the one ending at a route fix (the latest along the route). A SID cleared for another runway (filed before the runway changed) counts as not given: one of its family serving the runway is taken (LANU1F for 16 becomes LANU1E for 11), else any; the same goes for a STAR, and an approach for another runway gives way to `BestApproach`. It is flown as its runway transition, common legs and enroute transition, and joins the route at its last fix. Without a SID the aircraft flies the runway heading for 5 NM (`FlownClimbOutNM`), then turns toward the first fix, so there is no hairpin back over the runway.
2. **Arrival.** The STAR is the one cleared, else the one entered at a route fix (the latest along the route). The route is cut where the STAR is entered.
3. **Approach.** The approach is the one cleared, else `BestApproach` (ILS, then GLS, RNAV, LOC, VOR, NDB). Its transition is the one cleared, else the one starting at the STAR's last fix, else the final from that fix when the final passes it, else the transition whose first fix is nearest. The STAR's closing vectors (heading legs after its last fix) are left out when an approach takes over there.
4. **No approach.** A synthetic final joins the extended centreline 10 NM out (`FlownFinalNM`) on a 3° path. A base leg comes first when the intercept would be more than 90°.

The points are not smoothed. `FlownRoute.Smoothed(radius)` rounds the fly-by corners (`SmoothPath`) but keeps fly-over fixes and reversals of 150° or more, so a turn never cuts a fly-over fix or loops.

Not in the simulator's data: STAR altitude constraints at LKPR are empty (the AIP chart has them), and the `HOLDING_PATTERN` fields are rejected by MSFS 2024 — do not request them. `pkg/traffic` builds its own holds on STAR fixes instead ([Holding](traffic-separation.md#holding)).

## Airport limits

`LimitsFor(layout, procedures)` returns the values that belong to the airport rather than to the aircraft, taken from the facility data where it has them and from `KnownLimits` (published values, keyed by ICAO code) otherwise:

| Field | Source | Default |
|-------|--------|---------|
| `TransitionAltitudeFt` | `KnownLimits` (LKPR 5000, EDDF/EDDM 5000, LOWW 10000, EGLL 6000, LFPG 5000, EHAM 3000, EPWA 6500, LSZH 7000), else the facility's `TRANSITION_ALTITUDE` | 5000; 18000 for K… and C… codes |
| `ClimbHandoverFt` (above the field) | the SIDs' initial climb: the highest CA/VA/FA leg starting a runway transition, minus the elevation, at least `MinClimbHandoverFt` (1500) | `DefaultClimbHandoverFt` (1500) without procedures |
| `InitialClimbFt`, `InitialClimbs` (per SID) | `KnownLimits` (EDDM 7000, LOWW 5000, EGLL 6000); `InitialClimbFor(sid)` picks | `DefaultInitialClimbFt` (FL100) |
| `TaxiMaxKts` / `ApronMaxKts` | `KnownLimits` | 30 / 15 |
| `PreferredRunways` | `KnownLimits` (LKPR 24, then 06; EGLL 27R, 27L), else the ends the data marks `primaryPreferred` / `secondaryPreferred` (in runway order) | none |
| `MSAFt`, `NoReverseThrust` | `KnownLimits` (no reverse: EDDM, LOWW) | unknown / false |
| `Tower` | `KnownLimits` (LKPR) | nil: the facility's tower position |
| `GoAroundFt` | `KnownLimits` (LKPR 5000) | 0: the missed approach in the facility data |
| `DeicingPads`, `Tugs`, `FuelTrucks`, `Stairs`, `GPUs`, `Buses`, `FollowMe` | `KnownLimits` | none / 0: sized by the stands |

At LKPR the SIDs climb to 1700 ft on the runway heading first; the field is at about 1200 ft, so the hand-over stays at the 1500 ft floor. Pass the limits to `traffic.TaxiRequest.Airport` / `ArrivalRequest.Airport`, and `nav.RunwayLimitsFrom(lim)` gives the preferential runways to `nav.ActiveRunways` (or to a `nav.RunwaySelector`, which keeps the runway in use, see [Keeping the runway in use](nav-weather.md#keeping-the-runway-in-use)). `Graph.Apron(node)` reports a stand's junction with the taxilane, where `ApronMaxKts` applies.

```go
lim := airport.LimitsFor(layout, &procs) // LKPR: TA 5000, hand-over 1500 ft, 24 then 06
use := nav.ActiveRunways(layout, weather, nav.RunwayLimitsFrom(lim))
```

## Which airport an aircraft is at

`Locate(LocateQuery, layouts)` names the airport a position is at among the airports around it (load those within about 15 km). It reports the airport, what of it the position is on (`OnRunway`, `OnTaxiway`, `AtParking`, `OnApproach`, `OnDeparture`, `NearAirport`), that runway, runway end, stand or taxiway, and the distance.

- **On the ground** the airport whose surface is nearest wins: its runway rectangles, taxiway segments with their width, and parking spots with their radius. An airport without any geometry is its reference point. Most of the simulator's idents are like that: 603 of 693 around the test airports, mostly heliports and private strips. Where two airports share a surface, the larger wins, then a four-letter ICAO code, and the other is in `Alternatives`. Two cases do this: aliases (196 four-letter airports have another ident at the very same spot, such as EBBR/EBMB or PAAW/KEB) and a strip inside a larger field.
- **In the air** it picks the runway end whose approach corridor (10 NM, 150 m either side widening at 10°) or departure corridor (5 NM, widening at 15°) the position is in. The height fits a 3° glide path or a 7° climb. `Track` and `VerticalFpm` tell an approach from a departure on the same line. `RunwayMeters` (the runway the aircraft needs) leaves out the corridors of shorter runways. Off every corridor it is near the nearest surface, within `LocateNearMeters` (5 km). Beyond that it is at no airport.

`Tracker` follows one aircraft through whole flights. It locates on the ground and remembers where the aircraft took off, then keeps to that airport's departure while it climbs out. On an approach it keeps to its destination (`SetDestination`) or to the approach it was already flying. Where two fields' corridors overlap, one position alone cannot tell them apart; the flight can.

`tools/locate-eval` measures both on facility dumps. The sample: the ten test airports and 60 crowded spots from the simulator's world list, each with every airport within 15 km. It samples every stand and taxi node, runway centrelines and edges, the same 25 m off, approaches and departures, and whole flights through a `Tracker`. The plain nearest-reference-point method is shown next to it:

| | Locate / Tracker | Nearest reference point |
|---|---|---|
| Stands, taxi nodes, runways (79,000) | 99.99–100% | 91–92% |
| Approaches, with track and vertical speed | 99.7% | 33% |
| Departures, with track and vertical speed | 99.1% | 42% |
| Flights: departures, approaches to the destination | 100% | 31–42% |
| Flights: approaches with no destination | 99.65% | 31% |

The remaining misses are distinct strips on one line or crossing each other's corridors, such as El Vergel and Los Gavanes, 1.8 km apart on the same runway line.

## Seeing it on a map

[`cmd/airport-map`](https://github.com/mrlm-net/simconnect/tree/main/cmd/airport-map) serves the layout on a Leaflet map with every feature's raw values and overlapping-stand highlighting. Setting up a new flight previews its route: a departure from stand to runway (full length or at an entry), an arrival from the runway exit to the stand with the vacate stop, and via points picked on the map. Run it with `-dump` to save an airport's raw records, and with `-file` to view them without the simulator. The Procedures panel draws the SIDs, STARs and approaches of a runway as charts do: pick one from the list to see its fixes (VOR, NDB, waypoint symbols), constraints, tracks and distances, direction arrows, and where a STAR ends in radar vectors.

The sidebar has one tab per task: **Traffic** (new flights, aircraft cards with their clearances, the [ATC game](atc-game.md)), **Sequence**, **Schedule**, **Radio**, **Airport** (ATIS, tower, weather, airport info, procedures, VFR circuits and reporting points, de-icing pads) and **Map** (base map, panel position, layers such as live traffic, safe zones, overlapping and occupied stands). A Quick reference button opens a help dialog. Map buttons show the whole airport, your aircraft or the world view, open the layers, go full screen with the panel, and hide or show the panel.

To drive an AI aircraft along a route, see [Departure Taxi](traffic-taxi.md). The map's scheduled traffic, world view and landing sequence are described in [Traffic Manager](traffic-manager.md#on-the-airport-map), [Traffic Picture](traffic-picture.md#on-the-airport-map) and [Airborne Separation](traffic-separation.md#the-landing-sequence).
