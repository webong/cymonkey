# Ext helper extraction

This is the implementation map for removing generic platform mechanics from
Cymonkey's five `res/*-helper` packages. Cymonkey remains the operator: it
selects caller-owned targets, enforces grants and approvals, maps semantic
capabilities, and coordinates execution. Ext owns reusable web and operating-
system mechanisms. An ext primitive must not acquire Cymonkey's protocol,
policy decisions, credentials, or target lifecycle as part of extraction.

## Current overlap

The inventory below distinguishes an ext implementation from an ext-shaped
gap. Delete a duplicated native implementation only after the replacement is
linked and its contract/build checks pass. A cross-build does not count as
live platform acceptance; report that gap before claiming full support.

| Cymonkey source | Ext destination or existing equivalent | Cymonkey code to retain | State |
| --- | --- | --- | --- |
| `res/macos-helper/Sources/CymonkeyMacOSRuntime/{Accessibility,AppleEvents,Viewer,Clipboard,DeviceMedia,DevicePlayback}.swift` | Ext Swift surface, clipboard, and audio products | Semantic app/window capability mapping, configured allowlists, consent decisions, result receipts, and control connection | Audio, clipboard, Apple Events, selected-window viewer operations, and scoped Accessibility use the pinned Ext macOS 0.4.0 SDK. |
| `res/macos-helper/Sources/MacOSWebViewScripts` | `ExtWebKit.AttachedWebView` and profiled userscripts | Approval and Cymonkey surface registration | The installer consumes the released macOS Swift package for host-owned future-document registration; host scripts survive replacement and removal. |
| `res/windows-helper/Media`, `res/windows-helper/Surface`, and `src/windowshelper` | `Ext.Audio.Windows` and `Ext.System.Windows` | Cymonkey window discovery/selection, policy, five-method dispatch, and target-scoped receipts | The Go viewer delegates selected-window capture/input to ext surface 0.2.0 via the existing media executable. The in-process adapter supports embedding. Board display-wide pointer is separate. Live Cymonkey Windows validation remains. |
| `res/windows-helper/WebView2` | `res/web/windows` (`Ext.Web.Windows`) | Approved-action mapping and host-selected profile scope | Wrapper now consumes `Ext.Web.Windows` and retains origin and approval policy; Windows execution tests still required. |
| `res/ios-helper` WebView/scripts/cookies and device capture/playback | `ExtWebKit.AttachedWebView` and ext iOS audio/system | Cymonkey `hello/capabilities/describe/act/events`, surface IDs, approval callback, and transport | Current-page script execution and selected-store cookie reads consume ext iOS 0.4.0; future-document registration and broadcast-extension integration remain. |
| `res/android-helper` WebView/userscripts and device capture/playback | `AttachedWebView` and ext Android media | Cymonkey runtime protocol, approved-action routing, surface IDs, and transport | Current-page execution, cookie access, projection and playback consume the checksum-pinned ext Android 0.3.0 AAR. Cymonkey's deferred all-frame document-end/idle path remains separate because ext advertises only native document-start profiles. The embedding app supplies the AAR at runtime. |
| `res/browser-helper/src/{extension-manager,userscripts,runtime,tabs}.ts` | Existing `pkg/ext-web/{native,userscripts,workspace}` APIs | Cymonkey augmentation ownership, approval, target selection, and audit | Generic extension management and userscript manager exports removed; tab messaging, scoped storage, script registration, and network-rule ownership consume ext-web. |
| `res/browser-helper/src/{page-bridge,sandbox-channel,sandbox-storage}.ts` | Existing `pkg/ext-web/bridge` plus any generic storage shim that proves reusable | Cymonkey page-global vocabulary and page-safe action filtering | Page messaging and sandbox MessagePort handshake delegate to ext-web's bounded bridge. Cymonkey retains page-safe action filtering and augmentation/package context validation. Ephemeral storage remains to review. |
| `res/browser-helper/src/{dom-page,media-broker,cookies}.ts` | Ext web/system APIs only where a genuinely equivalent primitive exists | Cymonkey semantic DOM actions and scoped permission/approval flow | Review individually; do not move product behavior on directory-name similarity |

`res/browser-helper/src/{approvals,augmentations,augmentation-runtime-host,control-gate,engine-router,policy}.ts`
are Cymonkey execution/coordination until an individual function proves
product-neutral. `outbound-control.ts` carries Cymonkey's authenticated control
protocol; `xallet-spook.ts` is an optional product integration, not a generic
ext browser primitive.

