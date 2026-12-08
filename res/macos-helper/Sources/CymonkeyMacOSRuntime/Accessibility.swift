import ApplicationServices
import AppKit
import CryptoKit
import ExtSystem
import Foundation

public struct AccessibilitySurface: Codable, Equatable, Sendable {
    public let id: String
    public let bundleId: String
    public let processId: Int32
    public let label: String?
}

public struct AccessibilityElementDescription: Codable, Equatable, Sendable {
    public let id: String
    public let surfaceId: String
    public let role: String?
    public let title: String?
    public let identifier: String?
    public let actions: [String]
    public let settableAttributes: [String]
    public let bounds: NativeBounds?
    public let attributes: [String: JSONValue]?

    public init(id: String, surfaceId: String, role: String?, title: String?, identifier: String?, actions: [String], settableAttributes: [String], bounds: NativeBounds? = nil, attributes: [String: JSONValue]? = nil) {
        self.id = id; self.surfaceId = surfaceId; self.role = role; self.title = title
        self.identifier = identifier; self.actions = actions; self.settableAttributes = settableAttributes
        self.bounds = bounds; self.attributes = attributes
    }
}

public protocol AccessibilityProviding: Sendable {
    var authorized: Bool { get }
    func surfaces() -> [AccessibilitySurface]
    func query(surfaceId: String, selector: [String: JSONValue]) throws -> [AccessibilityElementDescription]
    func perform(surfaceId: String, elementId: String, action: String) throws
    func setAttribute(surfaceId: String, elementId: String, attribute: String, value: JSONValue) throws
}

@MainActor
public final class SystemAccessibilityProvider: ObservationProviding, AttributeReading {
    private struct Observation {
        let id: String
        let target: NativeTargetReference
        let expires: UInt64
        let native: ScopedAccessibilityObservation
        let handles: [String: AccessibilityElementHandle]
    }

    private nonisolated let policy: AccessibilityPolicy
    private let producerID = UUID().uuidString.lowercased()
    private var observations: [Observation] = []

    public nonisolated init(policy: AccessibilityPolicy) {
        self.policy = policy
        if policy.promptForAccessibilityConsent {
            _ = AXIsProcessTrustedWithOptions([
                kAXTrustedCheckOptionPrompt.takeUnretainedValue() as String: true,
            ] as CFDictionary)
        }
    }

    public nonisolated var authorized: Bool { AXIsProcessTrusted() }

    public nonisolated func surfaces() -> [AccessibilitySurface] {
        policy.allowedBundleIds.flatMap { bundleID in
            NSRunningApplication.runningApplications(withBundleIdentifier: bundleID).map { application in
                AccessibilitySurface(
                    id: "macos:\(bundleID):\(application.processIdentifier)",
                    bundleId: bundleID,
                    processId: application.processIdentifier,
                    label: application.localizedName
                )
            }
        }.sorted { $0.id < $1.id }
    }

    public nonisolated func query(surfaceId: String, selector: [String: JSONValue]) throws -> [AccessibilityElementDescription] {
        try observe(surfaceId: surfaceId, selector: selector).elements
    }

    public nonisolated func observe(surfaceId: String, selector: [String: JSONValue]) throws -> NativeObservation {
        try onMain { try observeSelectedSurface(surfaceId, selector: selector) }
    }

