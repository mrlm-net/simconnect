# simconnect-events

Example demonstrating the system event hookups in the manager package.

This example shows three ways to consume events:

1. Callback-style handlers: `OnFlightLoaded`, `OnAircraftLoaded`, `OnFlightPlanActivated`, `OnFlightPlanDeactivated`, `OnObjectAdded`, `OnObjectRemoved`, `OnPause`, `OnSimRunning`, `OnCrashed`, `OnCrashReset`, `OnSoundEvent` and `OnView`, plus `OnConnectionStateChange`.
2. Channel-style subscriptions: `SubscribeOnFlightLoaded`, `SubscribeOnAircraftLoaded`, `SubscribeOnFlightPlanActivated`, `SubscribeOnFlightPlanDeactivated`, `SubscribeOnObjectAdded`, `SubscribeOnObjectRemoved`, `SubscribeOnPause`, `SubscribeOnSimRunning`, `SubscribeOnCrashed`, `SubscribeOnCrashReset`, `SubscribeOnSoundEvent` and `SubscribeOnView`.
3. A custom system event: `SubscribeToCustomSystemEvent("1sec", …)`, printed on every tick.

Run:

```bash
go run ./examples/simconnect-events
```

The program prints both handler-invoked messages and subscription messages when events occur in the simulator.
