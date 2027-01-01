# Native device media and cross-platform viewer

## Implementation status

Desktop sound and pointer come from installed Ext packages that the Board host
selects. Phones share their screen and sound through the app that holds the user's
consent, built on Ext's iOS or Android SDK; Cymonkey has no SDK of its own. This
does **not** complete end-to-end support for all four operating systems.

| Platform | Native part | Viewer | Validation |
| --- | --- | --- | --- |
| macOS | Ext packages `system.audio.macos` and `system.pointer.macos` | Shared WebRTC browser client | Silent playback and display discovery ran on a Mac through Board's providers; no sound was recorded and no pointer input was sent |
| Windows | Ext packages `system.audio.windows` and `system.pointer.windows` | Shared WebRTC browser client | No run through Board yet |
| iOS 15+ | App using Ext's `SystemDeviceCapture` and `SystemAudioPlayback` | Shared WebRTC browser client | Sample app built for the simulator; no device run |
| Android 29+ | App using Ext's `SystemMediaProjection` and `SystemAudioPlayback` | Shared WebRTC browser client | Sample app built; no device run |

The legacy `audio` provider remains PulseAudio; use `nativeAudio` for the packages.

## Host integration

The host must bind the selected source to a device session and enforce separate
display, system-audio, microphone and playback grants before starting each source.
Close all owned resources on expiry, revocation, transport failure and user stop.

- Desktop: trust the package for its contract (`ext package trust`). On macOS,
  allow Screen Recording, Microphone and Accessibility for the program macOS
  reports as responsible for the operator.
- Phones: the [host-app skill](../.agents/skills/host-app/SKILL.md) describes the
  app's side, and the [reference hosts](../etc/device-hosts/README.md) are working
  code to copy. Input to a phone is not exposed.

The consent/lifecycle design follows [Android MediaProjection documentation](https://developer.android.com/media/grow/media-projection)
and [Apple ReplayKit capture documentation](https://developer.apple.com/documentation/replaykit/rpscreenrecorder/startcapture(handler:completionhandler:)).

## Remaining before claiming full platform support

1. Signed mobile host apps, iOS broadcast extension and Android foreground service
   integration, including consent UI and playback workers. The reference hosts are
   samples to copy, not products.
2. Live viewer/target combinations across all four OSes, direct and forced TURN,
   checking permission denial, rotation, backgrounding, revoke, expiry and
   interrupted connectivity.
3. Native receiver Opus FEC decoding/retransmission, if required: the current
   receiver reorders packets and inserts silence; outbound encoding enables FEC
   for compatible browser receivers. The mobile bridge currently uses PCMU.
4. Live validation of desktop held-button/drag cleanup and platform-specific
   app-owned mobile input. Desktop move, click, scroll and session-owned holds
   are implemented with separate grants; mobile global input is not exposed.

See [mobile sessions, Opus and pointer integration](device-mobile-sessions.md)
for the registration protocol, lifecycle responsibilities and configuration.

## Native desktop audio sessions

Install and trust Ext's audio package for the platform on the Board host:
`system.audio.macos` or `system.audio.windows`. Until an Ext release includes them,
build them from an Ext checkout. Converting to PCMU also needs `ffmpeg` on the
operator's PATH; PCM needs nothing else.

Copy the [native audio configuration](../etc/device-hosts/native-audio.example.json)
and set `package` and the endpoint IDs. To find the IDs, start with any placeholder,
open a session with only `audio.describe`, and copy the IDs from its `endpoints`.
Describing neither asks for permission nor opens media. A missing or untrusted
package is refused when the operator starts.

Set `CYMONKEY_DEVICE_CONFIG` to the configuration's absolute path. The native
adapter exposes device `audio`, and the example peer exposes device `peer`.
Grant `webrtc.signal` and `webrtc.poll`, plus only the desired `audio.capture`,
`audio.microphone` or `audio.playback` capabilities when opening the peer session.
The viewer credential continues to authorize just that session's signaling.
OS permission or device changes may still make a later open fail.

Each channel starts its own verified copy of the package, and Board allows it only
the configured endpoint and direction. Trust is checked again on every call, so
withdrawing it stops an open channel. Closing the channel, session, or peer ends
the package's process and the converter. Remote actions cannot change the package
or endpoints.

PCMU receive playout uses a 60 ms startup delay, a 200 ms timestamp window and
20 ms output frames. Duplicate and late samples are discarded, missing samples
become silence, and a prolonged gap resets the timestamp baseline. This conceals
loss; it does not recover lost speech or provide Opus FEC.

`keyboard.press` accepts `Enter`, `Tab`, `Space`, `Escape`, `Backspace`, `Delete`,
`Home`, `End`, `PageUp`, `PageDown`, `ArrowLeft/Right/Up/Down`, `F1`–`F12`, single
characters and `Plus`. Prefix with `Control+`, `Alt+`, `Shift+`, or macOS `Meta+`
(Command). Windows Meta shortcuts are explicitly unsupported by this backend.
Presses are atomic; no held-key state survives focus loss. `keyboard.type`
escapes Windows SendKeys syntax so typed punctuation cannot become shortcuts.

## Reference hosts

Build and run the [Cymonkey reference hosts](../etc/device-hosts/README.md)
to exercise Ext's SDKs before product adoption. They include local
signing configuration, consent/lifecycle examples and a pending acceptance record.
Signing identities, approved hardware and TURN access must be supplied by the
validation operator. Product-specific integration remains with the consuming app.
