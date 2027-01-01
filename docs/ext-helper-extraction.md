# Ext helper extraction

Cymonkey has no platform SDK of its own (decided 2027-01-01). Operating-system work
belongs to Ext, as an SDK an app links or a package the operator installs. What does
not belong in Ext is the host app's to write, and Cymonkey offers the
[host-app skill](../.agents/skills/host-app/SKILL.md) for it. An Ext primitive must
not acquire Cymonkey's protocol, policy decisions, credentials, or target lifecycle.

## Removed

| Removed | Replacement |
| --- | --- |
| `res/macos-helper` viewer and Accessibility | Installed Ext package `window_darwin`, through the `macos-ext-window` driver |
| `res/macos-helper` sound and pointer programs | Installed Ext packages `system.audio.macos` and `system.pointer.macos`, set by `package` in Board's configuration |
| `res/macos-helper` Apple Events | None in Cymonkey; an app can use Ext's `SystemAppleEvent` |
| `res/macos-helper` web view scripts and userscript catalog, `res/ios-helper`, `res/android-helper` | Ext's SDKs in the host app, with the host-app skill |
| The device transports of `res/ios-helper` and `res/android-helper` | Sample code in [`etc/device-hosts`](../etc/device-hosts/README.md) |

Board's `helper` and pointer `source` settings are gone with them: use `package`,
endpoint IDs and `display`.

## Remaining

`res/windows-helper` and `src/windowshelper` go the same way once Board can drive a
selected window through Ext's `system.surface.windows` package. `res/browser-helper`
is a JavaScript library and is not part of this change.

| Cymonkey source | Ext destination or existing equivalent | Cymonkey code to retain | State |
| --- | --- | --- | --- |
| `res/windows-helper/Media`, `res/windows-helper/Surface`, and `src/windowshelper` | `Ext.Audio.Windows` and `Ext.System.Windows` | Cymonkey window discovery/selection, policy, five-method dispatch, and target-scoped receipts | The Go viewer delegates selected-window capture/input to ext surface 0.2.0 via the existing media executable. The in-process adapter supports embedding. Board display-wide pointer is separate. Live Cymonkey Windows validation remains. |
| `res/windows-helper/WebView2` | `res/web/windows` (`Ext.Web.Windows`) | Approved-action mapping and host-selected profile scope | Wrapper now consumes `Ext.Web.Windows` and retains origin and approval policy; Windows execution tests still required. |
| `res/browser-helper/src/{extension-manager,userscripts,runtime,tabs}.ts` | Existing `pkg/ext-web/{native,userscripts,workspace}` APIs | Cymonkey augmentation ownership, approval, target selection, and audit | Generic extension management and userscript manager exports removed; tab messaging, scoped storage, script registration, and network-rule ownership consume ext-web. |
| `res/browser-helper/src/{page-bridge,sandbox-channel,sandbox-storage}.ts` | Existing `pkg/ext-web/bridge` plus any generic storage shim that proves reusable | Cymonkey page-global vocabulary and page-safe action filtering | Page messaging and sandbox MessagePort handshake delegate to ext-web's bounded bridge. Cymonkey retains page-safe action filtering and augmentation/package context validation. Ephemeral storage remains to review. |
| `res/browser-helper/src/{dom-page,media-broker,cookies}.ts` | Ext web/system APIs only where a genuinely equivalent primitive exists | Cymonkey semantic DOM actions and scoped permission/approval flow | Review individually; do not move product behavior on directory-name similarity |

`res/browser-helper/src/{approvals,augmentations,augmentation-runtime-host,control-gate,engine-router,policy}.ts`
are Cymonkey execution/coordination until an individual function proves
product-neutral. `outbound-control.ts` carries Cymonkey's authenticated control
protocol; `xallet-spook.ts` is an optional product integration, not a generic
ext browser primitive.

## Remaining adapter prerequisites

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
