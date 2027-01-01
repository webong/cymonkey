# Ext helper extraction

Cymonkey has no SDK of its own (decided 2027-01-01). Operating-system and browser work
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
| `res/browser-helper` cookies, site blocking, video motion, Firefox Reader View, userscript calls and sandbox storage | Ext's `ext-web` 0.2.0, without Cymonkey's approval and formats |
| `res/browser-helper` storage, scripts, network rules, tab messages, page bridge and fullscreen | What `ext-web` already had |
| `res/browser-helper` approvals, policy, package mounting, userscript review, control connection, and the Dark Reader and Chrome Reader View drivers | The extension's own code, with the host-app skill's [browser extension guide](../.agents/skills/host-app/references/browser-extensions.md) |
| `res/browser-helper` page queries and overlays, and the Xallet bridge | None |
| The browser viewer of `res/browser-helper` | Sample code in [`etc/device-hosts`](../etc/device-hosts/README.md#browser-viewer) |
| The device transports of `res/ios-helper` and `res/android-helper` | Sample code in [`etc/device-hosts`](../etc/device-hosts/README.md) |

Board's `helper` and pointer `source` settings are gone with them: use `package`,
endpoint IDs and `display`.

## Remaining

`res/windows-helper` and `src/windowshelper` go the same way once Board can drive a
selected window through Ext's `system.surface.windows` package.

| Cymonkey source | Ext destination or existing equivalent | Cymonkey code to retain | State |
| --- | --- | --- | --- |
| `res/windows-helper/Media`, `res/windows-helper/Surface`, and `src/windowshelper` | `Ext.Audio.Windows` and `Ext.System.Windows` | Cymonkey window discovery/selection, policy, five-method dispatch, and target-scoped receipts | The Go viewer delegates selected-window capture/input to ext surface 0.2.0 via the existing media executable. The in-process adapter supports embedding. Board display-wide pointer is separate. Live Cymonkey Windows validation remains. |
| `res/windows-helper/WebView2` | `res/web/windows` (`Ext.Web.Windows`) | Approved-action mapping and host-selected profile scope | Wrapper now consumes `Ext.Web.Windows` and retains origin and approval policy; Windows execution tests still required. |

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
2. Done: browser mechanisms are `ext-web`'s, with no Cymonkey copy.
3. For each replacement, run the ext unit/conformance tests and the existing
   Cymonkey helper tests, followed by a real-platform smoke test. Preserve
   denial, stale-target, revision, and lifecycle behavior—not just happy paths.
4. Remove an old source file or package only when no Cymonkey or downstream
   import still depends on its implementation. Update build and package docs
   in the same change.

The published ext SDKs and their versions must be selected deliberately
by the embedding application; a Go module cache path is not a distributable
Swift, Java, or .NET dependency.
