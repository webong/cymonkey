---
name: host-app
description: Add Cymonkey features to a browser extension or a macOS, iOS, Android or Windows app using Ext's SDKs. Use for a browser extension that runs userscripts, packages or page features, for scripts and cookies in the app's own web view, sharing a phone's screen or audio with Board, letting Cymonkey operate the app, or sending Apple Events; do not use to operate an app that is already running.
---

# Cymonkey host app

Cymonkey ships no SDK. Ext's SDK supplies the operating-system or browser work, and the app writes the rest: consent, approval, the
connection to Cymonkey and its own interface. Do not add a Cymonkey library to
the app, and do not move the app's policy into Ext.

## Choose the route

| The app needs to | Use |
| --- | --- |
| Run reviewed scripts or read cookies in its own web view | [Web views](references/web-views.md) |
| Share a phone's screen, sound or microphone with Board | [Device media](references/device-media.md) |
| Let Cymonkey operate the app itself | [App control](references/app-control.md) |
| Work with Cymonkey from a browser extension | [Browser extensions](references/browser-extensions.md) |
| Send Apple Events to another Mac app | [App control](references/app-control.md) |
| Be operated from outside, with no code of its own | Nothing in the app. Use the `macos-ext-window` or `windows-ext-window` driver with the `tools` skill |
| Give Board a computer's sound or pointer | Nothing in the app. Install Ext's `system.audio.*` and `system.pointer.*` packages on the Board host |

## Add Ext's SDK

| Platform | Dependency |
| --- | --- |
| iOS | SwiftPM `https://github.com/webong/ext.git`, a bare version tag such as `0.5.0` |
| macOS | SwiftPM, the same repository, branch `dist/ext-macos` or one of its revisions |
| Android | `ext-android-<version>.aar` from the `ext-android-v<version>` release |
| Browser extension | `ext-web-<version>.tgz` from the `ext-web-v<version>` release |
| Windows | `Ext.Web.Windows`, `Ext.System.Windows` and `Ext.Audio.Windows` from the `ext-windows-v<version>` release |

Pin one version and check the SHA-256 of a downloaded file. Names here were
checked against iOS 0.5.0, macOS 0.7.0, Android 0.5.0 and Windows 0.4.0. Read the
pinned version's source before using a call it might not have.

## Rules for every feature

1. The app asks for each operating-system permission when the user starts the
   feature, and shows that it is running.
2. The app decides what is approved. Keep each grant as narrow as the feature:
   one web view, one site, one direction of sound.
3. Credentials from Cymonkey are short-lived. Keep them out of URLs, logs, files
   and source control.
4. Losing the connection, the permission or the grant stops the feature. Never
   keep capturing after that, and never fall back to a wider scope.
5. Report only what works now. When a permission is missing, leave the capability
   out.

## Check the work

Build for the real platform and test the refusals as well as the success: permission
denied, grant revoked, page navigated away, connection lost. A build or a simulator
run does not show that capture works, so say which device the feature ran on.
