# Viewer runtimes

Cymonkey's `viewer` domain covers application and display runtimes that share
a five-operation contract. On macOS, the caller can attach through the
cooperative helper or explicitly select the Ext driver for an already-running
window.

| Runtime | Purpose | Native drivers |
| --- | --- | --- |
| `macos-app` / `windows-app` | Understand and operate an explicitly allowlisted application. | macOS Apple Events and Accessibility; Windows UI Automation and Win32 window APIs. |
| `macos-viewer` / `windows-viewer` | Observe pixels and inject bounded pointer or keyboard input into an explicitly selected display or window. | macOS ScreenCaptureKit/Core Graphics and Accessibility; Windows Graphics Capture/GDI and `SendInput`. |

Both are **viewer** runtimes. `render` remains the domain for a document,
scene, canvas, camera, or other visual composition that a cooperative runtime
explicitly exposes. A screenshot is an observation of a caller-owned computer display; it
does not turn an arbitrary desktop application into a render runtime.

## Attachment model

The default macOS driver, `macos-cooperative`, and the Windows helper use a
cooperative attachment.

```text
caller-owned desktop application or display
             |
             | user consent and target selection
             v
signed native helper (macOS or Windows)
             |
             | authenticated, outbound local WebSocket
             v
Jangolova Cymonkey backend
             |
             v
agent-facing: hello / capabilities / describe / act / events
```

The helper connects to a one-time control endpoint supplied by Jangolova. It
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

### Cooperative helper

`res/macos-helper` is the reference application helper. It maps allowlisted
Apple Event commands and uses Ext for bounded, target-scoped Accessibility
observations and live element actions.
For `macos-viewer`, it uses ext for window discovery, selected-window PNG
capture, and window-local input. Cymonkey still owns allowlists, approvals,
capture receipts, and dispatch. Viewer IDs are opaque; select one returned
by `describe` instead of constructing one from a process or window number.
They are not Accessibility window selectors.

Capture requires macOS 14 or newer and Screen Recording consent. Input
additionally needs Accessibility consent and a current capture receipt for
the exact window. The helper does not focus the window on the caller's
behalf. App/Accessibility operations retain their own consent, independent
of viewer capture.

The same package provides a Swift userscript catalog and managed-runtime
controller for a caller-owned macOS host. The host retains ownership of the
application it augments.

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
[signed two-window parity test](../res/macos-helper/README.md#ext-adapter-parity-test)
also checks that a scoped write requires single-use owner approval and records
the approval and action events through Cymonkey's HTTP API.

## Windows mapping

`res/windows-helper` holds the reference Windows helper's .NET parts and its documentation; the Go helper itself is `src/windowshelper`. It is a
per-user desktop application/helper, not a service: Windows services cannot
reliably or safely interact with the user's interactive desktop. It maps:

- allowlisted top-level-window discovery and activation through Win32;
- bounded UI Automation queries/actions when a future owner-installed UIA
  mapper is enabled; the reference helper deliberately does not claim `ui.*`
  merely because a process has Win32 child windows;
- bounded capture of the explicitly selected window through ext; and
- window-local pointer and keyboard operations through ext, which rejects
  stale geometry, changes in focus, and unsafe pointer targets.

Cymonkey owns the allowlist, capability decisions, and events. The Go viewer
uses the selected-window mode of the co-installed media executable, never its
separate Board display-wide pointer mode.

It must reject secure desktop surfaces (for example UAC credential prompts),
session-zero targets, protected-content capture failures, cross-integrity
targets that Windows refuses to automate, and arbitrary `SendMessage`,
PowerShell, command-shell, process-launch, or raw UI Automation passthrough.

The Windows helper's outbound control channel follows the same launch material
as macOS:

- `CYMONKEY_CONTROL_URL`
- `CYMONKEY_CONTROL_TOKEN`
- `CYMONKEY_PROTOCOL=cymonkey/v1alpha1`
- `CYMONKEY_CONFIG`

Plaintext `ws://` is accepted only for loopback. A production distributed
helper is signed by its owner; unsigned builds are for local development only.

## Relationship to remote viewers

VNC, WebRTC, RDP, and VM display relays are external *viewer transports*.
They remain caller-owned and are attached through `display-interaction` only
when it has a real transport implementation. The old in-memory reference
transport is a test fixture, not a usable production viewer. Native macOS and
Windows helpers are local viewer runtimes; neither pretends to be VNC or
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
