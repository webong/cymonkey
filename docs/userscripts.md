# Cymonkey userscripts

## Compatibility with userscript managers

Violentmonkey, Tampermonkey, and Greasemonkey all use `.user.js` metadata,
but their grants, sandbox, injection timing, and privileged APIs differ.
Cymonkey treats the declared features as requirements rather than treating a
manager name as a compatibility guarantee. In particular, an omitted `@grant`
is distinct from `@grant none`.

An app that runs scripts in its own web view does so through Ext's platform SDK and
keeps its own approval. See the [host-app skill](../.agents/skills/host-app/SKILL.md).

An extension that follows Cymonkey's rules accepts only an explicit `@grant none`. It
does not read an omitted grant as permission to run in the page's world.

## Local manager without a browser extension

The `cymy userscript` CLI stores approved source in Cymonkey's private local
store, keyed by a browser/profile target ID. It can infer `@name` and `@match`
from a userscript and select a unique discovered local profile when possible.
For example:

```sh
cymy userscript install --source ./my-script.user.js --endpoint cdp=http://127.0.0.1:9222
```

For an existing record, `cymy display connect --userscripts-target ID`
attaches to the supplied browser endpoint. Jangolova registers each enabled
script through CDP or WebDriver BiDi and reapplies it after navigation.
Cymonkey watches the store during that connection and reconciles installs,
updates, enablement, and removals. A later connection loads the same records.
If the current document loaded before attachment, the script runs when
attachment completes.

This backend runs in the page world at document start. It supports
`@grant none` and bounded URL patterns. It does not provide privileged
userscript grants or browser-native execution while Cymonkey is offline. The
caller must associate the target ID with the actual browser endpoint it
supplies. See the [CLI guide](cymy-cli.md#extension-free-userscripts) for the
commands and limits.

## In your own extension

Ext's `ext-web/userscripts` registers reviewed scripts with the browser, restores them
after a restart and calls their actions. The extension supplies the approval, interface
and lifecycle. Cymonkey does not ship a userscript-manager extension. See the
[browser extension guide](../.agents/skills/host-app/references/browser-extensions.md).

An integrating extension should present the script name, origins, grants,
source revision, and changes in permissions for review before registration.
It should scope each script to its owner and reject undeclared network,
storage, or native messaging privileges. Page-facing helpers should expose
only the explicitly approved semantic actions.
