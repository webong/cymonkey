# Cymonkey browser helper

`@cymonkey/browser-helper` provides Cymonkey execution APIs for browser
integrations, userscript planning, page augmentations, and the WebRTC device viewer. An integrating extension or
host can use them to build its own manager or augmentation flow. The caller
supplies its own browser entry points, UI, and manifest permissions.

```ts
import {createBrowserAdapter, decidePolicy} from '@cymonkey/browser-helper';

const adapter = createBrowserAdapter({
  storage: browser.storage.local,
  scripting: browser.scripting,
  network: browser.declarativeNetRequest,
  assetPrefix: (owner) => `augmentations/${owner}/`,
});

await adapter.scripts.register('reading-tools', [{
  id: 'page',
  matches: ['https://example.com/*'],
  files: ['augmentations/reading-tools/content.js'],
}]);
const inventory = await adapter.events.read();
```

The caller supplies browser APIs and declares the corresponding manifest
permissions. Individual operations are available only when the supplied API
supports them. Scripts can only reference files under that owner's configured
asset prefix. Storage and network-rule ownership use ext-web's scoped workspace
registries; registered script IDs use ext-web's namespace. The network adapter
must supply both `getDynamicRules` and `updateDynamicRules` so a failed ownership
save can restore the previous browser rules. A different owner cannot remove
or replace another owner's rule through this adapter. There is no read of the
former `cymonkey.scoped.*` or `cymonkey.browserAdapter.networkOwnership.v1`
storage keys and no `cm-*` script-ID fallback. The package also exports pure `validatePolicy`, `decidePolicy`, and
`validateBrowserPackage` functions. `createControlGate` wraps policy decisions
and redacted audit phases. The integrating extension resolves caller and
target context from trusted browser APIs before passing it to the gate.

`createPackageCatalog` loads a reviewed registry through a caller-supplied
loader. `createApprovalManager` stores expiring, single-use approvals bound to
the package, revision, augmentation, target, origin, and permissions.
`createTabRouter` selects a target and delegates bounded tab messaging and
safe HTTP(S) receiver attachment to the pinned `ext-web/native` library.
`createAugmentationManager`
composes these with scoped script injection to mount a reviewed package. The
extension provides its own package assets, content receiver, sandbox page,
approval UI, and manifest permissions.

## Extension management

Generic extension inventory, lifecycle observation, enable/disable, and
uninstall are supplied by `ext-web/native` (`createExtensionCatalog` and
`createExtensionManager`). Cymonkey does not re-export a second management
library. An integrating extension owns its management permission and UI;
Cymonkey still owns any approval and installation policy it applies before
using those native operations. The browser management API does not install
arbitrary ZIP or XPI files.

## Userscripts

`createManifest`, `parseMetadata`, `sourceRevision`, `validateManifest`,
`permissionIncrease`, and `registrationPlan` prepare and review a
`cymonkey.userscript/v1alpha1` userscript. Generic browser-native
registration and reconciliation are supplied by `ext-web/userscripts`
(`createUserscriptRegistry`), not a Cymonkey manager. The integrating host
passes the reviewed Cymonkey registration plan and authorization callback to
that registry; Cymonkey's public descriptions must remain source-free.

## Cookie export

`createCookieExporter` lets an integrating extension export selected cookies
through its privileged `browser.cookies` or `chrome.cookies` API. It uses the
existing approval manager and control gate, asks for cookie and selected-host
permissions from an approved UI click, checks the selected store, and hands a
bounded payload to a caller-supplied delivery callback. It never falls back to
`document.cookie`. See [browser cookie export](../../docs/browser-cookie-export.md)
for the API, popup integration, scope rules, and consumer handoff boundary.

Reading a browser's own cookie stores from a local host belongs to ext's browser
adapters, not to this library. Run `cymy cookies query` (or `normalize`) from
Cymonkey, which asks the selected trusted adapter to read the store and returns
the cookies. The adapter owns profile discovery, store formats and decrypting
values. The extension API exporter above is the right route when native store or
partition provenance is needed.

