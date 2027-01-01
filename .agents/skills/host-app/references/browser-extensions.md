# A browser extension that works with Cymonkey

The extension owns its manifest, interface, permissions and installation. Ext's
`ext-web` has the browser mechanisms, and the extension writes what is below it.

## What `ext-web` has

| The extension needs to | Use |
| --- | --- |
| Talk to another extension or to a page | `createHost`, `createGuest`, `createPageBridgeClient` |
| Talk to a sandbox page | `connectSandboxHost`, `startSandboxGuest`, `installMemoryStorage` |
| Keep each package's scripts, rules and storage apart | `ext-web/workspace` |
| Register userscripts, call their actions and get their events | `ext-web/userscripts` |
| Message one chosen tab, or set Firefox's Reader View in it | `ext-web/native` |
| Operate one chosen document from outside the browser | `ext-web/selected`, `ext-web/selected-native` |
| Watch a video, put it in fullscreen or measure its movement | `ext-web/video`, `ext-web/motion` |
| Read chosen cookies | `ext-web/cookies` |
| Block trackers on chosen sites | `ext-web/blocking` |

`ext-web` is not on npm. Install the archive of an `ext-web-v<version>` release and
check its SHA-256. `motion`, `cookies`, `blocking`, Reader View, the userscript hub and
`installMemoryStorage` need 0.2.0 or later.

Bind each action to the tab and address the person chose, and pass a `check` that
compares them again. Ask for a permission in the click that needs it.

## Approve before acting

1. Take the caller's identity and the target from browser APIs, never from a page
   message. Deny by default, and let a deny rule win over an allow rule.
2. Show what was asked for: the package and its version, or the script and the SHA-256
   of its source, with the tab, the origin and the permissions.
3. An approval covers exactly that, once, and expires in minutes. If anything in it
   changes, ask again.
4. Record who asked, for what, and the outcome. Never record a page's content, a
   script's source, a cookie's value or a token.

Ask again for a userscript when its source changes, and point out new sites, new
grants, a move to the page's own world or a new update address. Accept only scripts
that declare `@grant none`. `ext-web/userscripts` takes this as `prepare` and `authorize`.

## Mount a Cymonkey browser package

`pkg/threejs` and `pkg/snapchat-camera` are such packages. Their `browser-package.json` follows
`src/protocol/browser-package/v1alpha1/package.schema.json`.

1. Put the reviewed build in the extension, and list the packages it accepts. Do not
   fetch code.
2. For an `augmentation-package` delivery, run its `content.js` in the isolated world
   of the chosen tab. It puts a factory under its package ID in the `Map` at
   `globalThis[Symbol.for('cymonkey.display.browser-package.factories')]`.
3. Call the factory with `{packageId, augmentationId, configuration}`. It returns
   `{packageId, dispatch(request), unmount()}`. Refuse one with another package ID.
4. Run a mount, its actions and its unmount one after another for each augmentation
   ID. If `unmount` fails, keep the runtime so that it can be tried again.
5. A `sandbox` delivery, which Camera Kit uses, runs `sandbox.js` in the extension's
   own sandbox page. Give that page no extension API. Ask for the camera in the
   extension, not in the page.

## Be controlled by a Cymonkey host

This is optional. `src/protocol/browser-extension/v1alpha1` has the schema, recorded
exchanges and a generated TypeScript binding, `protocol.ts`, to copy.

1. Open a WebSocket to the endpoint the person configured. Use `wss:`, or `ws:` on
   the same computer only. Keep credentials out of the URL.
2. Send `CYMONKEY_EXTENSION_AUTH` with a token that lives at most 24 hours. Take no
   calls before `CYMONKEY_EXTENSION_AUTHENTICATED`.
3. Put each call through the approval rules above, then answer it by its `id`.
4. Send `CYMONKEY_EXTENSION_PING` every 20 seconds. Reconnect with growing delays, and
   stop when the token expires.

## Features that belong to another product

- **Dark Reader:** it has no API. An app that can reach its popup can click its site
  toggle, after checking that the popup shows the expected host. Confirm the change by
  the page's `data-darkreader-mode`.
- **Reader View in Chrome:** extensions have no API for it. Use a Reader View extension
  that the person installed, or a desktop driver with the `tools` skill.
- **Vibration that follows a video:** scale `movement` by the approved maximum and send
  `haptic.pulse` to the granted Board device session, 200 ms at most. Drop a sample
  while one is being sent. Send 0 on `onReset` and `onEnd`.
- **Board's screen and sound in a page:** start from
  [the sample viewer](../../../../etc/device-hosts/viewer/index.html).

## Check the work

Load the extension in each browser it supports, with a new profile. Test the refusals
too: permission denied, tab moved to another page, approval used twice, browser
restarted. Say which browser versions you ran.
