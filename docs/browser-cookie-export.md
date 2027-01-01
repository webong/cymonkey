# Browser cookie export from an integrating extension

Ext's `ext-web/cookies` reads the cookies a person chose, from inside an extension that
has the `cookies` permission. Cymonkey has no exporter of its own. The extension supplies
its popup, the trusted browser and profile selection, the approval and an authenticated
way to deliver the result.

It works in a privileged extension page or background context. A content script or
ordinary web page does not have the cookies API. It reads HttpOnly cookies too, and
never `document.cookie`.

The extension declares the `cookies` permission and host access for the sites
it offers. If access is optional, declare it in `optional_permissions` and
`optional_host_permissions` so the approved Export button can call
`permissions.request`. The request must happen directly from that button's
user gesture. For example, a Chromium extension can declare:

```json
{
  "optional_permissions": ["cookies"],
  "optional_host_permissions": ["https://example.com/*"]
}
```

The host pattern is illustrative; the extension must declare every site it
offers before asking for that site's permission. Chrome documents both the
[cookies permission](https://developer.chrome.com/docs/extensions/reference/api/cookies)
and [user-gesture permission requests](https://developer.chrome.com/docs/extensions/reference/api/permissions).
Firefox documents [cookie stores, partitions, and first-party domains](https://developer.mozilla.org/en-US/docs/Mozilla/Add-ons/WebExtensions/API/cookies).

## Read in the approved click

```js
import { createCookieReader } from 'ext-web/cookies';

const reader = createCookieReader();
const selection = {
  storeId, tabId, // from trusted extension state, not a page message
  sites: ['https://example.com/account'], names: ['session'],
};
await showApproval(reader.describe(selection)); // the scope, and the permissions it needs

exportButton.addEventListener('click', () => {
  // Call it first in this handler. Firefox refuses the permission prompt later on.
  void reader.read(selection, { check: requireSameSelection }).then(deliver).catch(showError);
}, { once: true });
```

The extension keeps these rules:

- One approval covers one exact selection: browser, profile, store, sites, names,
  partition and first-party domain. Show it, and use it once.
- The browser API names a cookie store but not the profile it belongs to. The extension
  must know that mapping itself, and `check` must fail when it has changed.
- `deliver` uses an authenticated host channel, or a private file the person chose. Never
  use a page bridge, content script, console log, analytics event or an unauthenticated
  endpoint.
- Record who asked and how many cookies were read, never a value.

A selection without a `partition` means unpartitioned cookies only. Name one top-level
site to read its partition. Firefox with first-party isolation needs `firstPartyDomain`.
Both need the reader to be created with `partitions` or `firstPartyDomains`, and only for
a browser that filters by them. A cookie outside the selection fails the whole read.

## Local host readers

Reading cookies from a browser's own stores is done by ext's browser adapters,
which know each browser's profile layout, store format and value encryption on
every platform. Cymonkey runs a trusted adapter for you:

```sh
cymy cookies query --browser chrome --profile-directory Default \
  --site https://example.com/ --name session
cymy cookies normalize --browser chrome --store-id 0 --input-file ./native-export.json
```

`query` returns cookie values and per-cookie warnings; `normalize` interprets a
privileged extension API export for the selected adapter. The result holds live
cookie values, so it goes to stdout only because you asked for it. Cymonkey does
not log, store or forward it, and an adapter's diagnostics are not shown in
errors because they could echo a value. The adapter must be installed and trusted
first (`cymy adapters`). Earlier releases offered readers and an
exporter in `@cymonkey/browser-helper` and the macOS `MacOSBrowserCookies` product. They
are gone: use the adapters, or `ext-web/cookies` in an extension.

## CTX handoff

The current CTX generic inline parser accepts portable cookie fields but
rejects populated raw `storeId`, `firstPartyDomain`, and structured
`partitionKey`. A normal browser export contains `storeId`, so passing this
raw result directly to `ctx share:browser cookie query --inline-stdin` or
`--fallback-stdin` is not yet a valid end-to-end path. The integration must check the
selected browser, profile and store, and translate the cookies into CTX's public cookie
contract, including its canonical `partition_key` and namespaced `attributes` fields.
CTX owns its generic record and validation. If CTX's public contract
cannot represent a source field without changing its meaning, the integration
must retain the raw scope and report the handoff as unsupported. It must not
drop scope fields to make generic parsing succeed.

This browser export can provide authorized live values when a standalone disk
read is unavailable or stale. It does not make CTX decrypt protected browser
storage or change the browser's permission model.
