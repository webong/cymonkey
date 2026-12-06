# Cymonkey Windows Helper

This is Jangolova's reference native helper for the Cymonkey `viewer`
domain on an interactive Windows desktop. It connects outward to Jangolova's
one-time authenticated WebSocket endpoint and implements
`cymonkey/v1alpha1`.

It deliberately exposes only owner-configured executable names. The current
reference mapping provides top-level window discovery/activation and, when the
optional viewer policy is enabled, capture and bounded pointer/keyboard input
for those windows. It does **not** provide arbitrary Win32 messages, shell or
PowerShell execution, process launching, arbitrary UI Automation inspection,
or control of the Windows secure desktop.

## Build

The WebView2, media, and selected-window projects consume `Ext.Web.Windows`,
`Ext.Audio.Windows`, and `Ext.System.Windows` 0.2.0 for native mechanics. Ext publishes the NuGet files
on its GitHub release, not the configured public NuGet feed. Run the pinned,
SHA-256-verifying restore script before building the projects:

```powershell
res/windows-helper/restore-ext.ps1
dotnet build res/windows-helper/WebView2/Cymonkey.Windows.WebView2.csproj --no-restore
dotnet build res/windows-helper/Media/Cymonkey.Windows.Media.csproj --no-restore
dotnet build res/windows-helper/Surface/Cymonkey.Windows.Surface.csproj --no-restore
```

The script downloads only into a task-specific temporary NuGet feed. It does
not vendor ext binaries into Cymonkey.

`Cymonkey.Windows.Surface.SelectedWindowSurface` is the in-process adapter
for a host-selected window. The host supplies the HWND and a per-capability
authorization callback; ext binds a revalidated window reference and handles
bounded capture and input. Reattach after a stale or resized window. This
library is for in-process embedding; the WebSocket helper uses the same ext SDK
through the existing media executable.

```csharp
using Cymonkey.Windows.Surface;
using Webong.Ext.System.Windows;

var selected = new SelectedWindowSurface(selectedHwnd,
    capability => approvalState.Allows(selectedHwnd, capability));
var frame = await selected.CaptureAsync(new CaptureOptions(MaxPixels: 2_000_000));
selected.Click(new SurfacePoint(50, 40)); // coordinates are window-local pixels
```

The callback is checked on every operation. The host must not accept a raw
HWND from an untrusted agent as a selected target.

Build on a Windows machine or cross-compile from the repository root:

```powershell
go build -o cymonkey-windows-helper.exe ./src/windowshelper
dotnet publish res/windows-helper/Media/Cymonkey.Windows.Media.csproj -c Release -r win-x64
```

Install `cymonkey-windows-helper.exe` and the media publish output together in
an owner-controlled directory. The Go helper probes the adjacent
`cymonkey-device-audio.exe` for the selected-window interface. A missing or
older executable disables viewer capture/input; there is no Win32 execution
fallback. Set these launch variables; do not put them in the JSON configuration:

```text
CYMONKEY_CONTROL_URL=ws://127.0.0.1:...
CYMONKEY_CONTROL_TOKEN=<short-lived-token>
CYMONKEY_PROTOCOL=cymonkey/v1alpha1
CYMONKEY_CONFIG=C:\\absolute\\path\\helper-config.json
```

Plaintext WebSocket is accepted only on loopback. The helper should run in the
interactive user session and be signed by the distributor for production use.
It must not run as a Windows service.

## Viewer policy

Viewer support is disabled unless `viewer.enabled` is true. `allowCapture` and
`allowInput` are separate because observation and input have different risk.
Use a selected-window surface returned by `describe`. Cymonkey enforces the
app allowlist and action policy and delegates operation mechanics to ext.
References bind the process generation and physical window bounds; rediscover
after move, resize, or close. Input does not implicitly activate the window:
the user can focus it or the caller can request the separately authorized
`window.activate`. `blockedKeys` is an extra owner policy boundary, and
sensitive text is redacted in events. Capture is capped at 16,777,216 pixels
and 2 MiB of PNG. Pointer coordinates are window-local; vertical scroll
translates Win32 wheel units to ext wheel steps.

The Board display-wide `pointer` and `pointer-session` commands are unchanged.
They are not a selected-window fallback and have their own source and grants.

Windows may reject activation/input for a different integrity level, session,
or the secure desktop. Those failures are returned as semantic unavailable or
denied results; they never trigger an elevated fallback.

On an interactive Windows test desktop, verify the installed pair against an
allowlisted test window: capture only that window, verify input reaches it
only when focused, resize it and confirm the old viewer ID is stale, and
repeat with capture/input permissions disabled and with the media executable
absent. Cross-builds do not cover those native behaviors.

## App-owned WebView2 scripts and extensions

The separate [WebView2 class library](WebView2/Cymonkey.Windows.WebView2.csproj)
adapts ext's `WebView2Workspace` to a host application's `CoreWebView2` and
its selected profile. It can
register approved scripts for future documents, run a registered script in
the current page, and remove its future-document registration. Scripts check
exact HTTPS origins inside the page. The library also lists extensions in the
selected profile and, after a host approval callback, installs an unpacked
extension directory or enables, disables, or removes an installed extension.

The host must enable extensions when it creates its WebView2 environment:

```csharp
var options = new CoreWebView2EnvironmentOptions {
    AreBrowserExtensionsEnabled = true
};
var environment = await CoreWebView2Environment.CreateAsync(
    null, userDataFolder, options);
await webView.EnsureCoreWebView2Async(environment);

var helper = new WebView2BrowserHelper(
    webView.CoreWebView2,
    request => approvalUI.AuthorizeAsync(request));
await helper.InstallApprovedDocumentScriptAsync(
    "reading-tools", reviewedSource, new[] { "https://example.com" });
var installed = await helper.InstallApprovedExtensionAsync(unpackedFolder);
```

Add `using Cymonkey.Windows.WebView2;` and
`using Microsoft.Web.WebView2.Core;` in the host. Dispose the helper when the
host retires that web view so ext removes its document scripts. The host chooses the
WebView2 environment and profile, reviews scripts and extension files,
supplies approval UI, and calls these APIs on the WebView2 UI thread. The
extension directory must remain available because WebView2 does not copy its
contents into the profile. Extension installation persists in that WebView2
profile; it does not install into Microsoft Edge or another browser profile.
Build the library on Windows after running the restore script above.

The existing Go executable remains a desktop-window helper. It does not
attach to another app's WebView2 or expose these APIs through its WebSocket
control connection. An embedding app can route its own authenticated Cymonkey
requests to this library.
