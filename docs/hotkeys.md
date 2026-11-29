---
title: "Hotkeys"
description: "Keys and joystick buttons the player presses in the simulator, bound to an add-on's actions with pkg/hotkeys over SimConnect input groups: bind by name, rebind from a settings file, mapped again after a reconnect."
order: 19
section: "packages"
---

# Hotkeys

`pkg/hotkeys` binds keys and joystick buttons the player presses in the simulator to an add-on's actions, for example "answer the current checklist item" on Ctrl+Shift+C or a yoke button. It is built on SimConnect's input groups: `MapInputEventToClientEvent`, `SetInputGroupPriority`, `SetInputGroupState`, `RemoveInputEvent` and `ClearInputGroup`, which the engine and the manager also expose directly.

```go
h := hotkeys.New(0) // IDs from hotkeys.DefaultIDBase (0xB100)
h.Bind("checklistItem", "Ctrl+Shift+C", func() { crew.AnswerItem() })
h.SetBindings(loadedFromSettings) // the player's own bindings, by action name
h.Attach(client)                  // on every connect and reconnect
for msg := range client.Stream() {
    if h.Handle(msg) {
        continue
    }
    // …
}
save(h.Bindings()) // map[action]definition for the settings file
```

- A definition is SimConnect's input string: keys joined with `+` (`"Ctrl+Shift+C"`, `"VK_F12"`), or a joystick input (`"joystick:0:button:5"`). Which keys MSFS 2024 passes to SimConnect, and its joystick numbering, still need a live check.
- `Bind` before or after `Attach`. Binding a name again moves the action to the new input: the old one is removed and the new one mapped.
- `Attach` maps every binding on the connection, with the group at the highest priority and on. Call it again after a reconnect.
- `Enable(false)` turns the group off, so the keys reach the simulator as usual.
- `Handle` calls the action of a pressed input (outside the lock) and reports whether the message was one of its own.

IDs: the input group is the ID base and the actions' client events are the base + 1 onwards, up to `MaxActions` (64). The default base, 0xB100, is clear of the traffic World's 0xA000 range. Give another base to `New` to move it.

## Hold actions (push-to-talk)

`BindHold(name, definition, onDown, onUp)` binds an action like `Bind`, and also maps the release: `onDown` runs when the input is pressed and `onUp` when it is released.

```go
h.BindHold("ptt", "joystick:0:button:3", radio.StartTalking, radio.StopTalking)
```

- It is mapped again after a reconnect, like `Bind`. Rebinding the name with `Bind`, `BindHold` or `SetBindings` moves it to the new input and keeps it a hold action. A nil `onDown` or `onUp` keeps the one it already had.
- SimConnect sends the release only while the group is on. After `Enable(false)` or a lost connection while the input is held, `onUp` does not come, so the host should also stop what `onDown` started at those points.
- `Bind` is unchanged: its actions map no release.

## Press to bind

`Capture(candidates, done)` waits for the player to press an input and calls `done` with its definition, ready for `Bind` or `BindHold`:

```go
h.Capture(nil, func(def string) { // nil: DefaultCaptureCandidates()
    h.BindHold("ptt", def, radio.StartTalking, radio.StopTalking)
    save(h.Bindings())
})
// h.CancelCapture() when the player closes the dialog
```

- SimConnect has no "any key" mapping, so Capture maps each candidate input in an input group of its own, at the highest priority. All candidates go to one client event, with the candidate's index as the event value, and the first press wins. The capture group is then removed: with `ClearInputGroup` when the client has it (the engine and the manager do), otherwise input by input.
- `DefaultCaptureCandidates()` is the keys `A`–`Z`, `VK_F1`–`VK_F12`, and buttons 0–31 of joysticks 0–3. Key combinations are not in it. A host can pass its own list, for example with `"Ctrl+Shift+C"`, or let the player type the definition.
- `done` runs from `Handle`, outside the lock. While a capture runs, the bound actions are not called. A reconnect during a capture maps it again. `Capture` needs a connection (`ErrNotAttached`), and only one capture runs at a time (`ErrCapturing`). Candidates SimConnect refuses are skipped; if it refuses all of them, `Capture` fails.
- Still to check live in MSFS 2024: that a press of a mapped key also reaches the simulator (inputs are mapped as not maskable, like `Bind`'s); which candidate wins when one press matches several (`"C"` and `"Ctrl+C"`); whether joystick buttons are passed while the simulator window is not focused; and the joystick numbering against the devices the player has.

IDs, from the base: release events base + 65 to base + 128 (`MaxActions` 64), the capture group base + 129 and its event base + 130. With the default base these are 0xB141–0xB180, 0xB181 and 0xB182. `Handle` claims a release event only for a hold action, and the capture event only once `Capture` has been called.
