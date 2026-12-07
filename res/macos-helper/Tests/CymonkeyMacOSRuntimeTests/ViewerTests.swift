import ExtSystem
import Foundation
import XCTest
@testable import CymonkeyMacOSRuntime

final class ViewerTests: XCTestCase {
    @MainActor
    func testDiscoveryFiltersBundleAndProcessGeneration() async throws {
        let driver = FakeViewerWindowDriver()
        driver.windowsOnScreen.append(contentsOf: [
            viewerWindow(id: "window:unapproved", pid: 43, generation: "43:1"),
            viewerWindow(id: "window:restarted", generation: "42:0"),
        ])
        let viewer = makeViewer(driver)
        XCTAssertEqual(viewer.surfaces().map(\.id), ["macos-viewer:window:one"])
        do {
            _ = try await viewer.capture(surfaceId: "macos-viewer:window:unapproved")
            XCTFail("unapproved window captured")
        } catch {
            XCTAssertEqual((error as? RuntimeError)?.code, "stale_reference")
        }
        XCTAssertTrue(driver.captured.isEmpty)
    }

    @MainActor
    func testRuntimeReturnsReceiptWhenExtReceivesTheSelectedWindow() async throws {
        let driver = FakeViewerWindowDriver()
        let viewer = makeViewer(driver)
        let runtime = try CymonkeyRuntime(configuration: HelperConfiguration(allowedBundleIds: ["com.example.Allowed"]), viewer: viewer)
        let surface = try XCTUnwrap(viewer.surfaces().first)
        let request = ControlRequest(id: 1, method: "act", params: .object([
            "name": .string("display.capture"), "input": .object(["surfaceId": .string(surface.id)]),
        ]))
        let response = await runtime.handle(request)
        XCTAssertNil(response.error)
        let capture = try XCTUnwrap(response.result?.objectValue)
        let captureID = try XCTUnwrap(capture["captureId"]?.stringValue)
        XCTAssertNotNil(capture["sha256"]?.stringValue)
        XCTAssertEqual(capture["coordinateSpace"]?.stringValue, "window-local-pixels")
        XCTAssertEqual(driver.captured, [viewerWindow()])
        XCTAssertEqual(driver.captureLimits?.maxBytes, 2 * 1024 * 1024)

        let input: [String: JSONValue] = [
            "surfaceId": .string(surface.id), "captureId": .string(captureID),
            "x": .number(19), "y": .number(23),
        ]
        let dispatched = await runtime.handle(ControlRequest(id: 2, method: "act", params: .object([
            "name": .string("pointer.click"), "input": .object(input),
        ])))
        XCTAssertNil(dispatched.error)
        XCTAssertEqual(dispatched.result?.objectValue?["target"], capture["target"])
        XCTAssertEqual(dispatched.result?.objectValue?["observationId"], .string(captureID))
        XCTAssertEqual(dispatched.result?.objectValue?["dispatch"], .string("dispatched"))
        XCTAssertEqual(driver.inputCalls.first?.window, viewerWindow())
        XCTAssertEqual(driver.inputCalls.first?.action, .click(x: 9, y: 11, button: "left"))
    }

    @MainActor
    func testStaleWrongWindowAndOutOfBoundsReceiptsDoNotDispatch() async throws {
        let driver = FakeViewerWindowDriver()
        let viewer = makeViewer(driver)
        let surface = try XCTUnwrap(viewer.surfaces().first)
        let capture = try await viewer.capture(surfaceId: surface.id)
        let id = try XCTUnwrap(capture.captureId)
        XCTAssertThrowsError(try viewer.input(surfaceId: "macos-viewer:window:other", captureId: id, action: .press("enter")))
        XCTAssertThrowsError(try viewer.input(surfaceId: surface.id, captureId: id, action: .move(x: 40, y: 0)))
        driver.windowsOnScreen = [viewerWindow(x: 5)]
        XCTAssertThrowsError(try viewer.input(surfaceId: surface.id, captureId: id, action: .press("enter"))) {
            XCTAssertEqual(($0 as? RuntimeError)?.code, "stale_reference")
        }
        driver.windowsOnScreen = [viewerWindow()]
        driver.uptime += 15_000_000_000
        XCTAssertThrowsError(try viewer.input(surfaceId: surface.id, captureId: id, action: .press("enter"))) {
            XCTAssertEqual(($0 as? RuntimeError)?.code, "stale_reference")
        }
        XCTAssertTrue(driver.inputCalls.isEmpty)
    }

    @MainActor
    func testCaptureDoesNotReturnPixelsAfterWindowChangesDuringAwait() async throws {
        let driver = FakeViewerWindowDriver()
        let viewer = makeViewer(driver)
        driver.duringCapture = { driver.windowsOnScreen = [viewerWindow(generation: "42:2")] }
        defer { driver.duringCapture = nil }
        do {
            _ = try await viewer.capture(surfaceId: "macos-viewer:window:one")
            XCTFail("capture leaked pixels after a process restart")
        } catch {
            XCTAssertEqual((error as? RuntimeError)?.code, "stale_reference")
        }
    }

