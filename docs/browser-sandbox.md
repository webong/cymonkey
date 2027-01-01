# Browser sandbox integration

Some browser packages need an isolated document with a different content
security policy from an ordinary extension script. A consuming extension may
provide that sandbox and bundle reviewed package assets in its own build.

Ext's `ext-web/bridge` has the handshake over a `MessagePort` (`connectSandboxHost` and
`startSandboxGuest`) and storage for a page with an opaque origin
(`installMemoryStorage`). See the
[browser extension guide](../.agents/skills/host-app/references/browser-extensions.md).

The integrating extension supplies its own sandbox entrypoint, content
security policy, browser permissions, consent UI,
and offscreen document that actually obtains media. A sandbox must not receive
privileged extension APIs or a general remote-code loader. Camera Kit is an
example package that needs such a host; its runtime code is in
[`pkg/snapchat-camera`](../pkg/snapchat-camera/README.md).
