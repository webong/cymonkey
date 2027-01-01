# Viewer runtimes

Cymonkey's `viewer` domain covers application and display runtimes that share
a five-operation contract. On macOS, the caller can attach through the
cooperative protocol or explicitly select the Ext driver for an already-running
window.

| Runtime | Purpose | Native drivers |
| --- | --- | --- |
| `macos-app` / `windows-app` | Understand and operate an explicitly allowlisted application. | macOS Apple Events and Accessibility; on Windows, what the app itself reports. |
| `macos-viewer` / `windows-viewer` | Observe pixels and inject bounded pointer or keyboard input into an explicitly selected display or window. | macOS ScreenCaptureKit/Core Graphics and Accessibility; Windows Graphics Capture/GDI and `SendInput`. |

Both are **viewer** runtimes. `render` remains the domain for a document,
scene, canvas, camera, or other visual composition that a cooperative runtime
explicitly exposes. A screenshot is an observation of a caller-owned computer display; it
does not turn an arbitrary desktop application into a render runtime.

## Attachment model

The default drivers, `macos-cooperative` and `windows-cooperative`, use a
cooperative attachment.

```text
caller-owned desktop application or display
             |
             | user consent and target selection
             v
the owner's signed app
             |
             | authenticated, outbound local WebSocket
             v
Jangolova Cymonkey backend
             |
             v
agent-facing: hello / capabilities / describe / act / events
```

The app or helper connects to a one-time control endpoint supplied by Jangolova. It
does not accept a listening port, embedded credentials, arbitrary script
source, raw OS API messages, or a request to start/stop a process. Jangolova
does not own the selected application, display server, user session, or
operating-system consent.

## Semantic capabilities

Application runtimes may advertise only the operations they can safely map:

- `window.list`, `window.describe`, and `window.activate` for owner-selected
  top-level windows;
- `ui.query`, `ui.action.invoke`, and `ui.attribute.set` for a bounded,
  attachment-scoped accessibility/UI Automation subtree;
- `app.command.list`, `app.command.describe`, and `app.command.invoke` when
  the owner has registered typed application commands.

Cooperative viewer runtimes may advertise only after the selected display or
window and native permissions are available:

- `display.describe` and `display.capture`;
- `pointer.move`, `pointer.click`, `pointer.drag`, and `pointer.scroll`;
- `keyboard.type` and `keyboard.press`.

The helper scopes every action to a surface ID returned by `describe`. Pointer
actions are constrained to the surface's logical bounds and any stricter
owner policy. Keyboard text is length-limited and can be redacted in events.
An unavailable screen-recording, accessibility, or Windows secure-desktop
permission removes the affected capability rather than creating a privileged
fallback.

## macOS mapping

### Cooperative app

An app's owner can connect it to the cooperative protocol and report only what it
maps: typed application commands, scoped Accessibility, or capture and input for
its own windows, all through Ext's macOS SDK. Cymonkey ships no such app. The
[host-app skill](../.agents/skills/host-app/SKILL.md) lists the protocol and the
checks the app owes its user.

### Already-running window through Ext

Select `macos-ext-window` to attach to one approved, already-running window
through the installed and trusted Ext `window_darwin` package. The target
app runs normally without a Cymonkey helper or runtime protocol. Cymonkey
checks the approved application and exact viewer surface, then opens a new
Ext guest for that attachment. Disconnect releases the guest and leaves the
target app running. See the
[selected-window configuration](../src/board/display/README.md#ext-selected-window-viewer).

Window capture requires Screen Recording consent. Click, drag, and scroll use
capture pixels and require exact-window focus and the relevant macOS grants.
Its scoped Accessibility operations stay within the same selected window.
To replace text, use `ui.attribute.set` on a control with a writable
`AXValue` that the caller's policy permits. Standalone `pointer.move` and raw
`keyboard.type` and `keyboard.press` are unsupported because macOS can
route those events to another window. The
[two-window acceptance test](../tests/macos-window/README.md)
also checks that a scoped write requires single-use owner approval and records
the approval and action events through Cymonkey's HTTP API.

## Windows mapping

### Cooperative app

An app's owner can connect it to the cooperative protocol, as on macOS. Cymonkey
ships no such app.

### Already-running window through Ext

Select `windows-ext-window` to attach to one approved, already-running window
through the installed and trusted Ext `system.surface.windows` package, 1.3.0 or
later. Run Cymonkey as the signed-in user in the desktop session that shows the
window: a Windows service can't reach it. Cymonkey checks the executable's name and
the exact viewer surface, then opens a new Ext guest for that attachment. See the
[selected-window configuration](../src/board/display/README.md#windows).

The attachment captures the window, and moves, clicks, drags, scrolls, types and
presses keys in it. Ext sends the input to the selected window or its own controls,
never to whichever window has the focus. That sets its limits:

- The window must be in front. `window.activate` asks Windows for that. Windows can
  refuse, and then the person has to choose the window.
- Keys with modifiers, such as Ctrl+S, are refused.
- The cursor and the state of the keys don't change, so a program that reads those
  doesn't see the input.
- A window that moves or changes size ends the attachment. List the windows again
  and approve the new surface.
- Windows of elevated programs, the secure desktop and protected content are refused.
  Nothing falls back to a wider scope.
- The `ui.*` operations aren't available.

## Relationship to remote viewers

VNC, WebRTC, RDP, and VM display relays are external *viewer transports*.
They remain caller-owned and are attached through `display-interaction` only
when it has a real transport implementation. The old in-memory reference
transport is a test fixture, not a usable production viewer. The macOS and
Windows window drivers are local viewer runtimes; neither pretends to be VNC or
WebRTC.

## Conformance requirements

Every platform helper must have a fixture that proves:

1. protocol/version and capability metadata are valid;
2. missing consent removes the relevant capability;
3. actions outside an owner-selected surface are denied;
4. stale window/UI element references are rejected;
5. sensitive input is redacted from events; and
6. disconnecting the attachment does not close the target application or
   alter its windows.
