---
title: "Client Data Areas (Manager)"
description: "Client Data Areas through the manager: define, request and write CDAs on its lifecycle-managed connection, as reader or writer."
section: "manager"
order: 6
---

# Client Data Areas (Manager)

The `Manager` interface has the same Client Data Area (CDA) methods as the engine client, with the same arguments. [Client Data Areas](client-data-area.md) covers the workflow, parameters, types, and complete reader and writer examples. This page covers only what the manager adds.

## Methods

These six methods are on the `Manager` interface, so you do not need `mgr.Client()`:

- `MapClientDataNameToID` — call it first, on both reader and writer
- `CreateClientData` — writer only
- `AddToClientDataDefinition`
- `RequestClientData` — reader
- `SetClientData` — writer
- `ClearClientDataDefinition`

Signatures and parameters are in the engine [API Reference](client-data-area.md#api-reference).

## Set Up on Every Connection

Each connection is a new SimConnect session, so mapped names, definitions and requests from the last session are gone. The manager does not restore them, even with `WithResubscribeOnReconnect(true)`; that option covers only flow, input event, system event and facility subscriptions. Run your CDA setup from `OnConnectionStateChange` (or `SubscribeOnOpen`) so it runs again on every reconnect:

```go
mgr.OnConnectionStateChange(func(old, new manager.ConnectionState) {
    if new != manager.StateConnected {
        return
    }
    if err := mgr.MapClientDataNameToID("MyAddon.Weather", WeatherAreaID); err != nil {
        log.Printf("MapClientDataNameToID: %v", err)
        return
    }
    // Reader: AddToClientDataDefinition per field, then RequestClientData.
    // Writer: CreateClientData, AddToClientDataDefinition, then SetClientData.
})
```

Receive updates with a manager subscription rather than the engine stream:

```go
sub := mgr.SubscribeWithFilter("weather-cda", 20, func(msg engine.Message) bool {
    return types.SIMCONNECT_RECV_ID(msg.DwID) == types.SIMCONNECT_RECV_ID_CLIENT_DATA
})
defer sub.Unsubscribe()

go func() {
    for {
        select {
        case msg := <-sub.Messages():
            cd := msg.AsClientData()
            if cd == nil || cd.DwRequestID != types.DWORD(WeatherReqID) {
                continue
            }
            weather := engine.CastDataAs[SharedWeather](&cd.DwData)
            log.Printf("Temperature: %.1f°C", weather.TemperatureC)
        case <-sub.Done():
            return
        }
    }
}()
```

## ErrNotConnected

Each of the six methods returns `manager.ErrNotConnected` if called when the manager has no active connection. This includes the period between startup and the first successful connection, and any reconnection gap when auto-reconnect is enabled.

```go
if err := mgr.CreateClientData(...); err != nil {
    if errors.Is(err, manager.ErrNotConnected) {
        // Not yet connected — defer setup to the OnConnectionStateChange handler
        return
    }
    log.Printf("CreateClientData failed: %v", err)
}
```

The manager does not queue or retry failed calls. Register your CDA setup inside `OnConnectionStateChange` or `SubscribeOnOpen` so it runs automatically on each (re)connection.

## ID Range

The `requestID` parameter in `RequestClientData` must be within the user range: **1 to 999,999,899**. The manager reserves 999,999,900–999,999,999 for internal use (its custom system events included).

Use `manager.IsValidUserID(id)` to validate an ID before use:

```go
const WeatherReqID uint32 = 1002

if !manager.IsValidUserID(WeatherReqID) {
    log.Fatal("ID conflicts with manager reserved range")
}
```

See [Request and ID Management](manager-requests-ids.md) for the complete ID allocation table and validation helpers.

## See Also

- [Client Data Areas](client-data-area.md) — Engine-layer reference: types, constants (`SIMCONNECT_CLIENTDATATYPE_*`, `SIMCONNECT_CLIENT_DATA_PERIOD`, `SIMCONNECT_CLIENT_DATA_REQUEST_FLAG`), and complete writer/reader examples
- [Manager Usage](usage-manager.md) — Full manager API reference including subscriptions and connection lifecycle
- [Request and ID Management](manager-requests-ids.md) — ID allocation strategy and conflict prevention