    @MainActor
    func testInputNeedsBothGrantsAndAUsableCaptureBackend() async throws {
        let driver = FakeViewerWindowDriver()
        let viewer = makeViewer(driver)
        driver.screenConsent = false
        XCTAssertFalse(viewer.captureAuthorized)
        XCTAssertFalse(viewer.inputAuthorized)
        driver.screenConsent = true
        driver.accessibilityConsent = false
        XCTAssertTrue(viewer.captureAuthorized)
        XCTAssertFalse(viewer.inputAuthorized)
        driver.accessibilityConsent = true
        driver.supportsCapture = false
        XCTAssertFalse(viewer.captureAuthorized)
        XCTAssertFalse(viewer.inputAuthorized)
        XCTAssertEqual(viewer.surfaces().count, 1)
    }

    @MainActor
    func testFocusAmbiguityAndKeyboardPolicyDenyBeforeDriver() async throws {
        let driver = FakeViewerWindowDriver()
        let viewer = makeViewer(driver, blockedKeys: ["DELETE"], maxTextLength: 2)
        let surface = try XCTUnwrap(viewer.surfaces().first)
        let capture = try await viewer.capture(surfaceId: surface.id)
        let id = try XCTUnwrap(capture.captureId)
        XCTAssertThrowsError(try viewer.input(surfaceId: surface.id, captureId: id, action: .press("backspace")))
        XCTAssertThrowsError(try viewer.input(surfaceId: surface.id, captureId: id, action: .type("abc")))
        driver.windowsOnScreen.append(viewerWindow(id: "window:other"))
        XCTAssertThrowsError(try viewer.input(surfaceId: surface.id, captureId: id, action: .press("enter"))) {
            XCTAssertEqual(($0 as? RuntimeError)?.code, "denied")
        }
        XCTAssertTrue(driver.inputCalls.isEmpty)
    }

    @MainActor
    func testNativeInputRefusalDoesNotReturnADispatchReceipt() async throws {
        let driver = FakeViewerWindowDriver()
        let viewer = makeViewer(driver)
        let runtime = try CymonkeyRuntime(configuration: HelperConfiguration(allowedBundleIds: ["com.example.Allowed"]), viewer: viewer)
        let surface = try XCTUnwrap(viewer.surfaces().first)
        let capture = try await viewer.capture(surfaceId: surface.id)
        let captureID = try XCTUnwrap(capture.captureId)
        let refusals: [(SurfaceControlError, String)] = [(.notFocused, "denied"), (.unsupported, "unavailable")]
        for (index, (nativeError, code)) in refusals.enumerated() {
            driver.inputFailure = nativeError
            let response = await runtime.handle(ControlRequest(id: UInt64(index + 1), method: "act", params: .object([
                "name": .string("pointer.click"),
                "input": .object([
                    "surfaceId": .string(surface.id), "captureId": .string(captureID), "x": .number(1), "y": .number(1),
                ]),
            ])))
            XCTAssertEqual(response.error?.code, code)
            XCTAssertNil(response.result)
        }
        XCTAssertTrue(driver.inputCalls.isEmpty)
    }

    @MainActor
    private func makeViewer(_ driver: FakeViewerWindowDriver, blockedKeys: [String] = [], maxTextLength: Int = 0) -> SystemViewerProvider {
        SystemViewerProvider(
            allowedBundleIDs: ["com.example.Allowed"],
            policy: ViewerPolicy(enabled: true, allowCapture: true, allowInput: true, maxTextLength: maxTextLength, blockedKeys: blockedKeys),
            driver: driver,
            identity: { pid in
                pid == 42 ? ("com.example.Allowed", "42:1", "Fixture") : ("com.example.Unapproved", "43:1", "Other")
            },
            permissions: { (driver.screenConsent, driver.accessibilityConsent) },
            monotonicTime: { driver.uptime }
        )
    }
}

private func viewerWindow(id: String = "window:one", pid: Int = 42, generation: String = "42:1", x: Int = 1) -> WindowInfo {
    WindowInfo(id: id, pid: pid, processStartID: generation,
               bounds: SurfaceBounds(x: x, y: 2, width: 20, height: 30), onScreen: true)
}

@MainActor
private final class FakeViewerWindowDriver: ViewerWindowDriving {
    var supportsCapture = true
    var screenConsent = true
    var accessibilityConsent = true
    var uptime: UInt64 = 1
    var windowsOnScreen = [viewerWindow()]
    var duringCapture: (() -> Void)?
    var captured: [WindowInfo] = []
    var captureLimits: SurfaceCaptureOptions?
    var inputCalls: [(window: WindowInfo, action: ViewerInput)] = []
    var inputFailure: SurfaceControlError?

    func windows() throws -> [WindowInfo] { windowsOnScreen }

    func capture(_ window: WindowInfo, options: SurfaceCaptureOptions) async throws -> SurfaceCapture {
        captured.append(window)
        captureLimits = options
        await Task.yield()
        duringCapture?()
        return SurfaceCapture(format: "image/png", width: 40, height: 60, data: Data([1, 2, 3]))
    }

    func input(_ action: ViewerInput, window: WindowInfo) throws {
        if let inputFailure { throw inputFailure }
        inputCalls.append((window, action))
    }
}
