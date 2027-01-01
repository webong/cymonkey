# Scripts and cookies in the app's web view

The app owns the web view, its settings and its navigation. Ext attaches to it.

| Platform | Type | Scripts for future pages | Current page |
| --- | --- | --- | --- |
| macOS, iOS | `ExtWebKit.AttachedWebView` | `replaceProfiledUserscripts(_:)` | `inject(_:)` |
| Android | `io.github.webong.ext.web.android.AttachedWebView` | `replaceProfiledUserscripts(records)` | `inject(source, callback)` |
| Windows | `Webong.Ext.Web.Windows.WebView2Workspace` | `InstallDocumentScriptAsync(id, source)` | `ExecuteDocumentScriptNowAsync(id)` |

Call them on the UI thread, and close the attachment when the view goes away.

- **Apple:** pass the view's own `WKUserContentController` as
  `exclusiveScriptController`, and only if no other view shares it. WebKit applies
  a script to every view on the same controller. Without it, future-page scripts
  are refused.
- **Apple and Android:** call `invalidateNavigation()` when a navigation starts,
  so a result for the old page is rejected.
- **Android:** future-page scripts need `androidx.webkit` in the app and a WebView
  with `DOCUMENT_START_SCRIPT`. Ask `supportsDocumentStartScripts()` first. There
  is no late fallback.
- **Windows:** the workspace does not read `@match` and runs the source on every
  page. Wrap the reviewed source in a check of `location.origin` against the exact
  approved HTTPS origins, each written as a JSON string.

Query what the view supports (`scriptCapabilities`, `userscriptProfiles`) and tell
the user when a script needs more. Do not run it at a different time instead.

## Approval

Keep each script with its source, its SHA-256, the exact HTTPS sites it may run on
and whether it is enabled. Ask again when the source or the sites change. Accept
only scripts that declare `@grant none`; refuse ones that need `GM_*`, `@require`
or `@resource`. Replacing the scripts changes later pages, not the one on screen.

## Browser extensions in WebView2

Create the environment with `AreBrowserExtensionsEnabled = true`. `WebView2Workspace`
then lists, installs, enables, disables and removes unpacked extensions in the view's
profile. Ask the user before each change, and name the extension and the profile. Keep
the unpacked folder: WebView2 reads it from there. The extension stays in that profile
until it is removed.

## Cookies

Apple's `cookies(for:)` and Android's `cookieHeader(site)` read one site from the
attached view's store. Read only for a site the user approved, at the moment it is
needed. Android views share the app's default store unless the app gives the view a
profile; pass that profile's `CookieManager` to the constructor.

## Reaching the view from Cymonkey

Nothing connects the view to the operator by itself. If an agent should use it, the
app serves the five operations in [App control](app-control.md) with domain `render`
and runtime `browser-dom`, over a connection it authenticates.
