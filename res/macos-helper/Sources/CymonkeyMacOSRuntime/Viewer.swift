import AppKit
import CoreGraphics
import ExtSystem
import Foundation
import CryptoKit

public struct ViewerSurface: Codable, Equatable, Sendable {
    public let id: String
    public let processId: Int32
    public let windowId: String
    public let label: String?
    public let x: Int
    public let y: Int
    public let width: Int
    public let height: Int
}

public struct ViewerCapture: Codable, Equatable, Sendable {
    public let format: String
    public let width: Int
    public let height: Int
    public let base64Data: String
    public let captureId: String?
    public let target: NativeTargetReference?
    public let observedAt: String?
    public let expiresAt: String?
    public let sha256: String?
    public let coordinateSpace: String?
    public init(format: String, width: Int, height: Int, base64Data: String, captureId: String? = nil, target: NativeTargetReference? = nil, observedAt: String? = nil, expiresAt: String? = nil, sha256: String? = nil, coordinateSpace: String? = nil) {
        self.format = format; self.width = width; self.height = height; self.base64Data = base64Data
        self.captureId = captureId; self.target = target; self.observedAt = observedAt; self.expiresAt = expiresAt
        self.sha256 = sha256; self.coordinateSpace = coordinateSpace
    }
}

public enum ViewerInput: Equatable, Sendable {
    case move(x: Int, y: Int)
    case click(x: Int, y: Int, button: String)
    case drag(startX: Int, startY: Int, endX: Int, endY: Int)
    case scroll(x: Int, y: Int, deltaY: Int)
    case type(String)
    case press(String)
}

@MainActor
public protocol ViewerProviding: Sendable {
    var captureAuthorized: Bool { get }
    var inputAuthorized: Bool { get }
    func surfaces() -> [ViewerSurface]
    func capture(surfaceId: String) async throws -> ViewerCapture
    func input(surfaceId: String, captureId: String, action: ViewerInput) throws -> NativeTargetReference
}

// The SDK driver receives only a checked window and already-local coordinates.
// It has no Cymonkey policy, attachment, or receipt state.
@MainActor
protocol ViewerWindowDriving: Sendable {
    var supportsCapture: Bool { get }
    func windows() throws -> [WindowInfo]
    func capture(_ window: WindowInfo, options: SurfaceCaptureOptions) async throws -> SurfaceCapture
    func input(_ action: ViewerInput, window: WindowInfo) throws
}

@MainActor
private final class ExtViewerWindowDriver: ViewerWindowDriving {
    private lazy var observer = SystemSurfaceObserver()
    private lazy var controller = SystemSurfaceController(options: try! SurfaceControlOptions(maxTextLength: 1_000_000))

    nonisolated init() {}

    var supportsCapture: Bool {
        if #available(macOS 14.0, *) { return true }
        return false
    }

    func windows() throws -> [WindowInfo] { try observer.observe().windows }

    func capture(_ window: WindowInfo, options: SurfaceCaptureOptions) async throws -> SurfaceCapture {
        guard #available(macOS 14.0, *) else { throw RuntimeError.unavailable("viewer capture requires macOS 14 or newer") }
        return try await controller.capture(window: window, options: options)
    }

    func input(_ action: ViewerInput, window: WindowInfo) throws {
        switch action {
        case .move(let x, let y):
            try controller.move(window: window, x: x, y: y)
        case .click(let x, let y, let button):
            guard let button = SurfacePointerButton(rawValue: button) else { throw SurfaceControlError.invalidInput }
            try controller.click(window: window, x: x, y: y, button: button)
        case .drag(let startX, let startY, let endX, let endY):
            try controller.drag(window: window, from: SurfacePoint(x: startX, y: startY), to: SurfacePoint(x: endX, y: endY))
        case .scroll(let x, let y, let deltaY):
            try controller.scroll(window: window, x: x, y: y, deltaY: deltaY)
        case .type(let value):
            try controller.type(window: window, text: value)
        case .press(let key):
            try controller.press(window: window, key: key)
        }
    }
}

@MainActor
public final class SystemViewerProvider: ViewerProviding {
    typealias ProcessIdentity = (bundleID: String, generation: String, label: String?)
    typealias Permissions = (capture: Bool, input: Bool)

    private struct Capture {
        let target: NativeTargetReference
        let window: WindowInfo
        let expires: UInt64
        let width: Int
        let height: Int
    }

    private static let maxPixels = 16_777_216
    private static let maxBytes = 2 * 1024 * 1024
    private let allowedBundleIDs: Set<String>
    private let policy: ViewerPolicy
    private let driver: ViewerWindowDriving
    private let identity: @MainActor @Sendable (Int32) -> ProcessIdentity?
    private let permissions: @MainActor @Sendable () -> Permissions
    private let monotonicTime: @MainActor @Sendable () -> UInt64
    private let producerID = UUID().uuidString.lowercased()
    private var captures: [String: Capture] = [:]

