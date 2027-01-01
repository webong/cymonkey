# Browser extension control protocol

`cymonkey.browser-extension/v1alpha1` is an optional protocol for an extension
that integrates Cymonkey. Cymonkey provides its schema, recorded exchanges and a
generated TypeScript binding. The extension writes the client.

An integrating extension authenticates callers and takes the target from trusted
browser APIs. It authorizes each call by caller, effect, capability, target origin and
tab, and augmentation ID, denies by default, and records metadata only. The
[browser extension guide](../.agents/skills/host-app/references/browser-extensions.md)
has the connection's steps.

The canonical schema and recorded exchanges live in
`src/protocol/browser-extension/v1alpha1/`. Regenerate the TypeScript
binding with:

```sh
npm run generate:browser-extension-protocol
npm run check:browser-extension-protocol
```

The binding is `protocol.ts` beside the schema.
No website should receive this private protocol or its credentials.
