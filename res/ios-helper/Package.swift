// swift-tools-version: 5.10
import PackageDescription

let package = Package(
    name: "CymonkeyIOSHelper",
    platforms: [.iOS(.v15)],
    products: [.library(name: "CymonkeyIOSHelper", targets: ["CymonkeyIOSHelper"])],
    dependencies: [
        .package(url: "https://github.com/webong/ext.git", exact: "0.4.0"),
    ],
    targets: [
        .target(name: "CymonkeyIOSHelper", dependencies: [
            .product(name: "ExtAudio", package: "ext"),
            .product(name: "ExtSystem", package: "ext"),
            .product(name: "ExtWebKit", package: "ext"),
        ]),
        .testTarget(name: "CymonkeyIOSHelperTests", dependencies: ["CymonkeyIOSHelper"]),
    ]
)
