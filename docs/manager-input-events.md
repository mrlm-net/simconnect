---
title: "Input Events (Manager)"
description: "MSFS 2024 input events through the manager: enumerate, read, write and subscribe to cockpit input events on its lifecycle-managed connection."
section: "manager"
order: 7
---

# Input Events (Manager)

The `Manager` interface has the same Input Event methods as the engine client, with the same arguments. [Input Events](guide-input-events.md) covers enumeration, hashes, reading and writing values, subscriptions, the value helpers and a complete example. This page covers only what the manager adds.

> **MSFS 2024 only.** The Input Event API does not work with MSFS 2020; see [Input Events](guide-input-events.md). Without a connection the manager methods return `ErrNotConnected` before reaching the DLL.

## Methods

These six methods are on the `Manager` interface, so you do not need `mgr.Client()`:

- `EnumerateInputEvents(requestID uint32)`
- `GetInputEvent(requestID uint32, hash uint64)`
- `SetInputEventDouble(hash uint64, value float64)`
- `SetInputEventString(hash uint64, value string)`
- `SubscribeInputEvent(hash uint64)`
- `UnsubscribeInputEvent(hash uint64)`

Each returns `error`. Receive the responses with a manager subscription (`Subscribe` or `SubscribeWithFilter`) instead of the engine stream:

```go
sub := mgr.SubscribeWithFilter("input-events", 50, func(msg engine.Message) bool {
    switch types.SIMCONNECT_RECV_ID(msg.DwID) {
    case types.SIMCONNECT_RECV_ID_ENUMERATE_INPUT_EVENTS,
        types.SIMCONNECT_RECV_ID_GET_INPUT_EVENT,
        types.SIMCONNECT_RECV_ID_SUBSCRIBE_INPUT_EVENT:
        return true
    }
    return false
})
defer sub.Unsubscribe()
```

## Resubscribing on Reconnect

Each connection is a new SimConnect session, so subscriptions, enumerations and hashes from the last session are gone. By default the manager does not restore input event subscriptions.

A manager created with `manager.WithResubscribeOnReconnect(true)` records each successful `SubscribeInputEvent` (until `UnsubscribeInputEvent` for that hash) and subscribes the same hashes again when the next connection opens. Hashes may change between sessions, so the usual way is still to enumerate again in an `OnOpen` handler and subscribe to the hashes from the new enumeration:

```go
mgr.OnOpen(func(data types.ConnectionOpenData) {
    // Re-enumerate to rediscover hashes for the current session
    if err := mgr.EnumerateInputEvents(EnumReqID); err != nil {
        log.Printf("EnumerateInputEvents: %v", err)
    }
    // Re-subscribe once you have valid hashes from the enumeration response
})
```

## ErrNotConnected

Every method returns `manager.ErrNotConnected` when the manager has no active connection. This covers the startup window before the first successful connection and any reconnection gap.

```go
if err := mgr.EnumerateInputEvents(EnumReqID); err != nil {
    if errors.Is(err, manager.ErrNotConnected) {
        // Not yet connected — will retry from OnOpen handler
        return
    }
    log.Printf("EnumerateInputEvents failed: %v", err)
}
```

The manager does not queue or retry failed calls. Register your Input Event setup inside `OnOpen` so it runs automatically on each connection.

## See Also

- [Input Events](guide-input-events.md) — Engine-layer reference: descriptor fields, wire layout notes, hash extraction helpers, and complete enumeration/subscribe examples using the raw client
- [Manager Usage](usage-manager.md) — Full manager API reference including subscriptions and connection lifecycle
- [Request and ID Management](manager-requests-ids.md) — ID allocation strategy; `requestID` in `EnumerateInputEvents` and `GetInputEvent` must be in the user range (1–999,999,899)
