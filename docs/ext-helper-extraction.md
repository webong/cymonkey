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
| `res/macos-helper/Sources/CymonkeyMacOSRuntime/{Accessibility,AppleEvents,Viewer,Clipboard,DeviceMedia,DevicePlayback}.swift` | Ext Swift surface, clipboard, and audio products | Semantic app/window capability mapping, configured allowlists, consent decisions, result receipts, and control connection | Audio, clipboard, Apple Event sending, and selected-window viewer discovery/capture/input use pinned ext Swift products. The viewer passed signed two-window acceptance with ext macOS 0.3.0; scoped Accessibility remains in Cymonkey. |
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
- macOS Accessibility: ext 0.3.0's observer follows the focused app. Do not
  read its tree and filter the result afterward: focus can change before
  observation, exposing an app that the caller never approved. The cutover
  needs an observer that accepts the selected PID and process generation,
  optionally an exact ext window, and validates that scope before traversal.
  Mutations and readback must resolve the original live element under that
  scope, not a replacement at the same tree path. The adapter also needs
  bounded traversal/completeness, supported actions, settable attributes,
  and the typed fields used by Cymonkey's observations. Until those exist,
  keep the current target-scoped Accessibility provider.
- Windows pointer/capture: validate the co-installed Go viewer and media
  executable on an interactive Windows desktop. The display-wide pointer
  process retains its own scope, not a fallback for selected-window input.

## Ext Go dependency cutover

The `res/` paths below are upstream ext module paths, not Cymonkey's own
`res/*-helper` directories. The selected-window viewer adds none of them.

| Retired module | Replacement | Cymonkey consumers |
| --- | --- | --- |
| `ext/res/int` and companion `ext/pkg/ext-go/inference` | [`ext/src/ctn` 0.1.0](https://github.com/webong/ext/tree/src/ctn/v0.1.0/src/ctn) | Console inference, realtime, and the CTN model guest client. |
| `ext/res/system` | [`ext/src/ctx/system`](https://github.com/webong/ext/tree/e15cb444b9ef7e1d142ae9333bb558f64aa1973a/src/ctx/system) | Board clipboard/storage and Console media. |
| `ext/res/web/host` | [`ext/src/ctx/web`](https://github.com/webong/ext/tree/e15cb444b9ef7e1d142ae9333bb558f64aa1973a/src/ctx/web) | Browser artifacts, management contracts, and reviewed userscript replay. |

The plugin contract and store use engine 0.7.0; plugin processes use the
native C engine through cengine 0.2.0. CTX is pinned to an upstream commit
because it does not yet have a module tag. No Go imports or selected modules
remain under the retired paths. Package trust, capability approvals, and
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