    private func observeSelectedSurface(_ surfaceID: String, selector: [String: JSONValue]) throws -> NativeObservation {
        try requireAuthorization()
        let surface = try requireSurface(surfaceID)
        let allowedKeys: Set<String> = ["role", "title", "identifier", "limit", "windowId"]
        guard Set(selector.keys).isSubset(of: allowedKeys) else {
            throw RuntimeError.invalidRequest("unsupported Accessibility selector")
        }
        for key in ["role", "title", "identifier", "windowId"] {
            if let value = selector[key], value.stringValue == nil {
                throw RuntimeError.invalidRequest("selector must use string values")
            }
        }
        let requestedLimit = selector["limit"].flatMap(numberValue) ?? Double(policy.maxResults)
        guard requestedLimit.isFinite, requestedLimit.rounded() == requestedLimit,
              requestedLimit >= 1, requestedLimit <= 500 else {
            throw RuntimeError.invalidRequest("invalid query limit")
        }
        let limit = min(policy.maxResults, Int(requestedLimit))
        let appScope = try applicationScope(surface)
        let windowID = selector["windowId"]?.stringValue
        let scope: AccessibilityScope
        if let windowID {
            scope = try AccessibilityScope(
                pid: appScope.pid, processStartID: appScope.processStartID,
                window: compatibilityWindow(windowID, in: appScope)
            )
        } else {
            scope = appScope
        }
        let native = try translatingAccessibilityErrors {
            let options = try AccessibilityOptions(
                maxElements: 5_000, maxDepth: policy.maxDepth, includeText: true, timeout: 2
            )
            return try SystemAccessibilityObserver(options: options).observe(scope: scope)
        }

        let matching = native.elements.lazy.filter { element in
            [("role", "AXRole"), ("title", "AXTitle"), ("identifier", "AXIdentifier")].allSatisfy { key, attribute in
                guard let expected = selector[key]?.stringValue else { return true }
                return element.attributes[attribute]?.stringValue == expected
            }
        }.prefix(limit)
        var handles: [String: AccessibilityElementHandle] = [:]
        var results: [AccessibilityElementDescription] = []
        for element in matching {
            let id = UUID().uuidString.lowercased()
            handles[id] = element.handle
            results.append(describe(element, id: id, surfaceID: surfaceID))
        }
        let observed = Date()
        let now = DispatchTime.now().uptimeNanoseconds
        let expires = now + 15_000_000_000
        let target = NativeTargetReference(
            surfaceId: surfaceID, producerId: producerID,
            processGeneration: scope.processStartID, windowId: windowID
        )
        let id = UUID().uuidString.lowercased()
        retain(Observation(id: id, target: target, expires: expires, native: native, handles: handles), now: now)
        let limitReached = results.count == limit
        return NativeObservation(
            id: id, target: target, observedAt: native.status.observedAt ?? nativeTimestamp(observed),
            expiresAt: nativeTimestamp(observed.addingTimeInterval(15)), coordinateSpace: "screen-points",
            completeness: limitReached ? "partial" : native.status.state,
            reason: limitReached ? "result limit reached" : native.status.detail,
            visited: native.elements.count, elements: results
        )
    }

    public nonisolated func validateObservation(id: String, target: NativeTargetReference) throws {
        try onMain {
            guard let observation = currentObservation(id), observation.target == target else {
                throw RuntimeError.staleReference("observation is expired or foreign")
            }
            let surface = try requireSurface(target.surfaceId)
            guard try applicationScope(surface).processStartID == target.processGeneration else {
                throw RuntimeError.staleReference("observed process changed")
            }
            if target.windowId != nil, let root = observation.native.elements.first {
                // Ext revalidates the exact native window before reading even its root.
                _ = try translatingAccessibilityErrors {
                    try observation.native.read(element: root.handle, attribute: "AXRole")
                }
            }
        }
    }

    public nonisolated func validateElement(observationId: String, elementId: String) throws {
        try onMain {
            guard currentObservation(observationId)?.handles[elementId] != nil else {
                throw RuntimeError.staleReference("element does not belong to the observation")
            }
        }
    }

    public nonisolated func perform(surfaceId: String, elementId: String, action: String) throws {
        try onMain {
            try requireAuthorization()
            guard action.hasPrefix("AX"), !action.contains("\n") else {
                throw RuntimeError.invalidRequest("invalid Accessibility action")
            }
            let (native, handle) = try resolve(surfaceId: surfaceId, elementId: elementId)
            try translatingAccessibilityErrors(unsupported: .denied("Accessibility action is not supported by the element")) {
                try native.perform(element: handle, action: action)
            }
        }
    }

    public nonisolated func setAttribute(surfaceId: String, elementId: String, attribute: String, value: JSONValue) throws {
        try onMain {
            try requireAuthorization()
            guard policy.allowedWritableAttributes.contains(attribute) else {
                throw RuntimeError.denied("Accessibility attribute is not allowlisted")
            }
            let (native, handle) = try resolve(surfaceId: surfaceId, elementId: elementId)
            let typed = try attributeValue(value, attribute: attribute)
            try translatingAccessibilityErrors(unsupported: .denied("Accessibility attribute is not settable")) {
                try native.set(element: handle, attribute: attribute, value: typed)
            }
        }
    }

    public nonisolated func readAttribute(surfaceId: String, elementId: String, attribute: String) throws -> JSONValue? {
        try onMain {
            try requireAuthorization()
            guard policy.allowedWritableAttributes.contains(attribute) else {
                throw RuntimeError.denied("attribute readback is not allowlisted")
            }
            let (native, handle) = try resolve(surfaceId: surfaceId, elementId: elementId)
            return try translatingAccessibilityErrors {
                try native.read(element: handle, attribute: attribute)?.wireValue
            }
        }
    }