## Remaining adapter prerequisites

- Android: ext's attached-view API now owns current-page evaluation and cookie
  access. Cymonkey's existing all-frame document-end/idle implementation
  defers execution from the native document-start hook; it cannot be described
  as ext's document-end/idle profile. A profile-level cutover needs the exact
  approved timing semantics and an Android host test.
- iOS/macOS WebKit: macOS future-document scripts now use ext's attached-view
  profile API with an exclusive content controller. iOS still applies scripts
  on navigation completion; mapping its registration lifetime to ext's
  future-document API requires an explicit exclusive-controller host contract.
- macOS viewer: Cymonkey now uses opaque ext window IDs and async capture.
  Keep the signed two-window smoke test as the acceptance gate: check
  Retina pixel-to-point alignment (including framing), focus changes, and
  that a capture from a moved window cannot drive input. No display-wide
  input fallback.
- macOS Accessibility: Ext scopes traversal to the selected process
  generation and optional exact window. Cymonkey receives bounded results
  with completeness, typed values, supported actions, and writable
  attributes. The signed Accessibility test covers window identity, changes
  in focus, cross-target denial, and rejection of replaced element handles.
- Windows pointer/capture: validate the co-installed Go viewer and media
  executable on an interactive Windows desktop. The display-wide pointer
  process retains its own scope, not a fallback for selected-window input.

## Ext Go dependency cutover

The `res/` paths below are upstream ext module paths, not Cymonkey's own
`res/*-helper` directories. The selected-window viewer adds none of them.

| Retired module | Replacement | Cymonkey consumers |
| --- | --- | --- |
| `ext/res/int` and companion `ext/pkg/ext-go/inference` | None | Cymonkey owns its types and clients, generated from ext's contracts: `src/console/inference`, `src/console/realtime/realtimewire` and `pkg/content-onnx/tensor`. |
| `ext/res/system` | None: Cymonkey's own code | Board clipboard (`src/board/clipboard`) and storage snapshots (`src/board/devices/volumeimage`), and the Console's captured frame. The clipboard's limits are tested against ext's fixtures. |
| `ext/res/web/host` | None: Cymonkey's own code | Bookmarklets (`src/internal/bookmarklet`), reviewed userscripts (`src/internal/userscript`) and the browser management and cookie wire (`src/internal/browsermanage/browserwire`), all tested against ext's fixtures. |

The plugin contract uses engine 0.9.0; the package store and plugin processes
use the native C engine through cengine 0.6.0. No Go package
of ext's products (ctx, ctn, cto) is imported, and none remains under the
retired paths; `src/internal/boundary` checks both. Package trust, capability approvals, and
coordination remain in the caller. See [native installation and package
rebuild steps](cymonkey-plugins.md#installing-the-packages).

## Migration order

1. Replace exact native duplicates first: Windows media, Windows WebView2,
   then the macOS and mobile capture/WebView primitives. Do not introduce a
   second native backend while migrating.
2. Consume ext's existing `pkg/ext-web` JavaScript package for browser-native
   management, workspace, userscript, tab-messaging, and bridge mechanisms.
   Remove generic Cymonkey implementations only after the ext release is a
   pinned, installable dependency and parity tests pass. No fallback copy or
   compatibility layer should remain.
3. For each replacement, run the ext unit/conformance tests and the existing
   Cymonkey helper tests, followed by a real-platform smoke test. Preserve
   denial, stale-target, revision, and lifecycle behavior—not just happy paths.
4. Remove an old source file or package only when no Cymonkey or downstream
   import still depends on its implementation. Update build and package docs
   in the same change.

The owner confirmed there are no old browser registrations. The workspace
cutover therefore uses ext-web's namespaces and IDs directly: no legacy-key
reads, `cm-*` script-ID fallback, or migration layer. Cymonkey delegates batched
script registration and `excludeMatches` to ext-web v0.1.1. The network adapter now needs
`getDynamicRules` as well as `updateDynamicRules` for rollback on a failed
ownership save. Its ext-web ownership store is shared across adapter instances.

The published ext platform SDKs and their versions must be selected deliberately
by the embedding application; a Go module cache path is not a distributable
Swift, Java, or .NET dependency.
