# Board reference hosts

These are small Cymonkey integration fixtures. They exercise the same native
Ext SDKs a consuming app links; they contain no Xallet product logic, account
system, deployment control or operator credential. Signing is supplied locally
by the person running the fixtures. Do not commit provisioning profiles or keys.

## Android

Open `android` in Android Studio (JDK 17, Android SDK 36, Gradle 8.14.3), or run:

```sh
gradle -p etc/device-hosts/android :app:assembleDebug
```

The debug APK uses a local development signing identity. Install it on an
approved Android 10+ device. First run `sh android/fetch-ext-android.sh`, which
downloads Ext's Android AAR and checks its SHA-256. The capture and transport code
in `android/app/src/main` is the app's own, so copy it into yours. The app requires
WSS with a trusted certificate and does not disable TLS verification.

Paste a newly issued target WebSocket URL and scoped token. Video is always on;
select only audio directions granted at registration. Tap Consent and start,
accept audio permission if requested, and choose the OS capture scope. Each
attempt obtains a fresh projection token. The service is non-exported and
non-sticky, starts its notification before projection use, and stops on network
failure, OS revocation or the Stop action. Playback uses a 12-packet worker queue
and handles partial native writes. Rotation currently permits letterboxing.
Audio playback capture remains subject to the source application's restrictions.

## iOS

The XcodeGen specification builds an app plus Broadcast Upload Extension,
both linking Ext's iOS package. `ios/Shared` holds the
app's own transport, which you can copy into yours. Install XcodeGen,
then generate and open the project:

```sh
cd etc/device-hosts/ios
xcodegen generate
open BoardReference.xcodeproj
```

Set your development team, a unique `BOARD_BUNDLE_PREFIX`, and a registered
`BOARD_APP_GROUP` shared by both targets. Generated plists/entitlements/projects
are ignored; `project.yml` is the source. Build the BoardReference scheme for an
approved iPhone/iPad. Automatic signing requires your own Apple identity.
Unsigned compilation is not permission or device evidence.

For app-only capture, paste WSS endpoint/token, enable the granted directions,
and tap Start app capture. Leaving the app stops this capture. Playback is
supported in this mode and runs on a serialized queue. Stop and remote closure
release capture, playback and the audio session.

For cross-app capture, disable playback, stage a fresh credential, then use the
system broadcast picker. Staging stores the scoped credential in a protected,
backup-excluded App Group file for up to two minutes while the app is running;
the extension validates the deadline and consumes/deletes it once. Suspended
apps cannot guarantee timely deletion, so the server's target expiry remains
mandatory. App launch and Clear also remove the staged file. Never stage an
operator credential. The extension filters audio directions independently of the
system microphone switch. End an active broadcast using the OS indicator, or
revoke the target at the operator. The app's Stop button cannot stop a separate
broadcast extension. Broadcast playback is deliberately not implemented here.

## Trying the iOS app on a real iPhone (free Personal Team)

A free Apple Personal Team cannot register an App Group, so use the app-only
spec `ios/project.personal-team.yml` (app capture only, no broadcast extension).
You need Xcode, `xcodegen`, an iPhone in Developer Mode, `mkcert`, and the
`mobile-target` package (`scripts/install-packages.sh mobile`).

```sh
cd etc/device-hosts/ios
xcodegen generate --spec project.personal-team.yml
xcodebuild -project BoardReference.xcodeproj -scheme BoardReference \
  -destination 'id=<device UDID>' DEVELOPMENT_TEAM=<team ID> \
  BOARD_BUNDLE_PREFIX=<a bundle ID you own> -allowProvisioningUpdates \
  -derivedDataPath /tmp/board-ios build
xcrun devicectl device install app --device <device UDID> \
  /tmp/board-ios/Build/Products/Debug-iphoneos/BoardReference.app
```

On the phone, trust your developer certificate (Settings, General, VPN & Device
Management). The app requires `wss://` with a trusted certificate and the
operator has no TLS of its own, so `scripts/mobile-target-harness` puts TLS in
front of only the target's own path:

```sh
mkcert -cert-file cert.pem -key-file key.pem <LAN IP> <host>.local localhost
# AirDrop "$(mkcert -CAROOT)/rootCA.pem" to the phone, install the profile, then
# Settings, General, About, Certificate Trust Settings: enable full trust.
export CYMONKEY_OPERATOR_TOKEN=$(openssl rand -hex 16)
cymy operator serve &
go run ./scripts/mobile-target-harness --cert cert.pem --key key.pem
```

