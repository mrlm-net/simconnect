# Read Waypoints Example

## Overview

This example requests the simulator's waypoint list and one airport's facility data on the same connection. It prints the number of waypoints in each list packet and LKPR's position and names.

## What It Does

1. **Connects to the simulator** — Retries every 2 seconds until the simulator is up; reconnects 5 seconds after it goes away
2. **Defines a facility request** — `AddToFacilityDefinition` for LKPR: `LATITUDE`, `LONGITUDE`, `ALTITUDE`, `ICAO`, `NAME`, `NAME64` between `OPEN AIRPORT` and `CLOSE AIRPORT`
3. **Requests the data** — `RequestFacilityData` for LKPR and `RequestFacilitiesList` for the waypoints
4. **Prints the replies** — the open message, each facility data packet (its request IDs, type and list position, and for LKPR the airport's fields), the end of the facility data, and the size of each waypoint list packet

## Prerequisites

- Windows OS (SimConnect is Windows-only)
- Microsoft Flight Simulator 2020/2024 running
- SimConnect SDK installed

## Running the Example

```bash
cd examples/read-waypoints
go run main.go
```

## Expected Output

```
ℹ️  (Press Ctrl+C to exit)
⏳ Waiting for simulator to start...
✅ Connected to SimConnect, listening for messages...
🏗️  Received SIMCONNECT_RECV_ID_FACILITY_DATA message!
  UserRequestId: 123
  ...
  Data:
    Latitude: ...
    Longitude: ...
    Altitude: ...
    ICAO: 'LKPR'
    ...
🏁 Received SIMCONNECT_RECV_ID_FACILITY_DATA_END message!
🛤️  Received SIMCONNECT_RECV_ID_WAYPOINT_LIST message!
  Number of waypoints: ..., size: ...
```

Every message also prints its ID first. The exact figures depend on the simulator and its scenery.

## Code Explanation

### Key APIs Used

- **AddToFacilityDefinition()** and **RequestFacilityData()** — one airport's fields, read as a struct with `engine.CastDataAs`
- **RequestFacilitiesList()** — the waypoint list, answered as `SIMCONNECT_RECV_ID_WAYPOINT_LIST` packets (`msg.AsWaypointList()`)

### Airport Data Structure

The facility data for LKPR is cast to a struct that matches the definition's order:

```go
type AirportData struct {
    Latitude  float64
    Longitude float64
    Altitude  float64
    ICAO      [8]byte
    Name      [32]byte
    Name64    [64]byte
}
```

### Facility Types

SimConnect distinguishes several facility list types:

| Type | Description |
|------|-------------|
| `AIRPORT` | Landing facilities with runways and parking |
| `WAYPOINT` | Navigation points used in flight planning |
| `NDB` | Non-Directional Beacons (radio navigation) |
| `VOR` | VHF Omnidirectional Range (radio navigation) |

### Requesting Waypoint Data

```go
client.RequestFacilitiesList(3333, types.SIMCONNECT_FACILITY_LIST_WAYPOINT)

for msg := range client.Stream() {
    if types.SIMCONNECT_RECV_ID(msg.SIMCONNECT_RECV.DwID) == types.SIMCONNECT_RECV_ID_WAYPOINT_LIST {
        list := msg.AsWaypointList()
        fmt.Println(list.DwArraySize) // waypoints in this packet
    }
}
```

The list comes in several packets. The example prints only each packet's size; reading the entries is left commented out in `main.go`.

## Related Examples

- [`read-facility`](../read-facility) — Retrieve single facility by ICAO
- [`read-facilities`](../read-facilities) — Query facilities with filtering
- [`locate-airport`](../locate-airport) — Find airports by geolocation
- [`all-facilities`](../all-facilities) — Enumerate complete facility database

## See Also

- [Facilities Data](../../pkg/datasets/facilities) — Pre-built facility data definitions
- [Facilities guide](../../docs/guide-facilities.md) — Requesting facilities
