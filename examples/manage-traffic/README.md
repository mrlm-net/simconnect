# Manage Traffic Example

## Overview

This example drives AI traffic with raw SimConnect calls, without `pkg/traffic`. At LKPR it parks non-ATC aircraft at gates and sends one departure from its gate through pushback and taxi to take-off on waypoints routed over the airport's own taxi graph. It also writes the taxi data it read as CSV and GPX files.

## What It Does

1. **Connects to the simulator** — Retries every 2 seconds; reconnects 5 seconds after the simulator goes away
2. **Reads the airport** — Facility definitions for the airport, parking spots, taxi paths, taxi points, runways and taxi names of `icao` (LKPR, a constant at the top of `main.go`)
3. **Prints and saves the taxi network** — The `TAXI_NAME` index table, each taxiway's nodes and extent, the taxiways near the departure gate; `taxi_points.csv`, `taxi_paths.csv` and one `taxiway-<name>.gpx` per named taxiway
4. **Parks aircraft** — `AICreateNonATCAircraftEX1` at the first `maxGates` (5) gates with a number, model `FSLTL A320 Air France SL`
5. **Spawns a departure** — At gate number 10 (`deptGateNumber`; another gate when there is none), facing the terminal
6. **Routes it** — Builds the taxi graph, finds the hold-short node for the runway, and routes gate → runway with Dijkstra; the route is written to `route-gate<N>.gpx`
7. **Flies it** — `AIReleaseControl`, then the waypoints (pushback, taxi, line-up and three climb points) sent with `SetDataOnSimObject`; its position is printed every second
8. **Cleans up** — On Ctrl+C every created aircraft is removed

## Prerequisites

- Windows OS (SimConnect is Windows-only)
- Microsoft Flight Simulator 2020/2024 running
- The model `FSLTL A320 Air France SL` installed (or change `model` in `main.go`)

## Running the Example

```bash
cd examples/manage-traffic
go run main.go
```

There are no flags: the airport, the number of gates, the model and the departure gate are constants in `main.go`. The CSV and GPX files go to the working directory, which is printed at start.

## Expected Output

```
ℹ️  Press Ctrl+C to exit
📁 Output dir: ...
⏳ Waiting for simulator...
✅ Connected to SimConnect
🟢 Simulator: ... v...
📍 Airport LKPR: lat=... lon=... alt=...m
  Runway: lat=... lon=... alt=...m hdg=...° len=...m
🏁 Facility batch complete (... remaining)
📦 Data ready: ... gates, ... paths, ... points, ... runways
📄 taxi_points.csv written (... rows)
📄 taxi_paths.csv written (... rows)
🔗 Graph: ... nodes, ... isolated (degree 0 in type-1/4 graph)
🅿️  Gate 1: spot #... tail=... (reqID=200)
🛫 Departure aircraft at gate #10 gate-hdg=...° spawn-hdg=...° rwy hdg=...° (reqID=210)
✅ Gate 1 parked: id=...
✅ Departure aircraft: id=... — releasing AI control
📋 Sending ... waypoints (pushback + ... taxi + lineup + 3 climb)
🗺️  GPX written: route-gate10.gpx (... ground waypoints)
📡 [DEPT] id=... lat=... lon=... alt=...ft hdg=...°
```

## Code Explanation

### Key APIs Used

- **AddToFacilityDefinition()** and **RequestFacilityData()** — The airport, parking, taxi paths, taxi points, runways and taxi names
- **AICreateNonATCAircraftEX1()** — Spawn the parked aircraft and the departure
- **AIReleaseControl()** — Take the departure away from the simulator's AI
- **SetDataOnSimObject()** — Send the `SIMCONNECT_DATA_WAYPOINT` list (definition 2000)
- **RequestDataOnSimObject()** — Follow the departure every second (definition 3000)
- **AIRemoveObject()** — Remove the aircraft on exit

### Routing

Parking spots and taxi points are offsets (`BiasX`, `BiasZ`) from the airport reference point. The example connects the taxi paths of type 1 (TAXI) and 4 (PATH) into a graph, leaving out any segment longer than `maxSegmentMeters` (500 m). It picks the taxi node a gate's spur joins, finds the hold-short node nearest the runway threshold, and routes between them with Dijkstra (`dijkstraTaxiPath`). Each node becomes a ground waypoint.

## Related Examples

- [`ai-taxi`](../ai-taxi) — The same departure with `pkg/airport` routing and the `pkg/traffic` taxi controller
- [`monitor-traffic`](../monitor-traffic) — Monitor AI traffic without control
- [`ai-traffic`](../ai-traffic) — Parked and en route ATC aircraft from `planes.json`
- [`airport-details`](../airport-details) — Query parking positions

## See Also

- [AI Traffic API](../../docs/engine-ai-objects.md) — The AI object methods
- [Traffic Guide](../../docs/traffic-guide.md) — The traffic packages built on these calls