The harness registers the target and a viewer session, prints the endpoint and
the token for the phone (the token is also copied to the clipboard), and serves
the viewer at `http://127.0.0.1:7400/` with its credentials already filled in.
Paste both on the phone, tap Start app capture, accept the prompts, then press
Connect in the viewer. Ctrl-C ends the target and the session. `mkcert -install`
is not needed on the Mac; the phone must trust the CA, the Mac does not.

## Session setup and viewers

Follow [mobile target registration](../../docs/device-mobile-sessions.md).
The trusted harness registers video plus independently enabled audio flags,
passes only the producer URL/token to the phone, and opens a viewer session on
the returned adapter. Use the [browser viewer](#browser-viewer) in Safari/Chrome on the viewer
phone or desktop; no second native viewer implementation is needed.

Use an operator served over trusted HTTPS, with the viewer on the same origin.
No automatic resource provisioning, global audio routing or permission database
changes are part of these fixtures. Re-register after failure or expiry.

## Browser viewer

`viewer/` shows one device session in a browser over WebRTC. It is sample code without
a build: copy `device-viewer.js` into your own page, or serve the folder as it is.
Serve it from the operator's own HTTPS origin through your trusted proxy. The operator
does not serve it.

1. The host opens `/v1/device-sessions` with `webrtc.signal`, `webrtc.poll` and only the
   media and input it grants.
2. The host calls `POST /v1/device-sessions/{sessionId}/viewer` with its own bearer, and
   gives the returned `path` and `token` to the viewer privately. Never give the viewer
   the operator's credential, and never put a credential in a URL.
3. The page calls `new DeviceViewer({url: path, token, video})`, then
   `connect({microphone: false, keyboard: false, pointer: false})`.
4. `close()` ends the viewer. To take access away, the host deletes the session.

A viewer's credential works for one session, for an hour at most. Issuing another one
replaces it, but media that already flows stops only with the session. Pass `iceServers`
and `relayOnly` for the network route. `state` events report the connection, and
`restart()` tries the route again.

`type`, `press`, `click` and `scroll` are single actions. `down`, `move`, `up` and
`releasePointer` hold one button, which Board releases after five seconds without input
or 60 seconds in any case. Open a new session after such a timeout.

`npm run test:device-viewer` covers the address, credential and closing rules, not a
real connection.

## Validation procedure

1. Prepare dedicated test content (animation plus a known tone) on an approved
   target. Record OS/browser versions, artifact hashes and independent grants.
2. Run each relevant viewer/target pairing with default ICE policy. Record two
   connection-evidence snapshots several seconds apart: decoded frames/bytes
   must increase and the selected route must be recorded. A relay route in this
   run does not establish direct connectivity.
3. Repeat on separate networks with host-supplied short-lived TURN credentials.
   Set `relayOnly` on target registration and check Require TURN relay in the
   viewer. Supply the viewer's ICE servers via Network validation. Confirm a
   selected relay candidate; an empty route is inconclusive, never a pass.
4. Check visual movement, each separately granted audio direction, permission
   denial, target microphone revocation, expiry, explicit target deletion,
   producer disconnect, viewer disconnect, network loss and fresh reconnection.
   No-grant runs must not produce the corresponding media. Closing only a viewer
   leaves the independently registered producer alive until stop/expiry.
5. Exercise Android rotation, backgrounding and OS stop; iOS app background stop,
   broadcast pause/resume and system stop. Verify native indicators stop and
   owned converter processes exit after producer revocation.
6. Fill `acceptance-template.json`; duplicate a run for each pairing/route.
   Leave unexecuted checks pending. Attach only sanitized counters and observations,
   never tokens, IP addresses, captured screens or audio. Mobile global input is
   unsupported; desktop pointer/keyboard checks require dedicated desktop targets.

The viewer's Show connection evidence exports selected candidate *types*, codec
names and counters, excluding credentials, SDP and candidate addresses. Copy it
while connected; this is observational evidence, not an automatic pass verdict.

See [Android projection lifecycle](https://developer.android.com/media/grow/media-projection)
and [Apple's broadcast picker](https://developer.apple.com/documentation/replaykit/rpsystembroadcastpickerview).

## Build evidence (2027-01-01)

- iOS: XcodeGen generated the project, and the app with its broadcast extension
  built for the simulator with Ext iOS 0.5.0.
- Android: `:app:assembleDebug` succeeded with Gradle 8.14.3, SDK 36 and Ext Android 0.5.0.
- Nothing was installed on a device, and no live capture or TURN run was done. All
  live acceptance records remain pending.