## Host and page integrations

`OutboundControlClient` is also available for extensions that explicitly
configure an authenticated outbound host connection. Its socket and storage
dependencies are injected, and its status description never returns the token.
`XalletSpookClient` is an optional injected hub bridge.
`createMediaBrokerController` handles tab-scoped camera routing for a host
that supplies its own offscreen document and media implementation.

For content scripts, `createAugmentationRuntimeHost` mounts caller-registered
package factories, while `createDOMPageRuntime` provides bounded DOM summaries
and Shadow DOM overlay actions. `installPageBridgeReceiver` exposes a chosen
set of page-safe actions to `installPageBridgeClient` in the page's main world.
The receiver's `dispatch` must return only page-safe capabilities, descriptions,
and events; the page can call all of those methods directly. HTML and CSS sent
to the overlay runtime must come from a trusted caller.

`createUserscriptConnectionHub` connects browser-native userscript ports to
their declared actions. Its required `authorize` callback must verify that the
script ID and tab belong to the intended installation. `connectSandboxHost`
and `startSandboxGuest` provide the nonce-bound MessagePort handshake for a
caller-owned sandbox iframe. The host supplies a cryptographically random
nonce, creates the iframe, and owns its permission policy and cleanup.
`installEphemeralWebStorage` supplies in-memory storage shims for opaque-origin
sandbox pages.
`createEngineRouter` routes an authenticated caller's request to a selected
tab, package runtime, sandbox, or caller-supplied main-world executor. The
integrating host authenticates that caller before using the router.

## Discover and toggle features for a selected tab

A consuming app can connect the existing Reader View and Dark Reader drivers
to one viewer API. Supply the installed browser family and an authorization
callback when constructing the engine router.

```js
const router = createEngineRouter({
  tabs: tabRouter,
  executeMainWorld,
  readerView,
  darkMode,
  browserFeatures: {
    browser: browserFamily, // 'chrome' or 'firefox'
    chromeReaderExtensionId,
    authorize: authorizeFeatureForTab,
    prepareExtension: installReviewedExtensionForTab, // optional
  },
});

const target = {tabId: selectedTab.id, url: selectedArticleURL};
const features = await router.browserFeatures.describe(target);
const result = await router.browserFeatures.set(target, 'reader', true);
```

The target's URL is the original HTTP(S) page URL recorded when the app
selected the tab. The viewer resolves that exact tab and page again before
acting and recognizes Firefox's native Reader View URL and the reviewed
Chrome extension's Reader View URL as forms of the same article. Set
`chromeReaderExtensionId` to the reviewed Chrome Reader View extension's ID.
Tab IDs are scoped to the browser connection behind this router.

Each feature returns `{status: 'ready', implementation, enabled}` after
observation, or `{status: 'unavailable' | 'denied' | 'stale-target'}`.
Reader View resolves to `native` in Firefox and `extension` in Chrome. Dark
Reader resolves to `extension` in both and applies per site. The older
`router.call` viewer actions remain available.

The host's authorization callback receives the selected target, feature,
implementation, and requested operation. For an enabled extension-backed
feature that is unavailable, the optional preparation callback can use the
existing reviewed installation flow for the selected browser profile. It
returns `ready`, `denied`, or `unavailable`. The viewer rechecks the tab and
observes the feature again before toggling. Hosts that implement preparation
or custom drivers must enforce the selected target at the actual install or
action boundary, including desktop gestures. A custom driver can call the
supplied target check with the URL it observed immediately before acting, and
report a typed failure with `BrowserFeatureError`.

The live acceptance fixture exercises this API in disposable Chrome and
Firefox profiles. Build with `npm run build:browser-helper`, then run
`node --test tests/browser-features-live-test.mjs` from the repository root.
Set `CYMONKEY_CHROME_BIN` and `CYMONKEY_FIREFOX_BIN` to the browser executables.
Supply the reviewed unpacked Chrome extensions with
`CYMONKEY_CHROME_READER_VIEW_DIR` and `CYMONKEY_CHROME_DARK_READER_DIR`, and the
signed Firefox Dark Reader add-on with `CYMONKEY_FIREFOX_DARK_READER_XPI`.

