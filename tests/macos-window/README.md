# macOS selected-window test

Runs Cymonkey's `macos-ext-window` viewer against a disposable app with two
windows, through an installed Ext `window_darwin` package.

```sh
sh tests/macos-window/run.sh /absolute/path/to/window_darwin-1.0.0-darwin-arm64.zip "$SHA256"
```

`SHA256` is the archive's digest from the published index, or from `dist/index.json`
when you built it from Tip. The script installs the package in a temporary Ext home,
so your own installation is unchanged.

It needs a logged-in Mac with Screen Recording and Accessibility allowed for the
program that runs it. Two windows open for a few seconds; leave the keyboard and
pointer alone until they close. Run one at a time.

- Set `EXT` when `ext` is not on `PATH`, and `EXT_PLEDGE_LIBRARY` when running from source.
- Set `CYMONKEY_FIXTURE_SIGN_IDENTITY` to sign the test app with your own identity.
- For Intel on Apple silicon, set `GOARCH=amd64 CGO_ENABLED=0` and use Intel builds
  of `ext`, its library and the package.

The test checks that:

- captures line up with clicks on a Retina display;
- input and Accessibility changes reach only the chosen window, and are refused when
  another window has focus;
- an old capture or a replaced element is rejected;
- a write needs a single-use approval, and approvals and actions are logged;
- withdrawing trust in the package stops an open attachment;
- both windows stay open after disconnect.