    public nonisolated convenience init(allowedBundleIDs: [String], policy: ViewerPolicy) {
        self.init(allowedBundleIDs: allowedBundleIDs, policy: policy, driver: ExtViewerWindowDriver(),
                  identity: { pid in
                      guard let app = NSRunningApplication(processIdentifier: pid), !app.isTerminated,
                            let bundle = app.bundleIdentifier, let launch = app.launchDate else { return nil }
                      let generation = "\(pid):\(String(format: "%.6f", launch.timeIntervalSince1970))"
                      return (bundle, generation, app.localizedName)
                  }, permissions: {
                      let os = SystemPermissionObserver.observe()
                      return (os.screenRecording.state == "ready", os.accessibility.state == "ready")
                  })
        if #available(macOS 14.0, *), policy.enabled && policy.promptForScreenCaptureConsent && policy.allowCapture {
            _ = CGRequestScreenCaptureAccess()
        }
    }

    nonisolated init(allowedBundleIDs: [String], policy: ViewerPolicy, driver: ViewerWindowDriving,
                     identity: @escaping @MainActor @Sendable (Int32) -> ProcessIdentity?,
                     permissions: @escaping @MainActor @Sendable () -> Permissions,
                     monotonicTime: @escaping @MainActor @Sendable () -> UInt64 = { DispatchTime.now().uptimeNanoseconds }) {
        self.allowedBundleIDs = Set(allowedBundleIDs)
        self.policy = policy
        self.driver = driver
        self.identity = identity
        self.permissions = permissions
        self.monotonicTime = monotonicTime
    }

    public var captureAuthorized: Bool {
        policy.enabled && policy.allowCapture && driver.supportsCapture && permissions().capture
    }

    public var inputAuthorized: Bool {
        // Input needs both independent OS grants: a fresh capture is mandatory.
        guard policy.enabled && policy.allowCapture && policy.allowInput && driver.supportsCapture else { return false }
        let os = permissions()
        return os.capture && os.input
    }

    public func surfaces() -> [ViewerSurface] {
        guard policy.enabled, let windows = try? driver.windows() else { return [] }
        return windows.compactMap { window in
            guard let app = allowedIdentity(window) else { return nil }
            let b = window.bounds
            return ViewerSurface(id: surfaceID(window), processId: Int32(window.pid), windowId: window.id,
                                 label: app.label, x: b.x, y: b.y, width: b.width, height: b.height)
        }.sorted { $0.id < $1.id }
    }

    public func capture(surfaceId: String) async throws -> ViewerCapture {
        guard captureAuthorized else { throw RuntimeError.unavailable("viewer capture is not supported or Screen Recording is not granted") }
        let window = try requireWindow(surfaceId)
        let options = try SurfaceCaptureOptions(maxPixels: Self.maxPixels, maxBytes: Self.maxBytes)
        let image: SurfaceCapture
        do { image = try await driver.capture(window, options: options) }
        catch let error as SurfaceControlError { throw mapControlError(error) }
        guard !Task.isCancelled else { throw RuntimeError.nativeFailure("native viewer capture was canceled") }
        guard try requireWindow(surfaceId) == window else { throw RuntimeError.staleReference("capture target changed") }
        guard captureAuthorized else { throw RuntimeError.unavailable("Screen Recording is no longer granted") }
        guard image.format == "image/png", image.width > 0, image.height > 0,
              image.width <= Self.maxPixels / image.height, !image.data.isEmpty, image.data.count <= Self.maxBytes else {
            throw RuntimeError.denied("capture exceeds viewer limits or is not a PNG")
        }
        let now = Date(), uptime = monotonicTime(), id = UUID().uuidString.lowercased()
        let target = NativeTargetReference(surfaceId: surfaceId, producerId: producerID, processGeneration: window.processStartID, windowId: window.id)
        captures = captures.filter { $0.value.expires > uptime }
        if captures.count >= 128 { captures.removeAll() }
        captures[id] = Capture(target: target, window: window, expires: uptime + 15_000_000_000, width: image.width, height: image.height)
        return ViewerCapture(format: image.format, width: image.width, height: image.height,
                             base64Data: image.data.base64EncodedString(), captureId: id, target: target,
                             observedAt: nativeTimestamp(now), expiresAt: nativeTimestamp(now.addingTimeInterval(15)),
                             sha256: SHA256.hash(data: image.data).map { String(format: "%02x", $0) }.joined(),
                             coordinateSpace: "window-local-pixels")
    }

    public func input(surfaceId: String, captureId: String, action: ViewerInput) throws -> NativeTargetReference {
        guard inputAuthorized else { throw RuntimeError.unavailable("viewer input needs Screen Recording and Accessibility consent") }
        guard let capture = captures[captureId], capture.target.surfaceId == surfaceId,
              capture.expires > monotonicTime() else { throw RuntimeError.staleReference("capture target is expired or does not match") }
        // Keep validation and dispatch on one actor without suspension. Ext
        // also revalidates the exact observed window and its current focus.
        _ = try requireWindow(surfaceId, matching: capture.window, forInput: true)
        let mapped = try localInput(action, capture: capture)
        do { try driver.input(mapped, window: capture.window) }
        catch let error as SurfaceControlError { throw mapControlError(error) }
        return capture.target
    }

    private func localInput(_ action: ViewerInput, capture: Capture) throws -> ViewerInput {
        func point(_ x: Int, _ y: Int) throws -> (Int, Int) {
            guard x >= 0, y >= 0, x < capture.width, y < capture.height else {
                throw RuntimeError.denied("coordinates exceed captured image")
            }
            let b = capture.window.bounds
            return (Int(floor(Double(x) * Double(b.width) / Double(capture.width))),
                    Int(floor(Double(y) * Double(b.height) / Double(capture.height))))
        }

        switch action {
        case .move(let x, let y):
            let (x, y) = try point(x, y)
            return .move(x: x, y: y)
        case .click(let x, let y, let button):
            let (x, y) = try point(x, y)
            return .click(x: x, y: y, button: button.isEmpty ? "left" : button.lowercased())
        case .drag(let startX, let startY, let endX, let endY):
            let (sx, sy) = try point(startX, startY), (ex, ey) = try point(endX, endY)
            return .drag(startX: sx, startY: sy, endX: ex, endY: ey)
        case .scroll(let x, let y, let deltaY):
            let (x, y) = try point(x, y)
            return .scroll(x: x, y: y, deltaY: deltaY)
        case .type(let text):
            let limit = policy.maxTextLength == 0 ? 1_000_000 : policy.maxTextLength
            guard text.count <= limit else { throw RuntimeError.denied("keyboard text exceeds viewer policy") }
            return .type(text)
        case .press(let key):
            let normalized = normalizeKey(key)
            guard !policy.blockedKeys.map(normalizeKey).contains(normalized) else { throw RuntimeError.denied("key is blocked by viewer policy") }
            guard ["enter", "tab", "escape", "space", "left", "right", "down", "up", "backspace"].contains(normalized) else {
                throw RuntimeError.invalidRequest("unsupported keyboard key")
            }
            return .press(normalized)
        }
    }

    // Cymonkey's existing "delete" action means backspace, not forward delete.
    private func normalizeKey(_ key: String) -> String {
        let name = key.lowercased().trimmingCharacters(in: .whitespacesAndNewlines)
        return name == "delete" ? "backspace" : name
    }

    private func allowedIdentity(_ window: WindowInfo) -> ProcessIdentity? {
        guard window.onScreen, window.bounds.width > 0, window.bounds.height > 0,
              let pid = Int32(exactly: window.pid), let app = identity(pid),
              allowedBundleIDs.contains(app.bundleID), app.generation == window.processStartID else { return nil }
        return app
    }

    private func surfaceID(_ window: WindowInfo) -> String { "macos-viewer:\(window.id)" }

    private func requireWindow(_ id: String, matching expected: WindowInfo? = nil, forInput: Bool = false) throws -> WindowInfo {
        let windows: [WindowInfo]
        do { windows = try driver.windows() }
        catch { throw RuntimeError.nativeFailure("native window discovery failed") }
        let matches = windows.filter { surfaceID($0) == id }
        guard matches.count == 1, let window = matches.first, allowedIdentity(window) != nil,
              expected == nil || expected == window else { throw RuntimeError.staleReference("viewer surface is unavailable or stale") }
        // Ext's focus check uses AX bounds. Do not post to the PID when two
        // discovered windows could satisfy that same check.
        if forInput && windows.contains(where: { other in
            guard other.id != window.id, other.pid == window.pid, other.onScreen else { return false }
            let a = other.bounds, b = window.bounds
            return abs(Double(a.x) - Double(b.x)) < 2 && abs(Double(a.y) - Double(b.y)) < 2
                && abs(Double(a.width) - Double(b.width)) < 2 && abs(Double(a.height) - Double(b.height)) < 2
        }) {
            throw RuntimeError.denied("selected window focus cannot be distinguished")
        }
        return window
    }

    private func mapControlError(_ error: SurfaceControlError) -> RuntimeError {
        switch error {
        case .invalidLimit, .invalidInput: return .invalidRequest("invalid viewer input")
        case .permissionDenied: return .unavailable("native viewer permission is unavailable")
        case .staleReference: return .staleReference("viewer target changed before native dispatch")
        case .notFocused: return .denied("selected window does not have the required focus")
        case .captureTooLarge: return .denied("capture exceeds viewer limits")
        case .unsupported: return .unavailable("native input to the selected window is unsupported")
        case .nativeFailure, .timeout, .canceled: return .nativeFailure("native viewer operation did not complete")
        }
    }
}
