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
| `src/windowshelper`, `res/windows-helper/Surface` and the window part of `res/windows-helper/Media` | Installed Ext package `system.surface.windows`, through the `windows-ext-window` driver |
| `res/windows-helper/Media` sound and pointer programs | Installed Ext packages `system.audio.windows` and `system.pointer.windows`, set by `package` in Board's configuration |
| `res/windows-helper/WebView2` | Ext's `Ext.Web.Windows` in the host app, with the host-app skill's [web view guide](../.agents/skills/host-app/references/web-views.md) |
| The Windows helper's window titles | `include_titles` in Ext's window discovery, from `system.surface.windows` 1.3.0. `window_darwin` 1.0.0 has no titles yet |
| The Windows helper's `blockedKeys` and `maxTextLength` settings, and one connection for every window of several programs | None: each attachment has one window |
| The browser viewer of `res/browser-helper` | Sample code in [`etc/device-hosts`](../etc/device-hosts/README.md#browser-viewer) |
| The device transports of `res/ios-helper` and `res/android-helper` | Sample code in [`etc/device-hosts`](../etc/device-hosts/README.md) |

Board's `helper` and pointer `source` settings are gone with them: use `package`,
endpoint IDs and `display`.

## Still to check

No Cymonkey test has driven a real Windows window yet. Ext's own tests run its
package against real windows. On a Windows desktop, attach to one window of an
allowed program, capture it, type in it, move it and confirm that the attachment is
stale.

## Ext Go dependency cutover

The `res/` paths below are upstream ext module paths.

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

The published ext SDKs and their versions must be selected deliberately
by the embedding application; a Go module cache path is not a distributable
Swift, Java, or .NET dependency.