    // Keep the synchronous provider interface while retaining Ext handles on its main actor.
    private nonisolated func onMain<T: Sendable>(_ operation: @MainActor () throws -> T) rethrows -> T {
        if Thread.isMainThread { return try MainActor.assumeIsolated(operation) }
        return try DispatchQueue.main.sync(execute: operation)
    }

    private func requireAuthorization() throws {
        guard authorized else { throw RuntimeError.unavailable("Accessibility consent is not granted") }
    }

    private func requireSurface(_ id: String) throws -> AccessibilitySurface {
        guard let surface = surfaces().first(where: { $0.id == id }) else {
            throw RuntimeError.staleReference("application surface is unavailable or stale")
        }
        return surface
    }

    private func applicationScope(_ surface: AccessibilitySurface) throws -> AccessibilityScope {
        let scope = try translatingAccessibilityErrors { try AccessibilityScope.application(pid: Int(surface.processId)) }
        guard let application = NSRunningApplication(processIdentifier: surface.processId),
              !application.isTerminated, application.bundleIdentifier == surface.bundleId else {
            throw RuntimeError.staleReference("application surface no longer belongs to the selected app")
        }
        return scope
    }

    private func resolve(surfaceId: String, elementId: String) throws -> (ScopedAccessibilityObservation, AccessibilityElementHandle) {
        let surface = try requireSurface(surfaceId)
        discardExpired()
        guard let observation = observations.first(where: { $0.target.surfaceId == surfaceId && $0.handles[elementId] != nil }),
              let handle = observation.handles[elementId],
              try applicationScope(surface).processStartID == observation.target.processGeneration else {
            throw RuntimeError.staleReference("Accessibility element reference is unavailable or stale")
        }
        return (observation.native, handle)
    }

    private func currentObservation(_ id: String) -> Observation? {
        discardExpired()
        return observations.first(where: { $0.id == id })
    }

    private func discardExpired(now: UInt64 = DispatchTime.now().uptimeNanoseconds) {
        observations.removeAll { $0.expires <= now }
    }

    private func retain(_ observation: Observation, now: UInt64) {
        discardExpired(now: now)
        var nodes = observations.reduce(observation.native.elements.count) { $0 + $1.native.elements.count }
        var handles = observations.reduce(observation.handles.count) { $0 + $1.handles.count }
        // Ext retains the entire bounded tree, including elements excluded by the selector.
        while !observations.isEmpty &&
                (observations.count >= 128 || handles > policy.maxResults * 20 || nodes > 20_000) {
            let evicted = observations.removeFirst()
            nodes -= evicted.native.elements.count
            handles -= evicted.handles.count
        }
        observations.append(observation)
    }

    private func compatibilityWindow(_ windowID: String, in scope: AccessibilityScope) throws -> WindowInfo {
        guard let number = CGWindowID(windowID), number != kCGNullWindowID,
              let windows = CGWindowListCopyWindowInfo(.optionIncludingWindow, number) as? [[String: Any]],
              let info = windows.first(where: {
                  ($0[kCGWindowNumber as String] as? NSNumber)?.uint32Value == number &&
                  ($0[kCGWindowOwnerPID as String] as? NSNumber)?.intValue == scope.pid
              }),
              let bounds = info[kCGWindowBounds as String] as? [String: Any],
              let rect = CGRect(dictionaryRepresentation: bounds as CFDictionary),
              let x = Int(exactly: rect.origin.x.rounded(.towardZero)),
              let y = Int(exactly: rect.origin.y.rounded(.towardZero)),
              let width = Int(exactly: rect.width.rounded(.towardZero)),
              let height = Int(exactly: rect.height.rounded(.towardZero)) else {
            throw RuntimeError.staleReference("exact window is unavailable")
        }
        // Translate the protocol's decimal CGWindowID to the window identity used
        // by the pinned Ext distribution. Ext checks the current AX window itself.
        let identity = ["window", String(scope.pid), scope.processStartID, String(number)].joined(separator: "\0")
        let digest = SHA256.hash(data: Data(identity.utf8)).prefix(12)
        let id = "window:" + digest.map { String(format: "%02x", $0) }.joined()
        return WindowInfo(id: id, pid: scope.pid, processStartID: scope.processStartID,
                          bounds: SurfaceBounds(x: x, y: y, width: width, height: height),
                          onScreen: (info[kCGWindowIsOnscreen as String] as? NSNumber)?.boolValue ?? false)
    }