## Fullscreen for a selected video

Configure `createEngineRouter` with `videoFullscreen: {authorize, arm}`.
The app calls `router.videoFullscreen.arm({tabId, url, videoId}, enabled)`
to authorize entry or exit and arm one click. It receives a binding with
`status: 'armed'`, a `result` promise, and `cancel()`, or a failure status
such as `denied` or `stale-target`.

In the trusted runtime for the selected document, the host's `arm(request)`
finds the original video reference for the opaque `videoId` and binds its
control. Keep that reference scoped to the original document and report
`stale-target` if the document or its connection detaches.

```js
return armVideoFullscreen(selectedVideo, hostOwnedControl, request);
```

Fullscreen entry runs directly in the trusted click handler to preserve the
browser's transient user activation. The result reports the browser's observed
fullscreen state. For exit, use a control that remains reachable while the
video is fullscreen, such as the video surface when the host assigns it an
exit gesture. Cancel a pending binding if the consuming app changes selection.

Run `npm run build:browser-helper` and
`node --test tests/video-fullscreen-live-test.mjs` with
`CYMONKEY_CHROME_BIN` and `CYMONKEY_FIREFOX_BIN` set to the browser executables.
The fixture uses ffmpeg to create a local video and runs in disposable desktop
profiles.

## Block ads and trackers for a selected site

In a Chrome or Firefox extension host, declare the `declarativeNetRequest`
and `storage` permissions. Supply `browser.declarativeNetRequest` (or
`chrome.declarativeNetRequest`) as the browser adapter's `network` dependency.
The host must also be able to read the selected tab's URL.

```js
const siteBlocking = createSiteBlockingDriver({
  tabs: browser.tabs,
  adapter,
  trackerDomains: reviewedAdAndTrackerHostnames,
});
const router = createEngineRouter({
  tabs: tabRouter,
  executeMainWorld,
  siteBlocking,
  browserFeatures: {browser: browserFamily, authorize: authorizeFeatureForTab},
});

const target = {tabId: selectedTab.id, url: selectedTab.url};
const {siteBlocking: state} = await router.browserFeatures.describe(target);
const result = await router.browserFeatures.set(target, 'siteBlocking', true);
```

The host supplies a reviewed list of ad and tracker hostnames. After authorizing
the selected tab and page, the toggle changes an extension-owned dynamic rule in
that browser profile. The rule blocks third-party subresource requests to the
listed domains when the initiating document's hostname matches an enabled site.
Matching includes subdomains and spans schemes and ports. An enabled parent
hostname also controls inherited blocking on its subdomains. Top-level
navigations are excluded. Enabled sites are stored in the native rule and remain
enabled until the host disables them or removes the extension's rule.

To test with disposable profiles, set `CYMONKEY_CHROME_BIN` and
`CYMONKEY_FIREFOX_BIN` to the browser executables, run
`npm run build:browser-helper`, then run
`node --test tests/site-blocking-live-test.mjs` from the repository root.
The fixture checks that the same tracker request reaches the server with blocking
off, fails before reaching the server with blocking on, and reaches the server
from a separate control site while blocking is still on.

## Reader View in an existing browser

A consuming app can show a Reader View control for the article tab it owns.
Supply a `readerView` driver when constructing `createEngineRouter`. Use the
same viewer request for either browser. For example, a toolbar can set the
desired state and use the returned `{available, enabled}` to update its button.

```js
const target = {tabId};
const reader = request => router.call({delivery: 'viewer', target, request});
await reader({method: 'capabilities'});
await reader({method: 'act', params: {name: 'reader.get'}});
await reader({method: 'act', params: {name: 'reader.set', input: {enabled: true}}});
```

A Firefox extension host can supply `createFirefoxReaderView(browser.tabs)`.
For desktop control the host can inject any `ReaderViewDriver` implementing
`get(tabId)` and `set(tabId, enabled)`. The supplied macOS
`createAgentDesktopReaderView` adapter accepts three callbacks:

