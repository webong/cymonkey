# Cymonkey macOS Helper

This package provides the caller-owned native binding for Cymonkey's `viewer`
domain with runtime `macos-app`, plus Swift APIs for a macOS browser host. A
native host builds, signs, configures, and launches the executable. Jangolova
never launches or terminates it.

The helper connects outward to an authenticated WebSocket control endpoint and
implements the same five `cymonkey/v1alpha1` operations used by other
Cymonkey domains: `hello`, `capabilities`, `describe`, `act`, and `events`.

It exposes only:

- application commands explicitly mapped to four-character Apple Event class
  and event identifiers in the owner configuration;
- bounded Accessibility queries for configured application bundle IDs;
- actions reported by the selected Accessibility element;
- attributes that Accessibility reports as settable and that policy allows.
- optional, allowlisted window viewer surfaces with Screen Recording-gated PNG
  capture and Accessibility-gated, policy-bounded pointer or keyboard input.

It does not accept AppleScript source, raw Apple Event descriptors, arbitrary
bundle identifiers, process launch requests, raw display-server handles, or
system-wide Accessibility tree dumps.

## Swift library APIs

Import `CymonkeyMacOSRuntime` to use the native runtime, the managed control
connection, and the userscript catalog from a caller-owned macOS app.
`ManagedRuntimeController` starts and stops the authenticated control
connection from a `ManagedRuntimeConfiguration`. `HelperMode` selects an
external or managed connection based on the host's available runtime.
`UserscriptCatalog` stores source-free `UserscriptSummary` records in standard
or app-group `UserDefaults`; the host supplies its own UI and lifecycle.

The separate `cymonkey-device-audio` executable consumes the pinned ext macOS
Swift package for display observation, ScreenCaptureKit/microphone capture,
and bounded PCM playback. Cymonkey retains the process protocol, source
selection, and session grants. `describe` reports ext's opaque display IDs;
configure a reported ID as the Board system-audio source rather than a raw
Core Graphics display number. The ext revision is pinned in `Package.resolved`.
The native runtime's clipboard binding also delegates to `ExtClipboard` while
retaining Cymonkey's 2 MiB ceiling, per-request byte limit, and grant checks.
Configured Apple Event commands delegate typed native send/receive to
`ExtSystem.SystemAppleEvent`; Cymonkey still validates command names, target
bundle IDs, parameter mappings, and supplied input before dispatch. The ext
sender waits for a reply without granting the event interactive UI access.

## App-owned WKWebView scripts

Import the separate `MacOSWebViewScripts` product in an app that owns a
`WKWebView`. Create the view with a controller exclusive to it, attach the
installer, then register approved source before starting navigation:

```swift
import MacOSWebViewScripts
import WebKit

let configuration = WKWebViewConfiguration()
let webView = WKWebView(frame: .zero, configuration: configuration)
let installer = MacOSWebViewScriptInstaller(
    webView: webView,
    exclusiveScriptController: configuration.userContentController)
try installer.installApprovedScript(
    id: "reading-tools", source: reviewedSource,
    allowedOrigins: [URL(string: "https://example.com")!],
    timing: .documentStart)
```

The installer uses ext's `AttachedWebView` profiled userscript registration at
`.documentStart` or `.documentEnd` and checks the page's exact HTTPS origin
before executing. It defaults to the main frame. The host reviews source,
timing and frame scope. A shared or mismatched controller is refused because
WebKit cannot detect all controller sharing. `removeApprovedScript(id:)`
removes this attachment's future registration while preserving host scripts;
code already executed in a document cannot be recalled. The installer never
owns or destroys the host's view. This is a library for an app-owned web view;
the macOS viewer executable does not inject into arbitrary apps or Safari.

## Native browser cookies

Reading Safari, Chromium and Firefox cookie stores is done by ext's browser
adapters through `cymy cookies`, not by this package. The earlier
`MacOSBrowserCookies` product and its SweetCookieKit snapshot are removed.

## Build and test

```sh
swift build --package-path res/macos-helper
swift test --package-path res/macos-helper
```

The resulting command-line executable is intentionally unsigned in repository
builds. The target owner signs or embeds it using its own Apple Developer
identity and provisioning profile. The example entitlements file shows the
Automation shape for an intentionally supported scripting target. An
Accessibility-enabled helper normally runs outside App Sandbox and relies on
the normal user-granted Accessibility TCC permission; a sandboxed,
Apple-Events-only distribution needs its own network-client and scripting
entitlements. The owner must choose and test the distribution model rather than
copying a universal entitlement set that macOS does not provide.

An owner with an installed signing identity can produce a hardened-runtime
release binary with:

```sh
CODESIGN_IDENTITY="Developer ID Application: Example Corp (TEAMID)" \
  res/macos-helper/scripts/build-and-sign.sh /owner/output/cymonkey-macos-helper
```

Set `CYMONKEY_ENTITLEMENTS` only when the chosen distribution model requires a
reviewed entitlement file. The script rejects ad-hoc signing and verifies the
result. Jangolova never selects the identity or performs this step at runtime.