    private func describe(_ element: ScopedAccessibilityElement, id: String, surfaceID: String) -> AccessibilityElementDescription {
        let attributes = element.attributes
        let bounds: NativeBounds?
        if case .point(let x, let y) = attributes["AXPosition"],
           case .size(let width, let height) = attributes["AXSize"],
           x.isFinite, y.isFinite, width.isFinite, height.isFinite {
            bounds = NativeBounds(x: x, y: y, width: width, height: height)
        } else {
            bounds = nil
        }
        var visible: [String: JSONValue] = [:]
        for name in ["AXValue", "AXEnabled", "AXFocused", "AXSelected", "AXPosition", "AXSize", "AXSelectedTextRange"] {
            visible[name] = attributes[name]?.wireValue
        }
        return AccessibilityElementDescription(
            id: id, surfaceId: surfaceID, role: attributes["AXRole"]?.stringValue,
            title: attributes["AXTitle"]?.stringValue, identifier: attributes["AXIdentifier"]?.stringValue,
            actions: element.actions,
            settableAttributes: policy.allowedWritableAttributes.filter(element.writableAttributes.contains).sorted(),
            bounds: bounds, attributes: visible
        )
    }
}

private func translatingAccessibilityErrors<T>(
    unsupported: RuntimeError = .unavailable("Accessibility scope or attribute is unavailable"),
    _ operation: () throws -> T
) throws -> T {
    do {
        return try operation()
    } catch let error as AccessibilityControlError {
        switch error {
        case .invalidInput: throw RuntimeError.invalidRequest("invalid Accessibility input")
        case .permissionDenied: throw RuntimeError.unavailable("Accessibility consent is not granted")
        case .staleReference: throw RuntimeError.staleReference("Accessibility target or element is stale")
        case .outOfScope: throw RuntimeError.denied("Accessibility element is outside its observed scope")
        case .unsupported: throw unsupported
        case .nativeFailure: throw RuntimeError.nativeFailure("Accessibility operation failed")
        }
    } catch let error as AccessibilityObservationError {
        switch error {
        case .invalidLimit: throw RuntimeError.invalidRequest("invalid Accessibility observation limit")
        case .timeout: throw RuntimeError.unavailable("Accessibility read budget exceeded")
        case .canceled: throw RuntimeError.unavailable("Accessibility operation was canceled")
        }
    }
}

private extension AccessibilityAttributeValue {
    var stringValue: String? {
        guard case .string(let value) = self else { return nil }
        return value
    }

    var wireValue: JSONValue? {
        switch self {
        case .string(let value): return value.utf8.count <= 16_384 ? .string(value) : nil
        case .boolean(let value): return .bool(value)
        case .number(let value): return .number(value)
        case .point(let x, let y):
            guard x.isFinite, y.isFinite else { return nil }
            return .object(["x": .number(x), "y": .number(y)])
        case .size(let width, let height):
            guard width.isFinite, height.isFinite else { return nil }
            return .object(["width": .number(width), "height": .number(height)])
        case .range(let location, let length):
            guard location >= 0, length >= 0 else { return nil }
            return .object(["location": .number(Double(location)), "length": .number(Double(length))])
        }
    }
}

private func attributeValue(_ value: JSONValue, attribute: String) throws -> AccessibilityAttributeValue {
    switch value {
    case .string(let text): return .string(text)
    case .bool(let flag): return .boolean(flag)
    case .number(let number): return .number(number)
    case .object(let fields):
        guard fields.count == 2 else { break }
        switch attribute {
        case "AXPosition":
            if case .number(let x) = fields["x"], case .number(let y) = fields["y"] {
                return .point(x: x, y: y)
            }
        case "AXSize":
            if case .number(let width) = fields["width"], case .number(let height) = fields["height"] {
                return .size(width: width, height: height)
            }
        case "AXSelectedTextRange":
            if case .number(let offset) = fields["location"], case .number(let count) = fields["length"],
               let location = Int(exactly: offset), let length = Int(exactly: count) {
                return .range(location: location, length: length)
            }
        default: break
        }
    default: break
    }
    throw RuntimeError.invalidRequest("unsupported Accessibility attribute value")
}

private func numberValue(_ value: JSONValue) -> Double? {
    guard case .number(let decoded) = value else { return nil }
    return decoded
}
