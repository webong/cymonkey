# Screen and sound from a phone

Board registers the phone as a target, and the app sends it frames over one
WebSocket. Copy the working code from `etc/device-hosts`:

| Platform | Transport and capture | Lifecycle |
| --- | --- | --- |
| iOS | `ios/Shared/DeviceTargetTransport.swift` | `ios/App/AppDelegate.swift`, `ios/Broadcast/SampleHandler.swift` |
| Android | `DeviceTargetTransport.kt`, `DeviceTargetCapture.kt` | `CaptureService.kt` |

They use Ext for the native parts: `ExtSystem.SystemDeviceCapture` and
`ExtAudio.SystemAudioPlayback` on iOS, `SystemMediaProjection` and
`SystemAudioPlayback` on Android.

## Connection

The host calls `POST /v1/device-targets` and gives the app only the returned `path`
and target `token`. Connect to `wss://<operator><path>` with
`Authorization: Bearer <token>`. One phone may attach, once; a new attempt needs a
new registration.

Each message is one kind byte and then data:

| Kind | Direction | Data |
| --- | --- | --- |
| 1 | to Board | One JPEG, at most 4 MiB, 4096 on a side and 8 megapixels |
| 2 | to Board | App or system sound |
| 3 | to Board | Microphone |
| 4 | from Board | Playback |

Sound is PCM16 little-endian, stereo, 48 kHz, 4 to 3840 bytes of whole frames. Send
at most 10 pictures a second and drop old ones. If sound backs up, close the
connection. Send only the kinds the registration enabled.

## Lifecycle

- **iOS:** `SystemDeviceCapture` records this app only. To share other apps, add a
  Broadcast Upload Extension with an `RPBroadcastSampleHandler` and show
  `RPSystemBroadcastPickerView`. Set up `AVAudioSession` before playback.
- **Android:** ask for a fresh projection every time, and start a visible foreground
  service before using it. The app declares the service types and permissions.
  Playback writes can be partial, so retry the rest from a worker queue.
- When the connection closes, stop capture and playback, and release the screen
  session.

The full protocol, limits and host calls are in `docs/device-mobile-sessions.md`.
Input to a phone is not supported.
