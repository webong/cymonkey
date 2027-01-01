# Letting Cymonkey operate the app

The app connects out to Cymonkey and answers five calls. Use this when the app can
offer something better than its window, such as typed commands.

## Connection

Connecting a `macos-application` or `windows-application` target returns
`callerLaunch.environment` once. The owner passes it to the app:

- `CYMONKEY_CONTROL_URL`: the WebSocket to open. Accept `wss://`, or `ws://` only
  to this computer. Refuse a URL with a user name or password in it.
- `CYMONKEY_CONTROL_TOKEN`: send it as `Authorization: Bearer <token>`.
- `CYMONKEY_PROTOCOL`: must be `cymonkey/v1alpha1`. Send it back in the
  `X-Jangolova-Protocol` header.

Messages are JSON, at most 4 MiB. Each request is `{"id", "method", "params"}`, and
each answer repeats the `id` with either `result` or `error: {"code", "message"}`.
Answer in order. Closing the connection ends control, not the app.

## The five calls

| Method | Answer |
| --- | --- |
| `hello` | Protocol version, implementation, domains, runtimes and drivers |
| `capabilities` | The list of actions that work now, each with its effect and input schema |
| `describe` | The surfaces an action can name, and the consent state |
| `act` | `{"name", "input"}` in; the action's result out |
| `events` | What happened since a cursor |

`hello` must list domain `viewer` and runtime `macos-app` or `windows-app`. The exact
shapes are in `src/protocol/cymonkey/v1alpha2/protocol.schema.json`; validate the
app's answers against it.

Cymonkey checks its policy before it sends an action. The app checks again: the
surface exists, the action is one it reported, and the input matches the schema.
Refuse raw scripts, shell commands and starting other programs.

For picture and input on the app's own macOS window, use
`ExtSystem.SystemSurfaceController`. Give each capture an ID, and refuse input that
names an old one. On Windows use `WindowSurface` from `Ext.System.Windows`.

## Apple Events

```swift
import ExtSystem

let target = try SystemAppleEvent.target(bundleIdentifier: "com.example.App")
let reply = try SystemAppleEvent.send(target: target, eventClass: "abcd", eventID: "efgh")
```

The app must already be running; Ext never launches it. Keep a fixed list that maps
each command name to its codes and parameter types, and let callers choose only a
name. The sending app needs `NSAppleEventsUsageDescription`, and macOS asks the user
for each target app. Cymonkey itself sends no Apple Events.