- `target(tabId)` resolves a host-owned tab to its current `windowId`,
  `articleURL`, and `browser` (`chrome` or `firefox`). Supply the installed
  Reader View `extensionId` for Chrome.
- `snapshot(windowId)` returns the `{tree}` data from `desktop_snapshot`.
- `click(ref)` calls `desktop_click` with the snapshot reference on the same
  MCP connection.

The desktop adapter operates on the selected article in that window. It
checks the address and uses English browser toolbar controls. Pin the Reader
View extension in Chrome. Its toolbar button can require agent-desktop's
headed mode. Firefox uses its native reader control. Browser permission,
extension installation, and session restoration remain host/profile settings.
See the [provider selection guide](../../docs/cymy-extension-cli.md#connect-a-viewer-or-sdk-directly).

## Per-site dark mode

Install Dark Reader through the browser’s ext ctx adapter. Supply
`darkMode: createDarkReaderDriver({observe, toggleSite})` to the engine router.
The viewer route accepts `darkMode.get` and `darkMode.set` with the same tab
target and boolean `enabled` input as Reader View. In the default dynamic
theme, the page’s `data-darkreader-mode` attribute indicates the rendered state.
The host supplies the active tab URL and extension availability in
`observe(tabId)`. Its `toggleSite(tabId, expectedOrigin)` checks the selected
tab and invokes Dark Reader’s per-site control through its popup or assigned
browser shortcut. A host with access to the extension popup can call
`toggleDarkReaderPopup(document, expectedOrigin, installedPopupURL)` there.
The driver verifies the observed result after each change.

## Recorded video motion

Use the viewer router to bind an explicitly selected video in an existing
browser tab to a granted Board session. The consuming app supplies the
authorization and the trusted adapter for its browser connection.

```js
const router = createEngineRouter({
  tabs: tabRouter,
  executeMainWorld,
  videoMotion: {
    authorize: authorizeVideoMotion,
    attach: attachSelectedVideo,
  },
});

const motion = await router.videoMotion.start({tabId, url, videoId}, {
  maxIntensity: 0.5,
  device: deviceSession,
  onError: error => showPlaybackError(error),
});
stopButton.onclick = () => motion.stop();
await motion.setIntensity(0.25);
```

`attachSelectedVideo(target, options)` resolves the opaque `videoId` to one
existing HTML video in the selected document. In a trusted or isolated tab
runtime, bind it once with `createVideoMotionSession(video, options)`. When
the adapter crosses a process or browser context boundary, forward only
that binding's sampler callbacks and controls through the host's scoped
channel. Notify `options.onStop()` if the selected document or channel
detaches. The same video ID in a later document needs a new selection.

`deviceSession.invoke(action, sample)` sends the action body to the host's
authenticated Board session `POST /actions` endpoint. The optional sample
contains the media time and movement for that pulse. Keep Board credentials
and the device transport in the trusted host. A device lifetime signal
on `deviceSession.signal` can notify the viewer when Board closes the session.

The sampler measures aggregate frame changes, including edits and camera
movement. It uses local frames and reports only motion values. The viewer
enforces the approved ceiling and checks the selected tab before output.
Pause and seek clear output. Video replacement, tab detach, and failed device
actions end the binding. `motion.signal` notifies the app when stopping starts.
Await `motion.stop()` for device output to drain and the final zero to complete
if the device session is still reachable.

For a live `MediaStream` attached through `video.srcObject`, a 200 ms gap in
presented frames clears output and resets the motion baseline. Frames from the
same live source can resume the existing binding. Ending, removing, or changing
the selected video tracks ends the binding, including when an audio track keeps
the stream active.

Configure the simulator in the Board inventory with
`{"devices":[{"id":"motion","hapticSimulator":{"maxIntensity":0.5}}]}`.
Open device `simulator` with a grant for `haptic.pulse`. Include
`haptic.status` for readback. Viewer pulses expire on the receiver within
200 ms. The browser fixture uses Chrome with a same-origin recorded WebM and
a controlled live canvas stream. The media element must support video frame
callbacks and permit canvas reads.

To run the fixture, build with `npm run build:browser-helper` and set
`CYMONKEY_CHROME_BIN` to a Chrome executable and `EXT_PLEDGE_LIBRARY` to the
native Ext host library. Run `node --test tests/video-motion-live-test.mjs`
with Go and ffmpeg installed. The fixture builds the Board guest and uses
a real, localhost-only operator and authenticated device sessions.

## Device viewer

`DeviceViewer` and the minimal browser UI in `viewer/` attach a macOS,
Windows, iOS or Android browser that implements WebRTC to one device session.
This is implementation coverage, not a verified device compatibility matrix.
Build the package (`npm run build:browser-helper`), then serve `viewer/` and
`dist/` from the **same HTTPS origin** as the operator via the host's trusted
reverse proxy (localhost is suitable for development). The UI imports
`../dist/device-viewer.js`. The operator does not serve these static files
automatically.

### Attach

1. The trusted host opens `/v1/device-sessions` with a selected WebRTC adapter,
   `webrtc.signal`, `webrtc.poll` and only the desired media/input grants.
2. With its operator bearer, the host calls
   `POST /v1/device-sessions/{sessionId}/viewer`.
3. Deliver the response's `path` and `token` privately to the viewer. Never give
   the viewer the operator credential or put any credential in a URL.
4. Import `DeviceViewer` from `@cymonkey/browser-helper` (or its
   `@cymonkey/browser-helper/device-viewer` entry point), pass `{url:path, token, video}` and
   call `connect({microphone:false, keyboard:false})`. The included UI allows
   these choices explicitly. Host grants remain authoritative.
5. `close()` sends a best-effort peer bye, stops microphone tracks and closes
   the peer. The host uses DELETE on the session for authoritative revocation.

A viewer credential authorizes only signaling/polling for one session. It cannot
open another session, enumerate devices, access storage, or invoke arbitrary
actions. Issuing again rotates HTTP access; existing media requires session
revocation to stop. Credentials expire with the session (at most one hour).
No cross-origin CORS access is enabled by the bridge.

`iceServers` and `relayOnly` constructor options configure the viewer's ICE path;
the host must also configure its target peer. Supply short-lived TURN credentials
through the trusted host, never in committed examples. `state` events report
connection changes/errors. `restart()` restarts ICE on the same session; an
expired session requires new host authorization and a new viewer instance.

`type(text)` and `press(key)` send atomic actions. The UI exposes text and a named-key picker for Mac/Windows targets; programmatic
`press` also supports the modifier mappings documented in the platform guide. There
are no held keys and no global event listeners that forward typing from other
fields. Pointer click/scroll controls require the explicit pointer option and
separate grants. Drag mode additionally requires `pointer.down`, `pointer.up`,
`pointer.release` and `pointer.move`; it releases on lost pointer capture, blur,
hidden document and disconnect. Microphone upload negotiates Opus
or PCMU according to the target peer. Use Play when mobile autoplay blocks audio.

See [native adapter integration](../../docs/device-platforms.md) for target
adapters, host responsibilities and the unfinished transport work.

For network acceptance, the example UI accepts short-lived ICE server settings and
a relay-only policy. Show connection evidence reports selected route types and
media counters without candidate addresses, credentials or SDP. An empty selected
route does not establish connectivity. See the reference-host acceptance procedure
in `etc/device-hosts/README.md`.

Held pointer sessions own one native button at a time. `down(x,y,button)`,
`move(x,y)`, `up(x,y,button)` and `releasePointer()` support explicit SDK clients.
The viewer refreshes a held position each second; Board releases it and ends the
hold if no input arrives for five seconds, or after 60 seconds in any case. Pointer-enabled sessions must be recreated
after a hold timeout or transport disconnect. Up/release are idempotent when no
button is held. Atomic click/scroll are rejected during a hold.

## Testing

Cymonkey and other hosts can manage installation and browser connections
outside an extension. Run `npm run test:browser-helper` at the repository root
to build and test the package.
