# Browser augmentation packages

Cymonkey supplies contracts and packages for browser augmentations. A
consuming extension or application chooses the packages it reviews, includes
their assets in its own build, declares browser permissions, and owns its UI.

| Library | Role |
| --- | --- |
| [`res/windows-helper`](../res/windows-helper/README.md) | Go desktop helper plus a .NET WebView2 library for approved document scripts and unpacked extension management in an app-owned profile. |

An extension takes its browser mechanisms from Ext's `ext-web`. The host-app skill's
[browser extension guide](../.agents/skills/host-app/references/browser-extensions.md)
says what the extension writes itself: approval, mounting a package and the control
connection.

Scripts and cookies in an app's own web view come from Ext's platform SDKs. The
[host-app skill](../.agents/skills/host-app/SKILL.md) covers the calls and the
checks the app keeps.

Jangolova's CDP and WebDriver BiDi worker can attach to a caller-owned
browser endpoint and apply approved augmentations without an extension. The
local [`cymy userscript` flow](userscripts.md) uses this route.

For one-click tools, [`cymy bookmarklet`](bookmarklets.md) exports JavaScript as
a bookmark URL or a draggable installation page and imports existing bookmarklet
URLs for review. Bookmarklets run through the browser's ordinary page execution;
they do not need an extension or a running operator.

## Lifecycle

An extension runs the mount, the actions and the unmount of one augmentation one after
another, so an unmount waits for earlier actions and cleanup runs once. A failed cleanup
leaves the runtime in place for another try. Factories must release what they created
when they throw. Callbacks must settle, and must not await calls back into the same
augmentation. Independent augmentations can proceed at the same time.

## Integrating extension

An extension bundles the files it reviewed and lists the packages it accepts. It binds
each approval to the package, revision, augmentation, target, origin and permissions.
It also supplies the caller's authenticated identity, manifest permissions, approval UI,
content scripts, any sandbox page and any offscreen camera. What it exposes to a page
must be safe for any script on that page.

Three.js and Camera Kit remain optional runtime libraries. A consuming
extension decides whether and how to bundle them; Cymonkey does not create a
prebuilt Chrome, Edge, Firefox, or Safari artifact.