To run the live viewer gate on an unlocked Retina Mac, grant the signed
helper Screen Recording and Accessibility as usual, then run:

```sh
sh res/macos-helper/scripts/run-viewer-smoke.sh /owner/output/cymonkey-macos-helper
```

The runner opens and focuses its own two disposable windows via normal app
launch. It verifies the actual marker click from the captured Retina image
(not just a dispatch receipt), rejects input after the other window takes
focus, and rejects an old capture after its window moves. It closes its
fixture on completion; no existing app is used as a test target.

Run the signed Accessibility gate with the same helper:

```sh
sh res/macos-helper/scripts/run-viewer-smoke.sh --accessibility /owner/output/cymonkey-macos-helper
```

The Accessibility fixture uses two overlapping windows and verifies exact
window selection, observations and actions after focus changes, denied
cross-target requests, attribute write and readback, and rejection of an
old element handle after replacement at the same position.

## Ext adapter parity test

To exercise the opt-in `macos-ext-window` driver through Cymonkey, run the
signed two-window fixture with a reviewed `window_darwin` archive. For
release parity, first run `python3 scripts/acceptance.py --require-developer-id`
from Tip's `window_darwin` directory with the exact public archive and its
SHA-256 from the published index. Use the same archive and digest below. For
a local preview, use the ad hoc signed archive and its reviewed digest.

Run one fixture at a time in a logged-in, foreground macOS session. Leave the
keyboard and pointer idle while the fixture controls focus. The host needs
Screen Recording, Accessibility, and event-post access. Use an Ext executable
and native plugin library that match the test architecture. Set `EXT` if the
matching executable is outside `PATH` and `EXT_PLUGIN_LIBRARY` when running
from source. For amd64 on Apple silicon, run with Rosetta, set
`GOARCH=amd64 CGO_ENABLED=0`, and use an amd64 Ext executable with an amd64
or universal plugin library.

Set `REVIEWED_SHA256` to the reviewed digest. The script installs the
package in a temporary Ext home and starts the installed Cymonkey display
engine through its HTTP API.

```sh
sh res/macos-helper/scripts/run-viewer-smoke.sh --ext-window \
  /absolute/path/to/window_darwin-1.0.0-darwin-arm64.zip "$REVIEWED_SHA256"
```

The test uses Cymonkey's viewer and Accessibility calls. It verifies Retina
capture-to-pointer alignment, focus and window isolation, stale handles,
trust revocation on an open attachment, and that both windows survive
disconnect. A scoped Accessibility write requires single-use owner approval,
and the test checks the approval and action audit events. It also checks that
requests for raw keyboard input and standalone pointer movement produce no
native events. Set `CYMONKEY_FIXTURE_SIGN_IDENTITY` to use a local signing
identity for the fixture.

## Configuration

Start from `helper-config.example.json`. Configuration contains allowlists and
semantic-to-native mappings, never credentials. The launcher provides:

- `CYMONKEY_CONTROL_URL`: an absolute `ws://` loopback or `wss://`
  control endpoint;
- `CYMONKEY_CONTROL_TOKEN`: a short-lived bearer token;
- `CYMONKEY_PROTOCOL`: exactly `cymonkey/v1alpha1`;
- `CYMONKEY_CONFIG`: an absolute path to the helper configuration.

Non-loopback plaintext WebSocket endpoints and credentials embedded in URLs
are rejected. Disconnecting the socket ends the helper without quitting any
target application.

Accessibility consent is checked with the macOS Accessibility API. The helper
can request the normal system prompt only when `promptForAccessibilityConsent`
is enabled. Apple Events are sent only for configured commands; macOS remains
responsible for Automation consent.

When the optional `viewer` configuration is enabled, ext discovers windows,
captures selected-window PNGs, and executes window-local input. Cymonkey
filters by configured bundle IDs, requires a current capture receipt for
input, and keeps approvals and dispatch. Discover the opaque viewer surface
ID with `describe` and use that ID in `allowedViewerSurfaces`; a numeric
Core Graphics window ID or an Accessibility window selector is not a viewer
target. Reselect the surface when replacing grants made with the old IDs.

Capture requires macOS 14+ and Screen Recording consent. Input additionally
requires Accessibility consent and the selected window to be focused.
Clicks and drags also require its app to be frontmost. The helper does not
activate other windows or fall back to display-wide input.

The `ui.*` capabilities use Ext macOS 0.4.0 for scoped Accessibility.
Cymonkey checks the allowlisted app, optionally translates a decimal Core
Graphics window ID from `selector.windowId`, and passes the exact target to
Ext. Each result ID refers to a retained Ext observation and element handle.
Ext revalidates both before action, write, or readback. If macOS cannot
resolve an exact window through its Accessibility API, the scoped request
reports unavailable. Cymonkey owns consent policy, receipt expiry, writable
attribute allowlists, and audit events.
