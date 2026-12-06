// swift-tools-version: 5.10
import PackageDescription

let package = Package(
    name: "CymonkeyMacOSHelper",
    platforms: [.macOS(.v13)],
    products: [
        .executable(name: "cymonkey-device-audio", targets: ["CymonkeyDeviceAudio"]),
        .library(name: "CymonkeyMacOSRuntime", targets: ["CymonkeyMacOSRuntime"]),
        .library(name: "MacOSWebViewScripts", targets: ["MacOSWebViewScripts"]),
        .executable(name: "cymonkey-macos-helper", targets: ["CymonkeyMacOSHelper"]),
    ],
    dependencies: [
        .package(url: "https://github.com/webong/ext.git", revision: "ebf75f16dcf4b3cd9a8468f6a06fd46debbce4df"),
    ],
    targets: [
        .executableTarget(name: "CymonkeyDeviceAudio", dependencies: [
            "CymonkeyMacOSRuntime",
            .product(name: "ExtAudio", package: "ext"),
            .product(name: "ExtSystem", package: "ext"),
        ]),
        .target(name: "CymonkeyMacOSRuntime", dependencies: [
            .product(name: "ExtClipboard", package: "ext"),
            .product(name: "ExtSystem", package: "ext"),
        ]),
        .target(name: "MacOSWebViewScripts", dependencies: [
            .product(name: "ExtWebKit", package: "ext"),
        ]),
        .executableTarget(
            name: "CymonkeyMacOSHelper",
            dependencies: ["CymonkeyMacOSRuntime"]
        ),
        .testTarget(
            name: "CymonkeyMacOSRuntimeTests",
            dependencies: ["CymonkeyMacOSRuntime"]
        ),
        .testTarget(
            name: "MacOSWebViewScriptsTests",
            dependencies: ["MacOSWebViewScripts"]
        ),
    ]
)
