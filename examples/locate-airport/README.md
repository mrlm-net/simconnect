# Locate Airport Example

## Overview

This example finds the airport nearest the user aircraft. It reads the aircraft's position from the simulator, requests the airports around it, and picks the closest one with the haversine formula.

## What It Does

1. **Connects to the simulator** — Retries every 2 seconds until the simulator is up
2. **Reads the user position** — Requests `CAMERA STATE`, `CAMERA SUBSTATE`, `PLANE ALTITUDE`, `PLANE LATITUDE` and `PLANE LONGITUDE` every second (definition 2000)
3. **Reads nearby aircraft** — Requests the aircraft within 10 km once (definition 3000) and prints each
4. **Requests airport data** — With the first position, calls `RequestFacilitiesListEX1` once for the airports in the reality bubble
5. **Finds the nearest airport** — For each airport list packet, computes the great-circle distance to every airport and prints the closest

## Prerequisites

- Windows OS (SimConnect is Windows-only)
- Microsoft Flight Simulator 2020/2024 running
- SimConnect SDK installed
- An aircraft loaded in the simulator

## Running the Example

```bash
cd examples/locate-airport
go run main.go
```

## Expected Output

```
⏳ Waiting for simulator to start...
✅ Connected to SimConnect, listening for messages...
...
     Camera State: ..., Camera Substate: ..., GPS Position Alt: ..., GPS Position Lat: ..., GPS Position Lon: ...
🔎 Requested airport list (for closest-airport search)
🏢 Received facility list (airport list): RequestID=5000, ArraySize=..., Packet=... of ...
✅ Closest airport Ident: <ICAO> (approx: ... degrees, ... m / ... km)
```

The position lines repeat every second; the closest airport is printed for each airport list packet.

## Code Explanation

### Key APIs Used

- **AddToDataDefinition()** — Define the position data structure
- **RequestDataOnSimObject()** — Request position updates every second
- **RequestDataOnSimObjectType()** — Request the aircraft around the user aircraft
- **RequestFacilitiesListEX1()** — Request the airports in the reality bubble
- **calc.HaversineMeters()** — Great-circle distance between coordinates (from `pkg/calc`)

### Haversine Formula

```go
import "github.com/mrlm-net/simconnect/pkg/calc"

distMeters := calc.HaversineMeters(lat1, lon1, lat2, lon2)
```

### Position Tracking

Position data is requested every second:

```go
client.AddToDataDefinition(2000, "CAMERA STATE", "", types.SIMCONNECT_DATATYPE_INT32, 0, 0)
client.AddToDataDefinition(2000, "CAMERA SUBSTATE", "", types.SIMCONNECT_DATATYPE_INT32, 0, 1)
client.AddToDataDefinition(2000, "PLANE ALTITUDE", "feet", types.SIMCONNECT_DATATYPE_FLOAT64, 0, 2)
client.AddToDataDefinition(2000, "PLANE LATITUDE", "degrees", types.SIMCONNECT_DATATYPE_FLOAT64, 0, 3)
client.AddToDataDefinition(2000, "PLANE LONGITUDE", "degrees", types.SIMCONNECT_DATATYPE_FLOAT64, 0, 4)

client.RequestDataOnSimObject(2001, 2000, types.SIMCONNECT_OBJECT_ID_USER, types.SIMCONNECT_PERIOD_SECOND, types.SIMCONNECT_DATA_REQUEST_FLAG_DEFAULT, 0, 0, 0)
```

### Airport List Parsing

Each airport list entry holds the ident, region, latitude, longitude and altitude. The entry size differs between MSFS 2020 and 2024, so the example reads the fields at offsets derived from the entry size SimConnect reports.

## Use Cases

- **Navigation planning** — Find alternate airports within range
- **Approach procedures** — Identify surrounding airfields for diversion
- **Emergency planning** — Locate nearest suitable landing options

## Related Examples

- [`read-facility`](../read-facility) — Retrieve single facility by ICAO code
- [`read-facilities`](../read-facilities) — Query facilities with filtering
- [`all-facilities`](../all-facilities) — Enumerate complete facility database

## See Also

- [Facilities Data](../../pkg/datasets/facilities) — Pre-built facility data definitions
- [Facilities guide](../../docs/guide-facilities.md) — Requesting facilities
