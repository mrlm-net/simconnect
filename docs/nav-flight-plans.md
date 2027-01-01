---
title: "Flight Plans"
description: "Plan an IFR flight with pkg/nav: runways in use, SID, airways, STAR and approach, cruise level, time and fuel, and write it as an MSFS .pln file."
order: 3
section: "nav"
---

# Flight Plans

`nav.Plan` builds an IFR flight plan from what the rest of the library already knows: the airports' layouts and procedures (`pkg/airport`), the weather and runway in use, and the airway graph. The plan can be printed, saved as JSON, or written as an MSFS `.pln` file.

```go
import "github.com/mrlm-net/simconnect/pkg/nav"
```

| Type / function | What it is |
|-----------------|-----------|
| `FlightPlanRequest` | Departure and arrival (`AirportInfo`), aircraft type, cruise level, runways, weather, runway limits |
| `AirportInfo` | An airport: `Layout` and `Procedures`, or only `Position` and `ElevationM` |
| `Plan(req, graph)` | Plans the flight; `graph` may be nil (all direct); `ErrNoAirport` when an airport has no position |
| `FlightPlan` | Runways, SID/STAR/approach, ICAO route, waypoints, cruise level, distance, TOC/TOD, ETE, fuel |
| `Waypoint` | One point: ident, region, kind, position, airway, phase, constraints, planned altitude, distance |
| `FlightPlan.PLN()` | The MSFS `.pln` (AceXML) file |
| `CruiseLevel`, `CruiseLevelRule` | Semicircular-rule cruise level (RVSM, above FL410, north/south countries), capped by the type and the distance |
| `LevelRule`, `LevelRuleFor` | The cruising levels of an airspace, IFR and VFR |
| `PerformanceFor` | Planning data of an ICAO type (speeds, rates, fuel flow, taxi fuel) |
| `FormatLLA` | A position in the `.pln` coordinate format |
| `FlightPlanRequest.Rules`, `VFROptions` | `RulesVFR` plans a VFR flight ([VFR plans](#vfr-plans)); "" or `RulesIFR` the IFR one |

## Planning a flight

```go
wx := nav.StaticWeather(240, 10, 9999, 15, 5, 1013) // or from nav.WeatherReader
fp, err := nav.Plan(nav.FlightPlanRequest{
    Departure:  nav.AirportInfo{ICAO: "LKPR", Layout: lkpr, Procedures: lkprProcs},
    Arrival:    nav.AirportInfo{ICAO: "LOWW", Layout: loww, Procedures: lowwProcs},
    Type:       "A20N",
    DepWeather: &wx,
    DepLimits:  nav.RunwayLimits{Preferred: []string{"24", "06"}},
}, graph)
if err != nil {
    return err
}
fmt.Print(fp)
pln, _ := fp.PLN()
os.WriteFile("LKPRLOWW.pln", pln, 0o644)
```

Layouts come from `airport.Loader`, procedures from `airport.ProcedureLoader`, the graph from `nav.LoadAirwayGraph` (a crawl saved by `examples/dump-airways`). The `examples/flight-plan` command loads everything from the simulator:

```bash
go run ./examples/flight-plan -from LKPR -to LOWW -type A20N -out LKPRLOWW.pln
```

```
LKPR/24 → LOWW/16  A20N  FL270  160 NM  ETE 0:30  track 138°M
route: VOZ5M VOZ M725 LANUX LANU7W
approach: ILS 16
fuel kg: taxi 150  trip 1330  contingency 67  alternate 0  reserve 1100  block 2647
  RW24     SID                   0.0 NM   1175 ft
  *        SID       VOZ5M       3.7 NM   2813 ft  ≥1700
  PR411    SID       VOZ5M      11.2 NM   6100 ft
  PR412    SID       VOZ5M      34.9 NM  16511 ft
  VOZ      SID       VOZ5M      47.3 NM  21992 ft
  TOC      ENROUTE              58.7 NM  27000 ft
  TABEM    ENROUTE   M725       69.3 NM  27000 ft
  TOD      ENROUTE              88.8 NM  27000 ft
  OKF      ENROUTE   M725       90.1 NM  26491 ft
  LANUX    STAR      M725       95.7 NM  15000 ft  6000–15000
  NERDU    STAR      LANU7W    126.8 NM  12847 ft  ≥6000
  WW671    APPROACH  ILS 16    143.0 NM   6798 ft  ≥5000
  FI16     APPROACH  ILS 16    145.1 NM   6039 ft  ≥5000
  RW16     APPROACH  ILS 16    159.7 NM    647 ft  600
```

## How the plan is made

1. **Runways.** `DepartureRunway` / `ArrivalRunway` when set, else `ActiveRunways` for the airport's weather (`DepWeather`, `ArrWeather`) and limits (`DepLimits`, `ArrLimits`). Without weather the wind is calm, so the longest runway (or the first preferred one) wins.
2. **Procedures.** Every SID from the departure runway (with each enroute transition) is resolved from the departure end of the runway, and every STAR to the arrival runway is joined to the best approach (`airport.Procedures.BestApproach`: ILS, then GLS, RNAV…) through the approach transition that starts where the STAR ends. Plan takes the pair with the shortest path: SID + great circle from the SID's last fix to the STAR's first + STAR and approach. Without STARs, the approach is entered through the transition that fits best, or at its final. Between airports closer than `ShortHopNM` (40 NM), plans that leave out the SID, the STAR or both (from the runway onto the approach) are also candidates, unless the request names that SID or STAR; the shortest still wins.
3. **Enroute.** Between the SID and the STAR the route follows the airway graph (`RouteOrDirect`); when the airways are more than `EnrouteMaxStretch` (1.5) times the direct distance — common around a TMA — it flies direct. An airport without procedures joins the airways at the nearest fix within 50 NM toward the other airport, direct from its runway threshold (or its position without a layout). With a `Variant` other than 0 the plan picks among the near-equal ways instead of always the shortest: up to 3 entry fixes, exit fixes and airway routes (`AirwayGraph.Routes`, each found again with the segments of the ones before made costlier), each no more than 3% longer than the best choice. The same variant picks the same way every time; the traffic engine passes a hash of the call sign, so one flow spreads over parallel airways.
4. **Cruise level.** `CruiseLevelRule` applies the cruising levels of the departure country (`LevelRuleFor`) to the magnetic track between the airports (`CruiseLevel` uses the east/west rule):
   - **Below FL290:** odd thousands on 000–179°, even on 180–359°.
   - **RVSM, FL290–FL410:** FL290, 310, 330 eastbound; FL300, 320, 340 westbound.
   - **Above FL410:** 4,000 ft apart, FL410, 450, 490 eastbound and FL430, 470, 510 westbound.
   - **Without RVSM** (`LevelRule.NoRVSM`): from FL290, FL290, 330, 370 eastbound and FL310, 350, 390 westbound.
   - **Italy, France, Portugal and Spain:** split north and south, southbound odd. **New Zealand:** southbound even.

   It takes the highest such level up to the type's `MaxFL` at which the climb and descent (from the rates and speeds in `Performance`) leave at least 15% of the distance level, and at least 2000 ft above the higher airport. Set `CruiseFL` to force a level.

   `MaxFL` is the highest level the type is normally planned at, not its certified ceiling. An A320 goes to FL370, a 737-800 to FL380 and the long-haul twins to FL370–FL390. Business jets go higher (FL410–FL450, on the 4,000 ft levels), and turboprops lower (a King Air 350 FL270, an ATR FL230). `LevelRule.Valid(fl, track, vfr)` also gives the VFR levels, the IFR ones plus 500 ft below FL200 (FL35, 55 eastbound), as in the ICAO table of cruising levels.
5. **Profile.** Every waypoint gets its distance from the start and a planned altitude: a straight climb to the top of climb, level, a straight descent from the top of descent, kept within the waypoint's constraints. `TOC` and `TOD` are inserted as waypoints of kind `PointProfile`.
6. **Time and fuel.** ETE is the climb, cruise and descent at the type's speeds, without wind. Trip fuel is the cruise fuel flow over that time plus half as much again during the climb; contingency is 5% of it, the final reserve 30 minutes at the cruise flow, the alternate `AlternateFuelKg`, and the block adds taxi fuel.

The magnetic variation comes from the departure's procedures (`Procedures.MagVar`), else the arrival's, else it is 0.

## Waypoints

`FlightPlan.Waypoints` runs from the departure runway threshold (or airport) to the arrival threshold (or airport). Each point has a `Phase` (`SID`, `ENROUTE`, `STAR`, `APPROACH`) and the `Airway` it is reached by: an airway name, `DCT`, the SID or STAR name, or the approach name. Constraints are in feet (`AltMinFt`, `AltMaxFt`, both set and equal for an "at") and knots (`SpeedMaxKts`); `Constraint()` formats them as charts do. Computed points of the procedures (the end of a climb, a heading to radar vectors) have no ident.

`PositionAt(distNM)` gives the position, planned altitude and track at a distance along the plan. The [Traffic Manager](traffic-manager.md#appearing-airborne) uses it to make an aircraft appear en route, where its flight would be by then.

`Route` is the ICAO route (item 15): the SID and its last fix, then airway and fix at each change of airway, the STAR's first fix and the STAR — `VOZ5M VOZ M725 LANUX LANU7W`, or `DCT FOLWU L984 SULUS Z650 TONSU Z35 LOMKI LOMK8T` from an airport without procedures.

## The .pln file

`PLN()` writes the MSFS flight plan format (`SimBase.Document`, AceXML version 1,1):

- header: `Title`, `FPType` IFR (VFR for a [VFR plan](#vfr-plans)), `RouteType` (HighAlt from FL180, else LowAlt), `CruisingAlt`, departure and destination ID, position (`DepartureLLA`, `DestinationLLA`) and name, `DeparturePosition` (the runway), `AppVersion`;
- one `ATCWaypoint` for the departure airport, each charted fix, and the destination airport. SID fixes carry `DepartureFP` and `RunwayNumberFP` (with `RunwayDesignatorFP` for L/R/C), STAR fixes `ArrivalFP`, approach fixes `ApproachTypeFP` (ILS, RNAV, VORDME…; none for a GLS, which the simulator has none of) and the runway, enroute fixes their `ATCAirway`. Every fix has its `ICAORegion` and `ICAOIdent`;
- positions in the `.pln` format with the planned altitude: `N50° 6' 3.13",E14° 15' 36.23",+001247.00` (`FormatLLA`).

Runway thresholds, computed points and TOC/TOD are left out: the simulator rebuilds the procedures from their names.

### Reading a .pln

`ReadPLN(r)` and `ReadPLNFile(path)` read a `.pln` as MSFS 2020/2024 and `PLN()` write it, into a `PLNPlan`. They take what the file says and work nothing out:

- **Header:** title, rules (`FPType`), route type, cruise altitude in feet, departure and destination ID, and `DeparturePosition`.
- **Procedures:** the SID with its runway (`DepartureFP`, `RunwayNumberFP` and `RunwayDesignatorFP`: "6" becomes "06", "LEFT" becomes "L"), the STAR, and the approach with its runway, read from the waypoints. The MSFS 2024 layout (`AppVersionMajor` 12, e.g. SimBrief's "M24" export) names them in `DepartureDetails`, `ArrivalDetails` and `ApproachDetails` instead; those are read as well, and the waypoints win where both say. The approach's runway is the arrival runway.
- **Waypoints:** id, type, ident and region, position and altitude (`ParseLLA`), and the airway they are reached by. The MSFS 2024 layout has no `WorldPosition` on its waypoints: their position stays 0,0, and `PLNResolver` looks them up.

`NewPLNResolver(nav.NewNavLoader(client), plan, airportAt)` fills them in: intersections, VORs and NDBs by ident, region and kind through the facility API (a fix in the plan twice asked once), airports with `airportAt` (an `AirportLister.RequestAll` list, loaded layouts; nil leaves them). Call `Start`, feed every message to `Handle`, `Expire` now and then, until `Done`; `Missing` lists what stayed without a position (unknown fixes, user points, airports the lookup did not know). Live, SimBrief's M24 export LKPR–LKPD: BEKVI.LK at 50.0734, 14.7224.

A `.pln` has no alternate airport field, so none is read.

**The active plan in MSFS 2024.** The `FlightPlan` system state is the active plan's path, and the `FlightLoaded` state is the flight's `.FLT`. Live, with no plan loaded, MSFS 2024 gave an empty `FlightPlan` and `…\MISSIONS\Custom\CustomFlight\CustomFlight.FLT`, with `[ATC_Aircraft.0] ActiveFlightPlan=False`. What 2024 reports for a plan made in the EFB or on the world map has not been checked yet.

## VFR plans

`FlightPlanRequest.Rules` `nav.RulesVFR` ("VFR", any case) plans a VFR flight instead; "" or `RulesIFR` is the IFR plan above, unchanged.

- **Way:** from the departure runway (or airport) out through the departure's visual reporting point nearest the arrival, in through the arrival's nearest the departure, to the arrival runway. The points are `airport.VFRFor`'s (the shipped Czech VFR Manual points of LKPR, LKPD, LKTB, LKKV and LKMT, or the `airport.vfr` table), each used within `VFRPointRadiusNM` (30 NM) of its airport, and both left out when they stretch the way by more than `EnrouteMaxStretch`. An airport without points is flown direct: LKJI to LKKB is `DCT`. `VFROptions.NoReportingPoints` always flies direct. The points are waypoints of kind `PointUser`; `Route` reads `DCT ECHO DCT NOVEMBER`.
- **No procedures:** no SID, STAR, approach or airway, even where the airports have them. A `SID`, `STAR`, `Approach` or `Route` in the request is not flown, and `Notes` says so.
- **Cruising altitude:** the lowest VFR cruising level for the magnetic track at or above the highest ground known plus `VFROptions.MarginFt` (0: `DefaultVFRTerrainMarginFt`, 1,000 ft, an estimate). The levels are `LevelRule`'s with `vfr` set: magnetic track 000–179° odd thousands + 500 ft (3,500, 5,500), 180–359° even thousands + 500 ft (2,500, 4,500), below FL200, in the departure country's scheme (`LevelRuleFor`). The odd/even split by magnetic track is CAP 493's table of cruising levels (Manual of Air Traffic Services Part 1, section 1 chapter 2, table 5, 31 October 2025: FL30, 50, 70 for less than 180°, FL40, 60, 80 from 180°). The +500 ft for VFR is the common convention, not checked against a read source here, so take it as an estimate. A `CruiseFL` the player gives is flown as given, with a note when it is not a VFR level for the track or is below the safe altitude.
- **Ground:** `nav` has no terrain data. The highest ground it knows is the two airports' elevation and `VFROptions.TerrainFt`, which the host gives (the highest terrain or obstacle along the way, feet above sea level).
- **Controlled airspace:** `VFROptions.CeilingFt` (and `CeilingName`) is the base of the controlled airspace over the way. When the level is less than `VFRCeilingBufferFt` (500 ft, an estimate) below it, the plan cruises at the highest 500 ft step that far below, off the level rule, if that is still at or above the safe altitude. If it is not, the plan keeps the safe level and a note says that a clearance is needed.
- **Below 3,000 ft:** where a state applies the level rule only higher up (CAP 493 asks for it above 3,000 ft amsl outside controlled airspace, and its note 7 lets UK VFR flights above 3,000 ft amsl fly other levels), `VFROptions.LevelRuleFromAGLFt` (for example 3000) lets a plan whose safe altitude, rounded up to 500 ft, is less than that above the ground cruise there without the rule (noted). 0, the default, always applies the rule.
- **.pln:** `FPType` VFR, `RouteType` Direct, the departure airport, the reporting points as `User` waypoints (no ICAO ident), and the destination airport. No `DepartureFP`, `ArrivalFP`, approach or `ATCAirway`.

The vertical profile, time and fuel are worked out as for IFR, at the type's `Performance`. There is no light-aircraft type in the table yet, so a C172 plans as the generic jet, which gives a jet's time and fuel.

`world.PlanFlight` with `PlanRequest.Rules` "VFR" adds what the World knows. `TerrainFt` is raised to the highest airport of its list within 5 NM of the way, a lower bound of the ground (estimate). With `Options.Airspaces`, and no `CeilingFt` given, it takes the lowest floor of a class B, C or D airspace over the way that does not reach down to the ground (control zones are left out), sampled every NM. It reads no airways for a VFR plan.

## Performance

`PerformanceFor` knows the common airliners (A319 to A321neo, 737-800 to 737 MAX 8, A220-300, E190/E195, CRJ900, A330, A350, 767, 747-400, 777-300ER, 787), the ATR 72, Dash 8-400 and Twin Otter, business jets (Citations, Phenoms, Praetor, Learjet 25, PC-24) and business turboprops (PC-12, TBM 9, King Air); other types plan as a generic medium jet (`Performance.Type` is then empty). The figures are typical round numbers, not a particular airframe's. The table is replaceable at runtime as `nav.performance` ([Dictionaries](dictionaries.md)).

### Top of descent

`TopOfDescent(PerformanceFor(type), fromFt, toFt, gsKts, extraNM)` is how far before the point where it should be at `toFt` an aircraft starts down from `fromFt`: at its descent rate (`DescentFPM`) and ground speed above FL100, at the 250 kt limit below it (SERA.6001; 14 CFR 91.117), plus about a mile per 10 kt to slow to 250 kt (the pilots' rule of thumb) and `extraNM` (the slow-down to approach speed, a level segment). From FL360 to 4000 ft at 420 kt: about 137 NM with a 5 NM margin (132 without). `Performance.DescentMach` and `DescentIASKts` are the descent speeds, rounded and checked against the EUROCONTROL Aircraft Performance Database (indicative figures); a turboprop has no Mach.

## Limits

- No winds aloft: ETE and fuel are for still air.
- The profile is straight lines between TOC and TOD; constraints only clamp the planned altitude at their own waypoint.
- The airway graph covers the crawl radius around its centre (250 NM around LKPR in the test data); further out the route is direct.
- The weather from `WeatherReader` is at the user aircraft, so it is right for the departure only; give the arrival its runway or weather yourself.

## The player's choices

A plan the player edits before loading it gives its choices in the request. Each is optional ("" or 0 lets `Plan` choose as before):

- **Procedures:** `SID` and `SIDTransition`, `STAR` and `STARTransition`, `Approach` (by name, "ILS 24", any case) and `ApproachTransition`. Each is checked against its runway. A SID that is not one from the departure runway, a STAR or approach for another runway, or a transition the procedure lacks is chosen as without it, and `FlightPlan.Notes` says so ("SID LANU1F is not one from runway 11: chosen as without it").
- **CruiseFL:** the cruise level.
- **Route:** an ICAO item 15 the player typed ("LANUX DCT APRAQ", "VLM UL86 KEPAD"), flown between the SID and the STAR over the airways known (`AirwayGraph.ExpandRoute`). The SID and STAR are chosen for it: the pair with the shortest way onto the route's first fix and off its last. Procedure and airport names in it are passed over quietly. Fixes or airways not known are noted and flown direct; an airway that does not join its fixes leaves the route out, noted.

`world.PlanRequest` takes the same fields and passes them on. `PlanFlight` only plans: it reads both airports from the simulator (waiting for them, as for the World's own traffic) but loads nothing into the flight. The `.pln` is written by `FlightPlan.PLN`, separately, so a plan can be previewed and changed before it is loaded.
