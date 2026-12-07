import AppKit
import Foundation

public actor CymonkeyRuntime {
    private let configuration: HelperConfiguration
    private let appleEvents: AppleEventSending
    private let accessibility: AccessibilityProviding?
    private let viewer: ViewerProviding?
    private let clipboard: SystemClipboardProvider?
    private var events: [SemanticEvent] = []
    private var sequence: UInt64 = 0

    public init(
        configuration: HelperConfiguration,
        appleEvents: AppleEventSending = SystemAppleEventSender(),
        accessibility: AccessibilityProviding? = nil,
        viewer: ViewerProviding? = nil
    ) throws {
        try configuration.validate()
        self.configuration = configuration
        self.appleEvents = appleEvents
        self.clipboard = try configuration.clipboard.map { try SystemClipboardProvider(policy: $0) }
        if let accessibility {
            self.accessibility = accessibility
        } else if let policy = configuration.accessibility {
            self.accessibility = SystemAccessibilityProvider(policy: policy)
        } else {
            self.accessibility = nil
        }
        if let viewer {
            self.viewer = viewer
        } else if let policy = configuration.viewer, policy.enabled {
            self.viewer = SystemViewerProvider(allowedBundleIDs: configuration.allowedBundleIds, policy: policy)
        } else {
            self.viewer = nil
        }
    }

    public func handle(_ request: ControlRequest) async -> ControlResponse {
        do {
            let result: JSONValue
            switch request.method {
            case "hello": result = hello()
            case "capabilities": result = try await encodeToJSON(capabilities())
            case "describe": result = await describe()
            case "act": result = try await act(request.params)
            case "events": result = try readEvents(request.params)
            default: throw RuntimeError.invalidRequest("unsupported Cymonkey method")
            }
            return ControlResponse(id: request.id, result: result)
        } catch let error as RuntimeError {
            return ControlResponse(id: request.id, error: ControlError(code: error.code, message: error.description))
        } catch {
            return ControlResponse(id: request.id, error: ControlError(code: "internal", message: "native helper operation failed"))
        }
    }

    public func capabilities() async -> [Capability] {
        var result: [Capability] = []
        if !configuration.appleEventCommands.isEmpty {
            result.append(Capability(
                name: "app.command.list",
                description: "List owner-allowlisted application commands.",
                driver: "macos-apple-events",
                effect: "read",
                required: ["surfaceId"]
            ))
            result.append(Capability(
                name: "app.command.describe",
                description: "Describe one owner-allowlisted application command.",
                driver: "macos-apple-events",
                effect: "read",
                required: ["surfaceId", "command"]
            ))
            result.append(Capability(
                name: "app.command.invoke",
                description: "Invoke one typed, owner-allowlisted Apple Event command.",
                driver: "macos-apple-events",
                effect: "external",
                required: ["surfaceId", "command"],
                additionalProperties: true
            ))
        }
        if let accessibility, accessibility.authorized {
            if accessibility is ObservationProviding {
                result.append(Capability(name: "ui.observe", description: "Read a fresh bounded Accessibility observation with target identity and completeness.", driver: "macos-accessibility", effect: "read", required: ["surfaceId", "selector"]))
            }
            result.append(Capability(
                name: "ui.query",
                description: "Query a bounded Accessibility subtree in one allowlisted application.",
                driver: "macos-accessibility",
                effect: "read",
                required: ["surfaceId", "selector"]
            ))
            result.append(Capability(
                name: "ui.action.invoke",
                description: "Invoke an action reported by an attachment-scoped Accessibility element.",
                driver: "macos-accessibility",
                effect: "write",
                required: ["surfaceId", "elementId", "action"],
                additionalProperties: true
            ))
            if !(configuration.accessibility?.allowedWritableAttributes.isEmpty ?? true) {
                result.append(Capability(
                    name: "ui.attribute.set",
                    description: "Set an allowlisted attribute reported settable by an Accessibility element.",
                    driver: "macos-accessibility",
                    effect: "write",
                    required: ["surfaceId", "elementId", "attribute", "value"],
                    additionalProperties: true
                ))
            }
        }
        if viewer != nil {
            result.append(Capability(name: "display.describe", description: "Describe an allowlisted desktop viewer surface.", driver: "macos-viewer", effect: "read", required: ["surfaceId"], runtime: "macos-viewer"))
        }
        if let viewer, await viewer.captureAuthorized {
            result.append(Capability(name: "display.capture", description: "Capture an allowlisted desktop viewer surface.", driver: "macos-viewer", effect: "read", required: ["surfaceId"], runtime: "macos-viewer"))
        }
        if let viewer, await viewer.inputAuthorized {
            for name in ["pointer.move", "pointer.click", "pointer.drag", "pointer.scroll", "keyboard.type", "keyboard.press"] {
                result.append(Capability(name: name, description: "Inject policy-bounded input into an allowlisted viewer surface.", driver: "macos-viewer", effect: "write", required: ["surfaceId", "captureId"], additionalProperties: true, runtime: "macos-viewer"))
            }
        }
        if let policy = configuration.clipboard {
            if policy.allowRead { result.append(Capability(name: "clipboard.read", description: "Read a complete bounded clipboard snapshot.", driver: "macos-clipboard", effect: "read", required: ["resourceId", "maxBytes"])) }
            if policy.allowWrite { result.append(Capability(name: "clipboard.write", description: "Conditionally replace clipboard contents at the supplied generation.", driver: "macos-clipboard", effect: "write", required: ["resourceId", "maxBytes", "expectedGeneration", "items"])) }
        }
        return result.sorted { $0.name < $1.name }
    }

    private func hello() -> JSONValue {
        var drivers: [JSONValue] = []
        if !configuration.appleEventCommands.isEmpty { drivers.append(.string("macos-apple-events")) }
        if accessibility != nil { drivers.append(.string("macos-accessibility")) }
        if viewer != nil { drivers.append(.string("macos-viewer")) }
        if clipboard != nil { drivers.append(.string("macos-clipboard")) }
        var runtimes: [JSONValue] = [.string("macos-app")]
        if viewer != nil { runtimes.append(.string("macos-viewer")) }
        return .object([
            "protocolVersion": .string(cymonkeyProtocolVersion),
            "implementation": .object([
                "name": .string("jangolova-cymonkey-macos-helper"),
                "version": .string("0.1.0"),
            ]),
            "domains": .array([.string("viewer")]),
            "runtimes": .array(runtimes),
            "drivers": .array(drivers),
            "features": .array([.string("events.cursor"), .string("consent.negotiated")]),
        ])
    }

    private func describe() async -> JSONValue {
        var surfaces = runningSurfaces().map { surface in
            JSONValue.object([
                "id": .string(surface.id),
                "domain": .string("viewer"),
                "runtime": .string("macos-app"),
                "kind": .string("window"),
                "label": surface.label.map(JSONValue.string) ?? .null,
                "properties": .object([
                    "bundleId": .string(surface.bundleId),
                    "processId": .number(Double(surface.processId)),
                ]),
            ])
        }
        if let viewer {
            surfaces.append(contentsOf: (await viewer.surfaces()).map { surface in
                .object([
                    "id": .string(surface.id), "domain": .string("viewer"), "runtime": .string("macos-viewer"), "kind": .string("viewport"),
                    "label": surface.label.map(JSONValue.string) ?? .null,
                    "properties": .object(["processId": .number(Double(surface.processId)), "windowId": .string(surface.windowId), "x": .number(Double(surface.x)), "y": .number(Double(surface.y)), "width": .number(Double(surface.width)), "height": .number(Double(surface.height))]),
                ])
            })
        }
        return .object([
            "revision": .string(surfaceRevision(surfaces: runningSurfaces())),
            "surfaces": .array(surfaces),
            "augmentations": .array([]),
            "consent": .object([
                "accessibility": .string(accessibility?.authorized == true ? "granted" : "unavailable"),
                "automation": .string("per-command"),
                "screenCapture": .string(await viewer?.captureAuthorized == true ? "granted" : "unavailable"),
            ]),
        ])
    }

    private func act(_ params: JSONValue) async throws -> JSONValue {
        let action = try decode(ActionRequest.self, from: params)
        guard let input = action.input.objectValue else {
            throw RuntimeError.invalidRequest("Cymonkey action input must be an object")
        }
        if input["observationId"] != nil {
            guard ["ui.action.invoke", "ui.attribute.set"].contains(action.name),
                  let observer = accessibility as? ObservationProviding,
                  let targetValue = input["target"] else { throw RuntimeError.invalidRequest("observation-bound action is unsupported") }
            let target = try decode(NativeTargetReference.self, from: targetValue)
            guard target.surfaceId == (try requiredString(input, "surfaceId")) else { throw RuntimeError.denied("observed surface differs from action target") }
            let observationID = try requiredString(input, "observationId")
            try observer.validateObservation(id: observationID, target: target)
            try observer.validateElement(observationId: observationID, elementId: requiredString(input, "elementId"))
        }
        let result: JSONValue
        switch action.name {
        case "clipboard.read", "clipboard.write":
            guard let clipboard, try requiredString(input, "resourceId") == "general" else { throw RuntimeError.denied("clipboard resource is unavailable") }
            let limit = try requiredInt(input, "maxBytes")
            if action.name == "clipboard.read" { result = try encodeToJSON(clipboard.read(maxBytes: limit)) }
            else {
                guard let itemValues = input["items"] else { throw RuntimeError.invalidRequest("clipboard items are required") }
                let items = try decode([ClipboardItem].self, from: itemValues)
                result = try encodeToJSON(clipboard.write(expectedGeneration: requiredString(input, "expectedGeneration"), items: items, maxBytes: limit))
            }
        case "app.command.list":
            let bundleID = try bundleIDForSurface(requiredString(input, "surfaceId"))
            result = .array(commands(bundleID: bundleID).map { .string($0.name) })
        case "app.command.describe":
            let command = try requireCommand(input)
            result = describeCommand(command)
        case "app.command.invoke":
            let command = try requireCommand(input)
            result = try appleEvents.invoke(command: command, input: input)
            publish("app.command.invoked", driver: "macos-apple-events", data: .object([
                "bundleId": .string(command.bundleId), "command": .string(command.name),
            ]))
        case "ui.observe":
            guard let observer = accessibility as? ObservationProviding else { throw RuntimeError.unavailable("snapshot observation is unavailable") }
            let surfaceID = try requiredString(input, "surfaceId")
            guard let selector = input["selector"]?.objectValue else { throw RuntimeError.invalidRequest("ui.observe selector must be an object") }
            result = try encodeToJSON(observer.observe(surfaceId: surfaceID, selector: selector))
        case "ui.query":
            guard let accessibility else { throw RuntimeError.unavailable("Accessibility backend is unavailable") }
            let surfaceID = try requiredString(input, "surfaceId")
            guard let selector = input["selector"]?.objectValue else {
                throw RuntimeError.invalidRequest("ui.query selector must be an object")
            }
            result = try encodeToJSON(accessibility.query(surfaceId: surfaceID, selector: selector))
        case "ui.action.invoke":
            guard let accessibility else { throw RuntimeError.unavailable("Accessibility backend is unavailable") }
            let surfaceID = try requiredString(input, "surfaceId")
            let elementID = try requiredString(input, "elementId")
            let nativeAction = try requiredString(input, "action")
            try accessibility.perform(surfaceId: surfaceID, elementId: elementID, action: nativeAction)
            result = .object(["ok": .bool(true)])
            publish("ui.action.invoked", driver: "macos-accessibility", data: .object([
                "surfaceId": .string(surfaceID), "elementId": .string(elementID), "action": .string(nativeAction),
            ]))
        case "ui.attribute.set":
            guard let accessibility else { throw RuntimeError.unavailable("Accessibility backend is unavailable") }
            let surfaceID = try requiredString(input, "surfaceId")
            let elementID = try requiredString(input, "elementId")
            let attribute = try requiredString(input, "attribute")
            guard let value = input["value"] else { throw RuntimeError.invalidRequest("value is required") }
            try accessibility.setAttribute(surfaceId: surfaceID, elementId: elementID, attribute: attribute, value: value)
            // Readback describes current native state, not settled geometry or
            // permission to retry a mutation. Unavailable readback stays unknown.
            let readback = try? (accessibility as? AttributeReading)?.readAttribute(surfaceId: surfaceID, elementId: elementID, attribute: attribute)
            result = .object(["ok": .bool(true), "readback": readback ?? .null, "readbackState": .string(readback == nil ? "unknown" : (readback == value ? "matches" : "differs"))])
            publish("ui.attribute.updated", driver: "macos-accessibility", data: .object([
                "surfaceId": .string(surfaceID), "elementId": .string(elementID), "attribute": .string(attribute),
            ]))
        case "display.describe":
            guard let viewer else { throw RuntimeError.unavailable("viewer backend is unavailable") }
            let surfaceID = try requiredString(input, "surfaceId")
            guard let surface = (await viewer.surfaces()).first(where: { $0.id == surfaceID }) else {
                throw RuntimeError.staleReference("viewer surface is unavailable or stale")
            }
            result = .object(["surfaceId": .string(surface.id), "width": .number(Double(surface.width)), "height": .number(Double(surface.height)), "coordinateSpace": .string("window-local")])
        case "display.capture":
            guard let viewer else { throw RuntimeError.unavailable("viewer backend is unavailable") }
            result = try await encodeToJSON(viewer.capture(surfaceId: requiredString(input, "surfaceId")))
        case "pointer.move", "pointer.click", "pointer.drag", "pointer.scroll", "keyboard.type", "keyboard.press":
            guard let viewer else { throw RuntimeError.unavailable("viewer backend is unavailable") }
            let surfaceID = try requiredString(input, "surfaceId")
            let captureID = try requiredString(input, "captureId")
            let target = try await viewer.input(surfaceId: surfaceID, captureId: captureID, action: viewerInput(action.name, input))
            return .object(["id": .string(UUID().uuidString.lowercased()), "action": .string(action.name),
                            "target": try encodeToJSON(target), "observationId": .string(captureID),
                            "dispatch": .string("dispatched"), "verification": .string("unknown"),
                            "occurredAt": .string(nativeTimestamp(Date())), "output": .object(["ok": .bool(true)])])
        default:
            throw RuntimeError.denied("Cymonkey capability was not advertised")
        }
        if let observationID = input["observationId"]?.stringValue, let target = input["target"] {
            return .object(["id": .string(UUID().uuidString.lowercased()), "action": .string(action.name), "target": target, "observationId": .string(observationID), "dispatch": .string("dispatched"), "verification": .string("unknown"), "occurredAt": .string(nativeTimestamp(Date())), "output": result])
        }
        return result
    }

    private func readEvents(_ params: JSONValue) throws -> JSONValue {
        let input = params.objectValue ?? [:]
        let after = input["after"]?.stringValue.flatMap(UInt64.init) ?? 0
        let requestedLimit = input["limit"].flatMap { value -> Int? in
            guard case .number(let number) = value else { return nil }
            return Int(number)
        } ?? 100
        let limit = max(1, min(500, requestedLimit))
        let selected = events.filter { UInt64($0.id) ?? 0 > after }.prefix(limit)
        return .object([
            "events": (try? encodeToJSON(Array(selected))) ?? .array([]),
            "cursor": .string(selected.last?.id ?? String(after)),
        ])
    }

    private func publish(_ type: String, driver: String, data: JSONValue) {
        sequence += 1
        events.append(SemanticEvent(
            id: String(sequence), type: type,
            occurredAt: ISO8601DateFormatter().string(from: Date()),
            domain: "viewer", runtime: "macos-app", driver: driver, data: data
        ))
        if events.count > 1_000 { events.removeFirst(events.count - 1_000) }
    }

    private func runningSurfaces() -> [AccessibilitySurface] {
        let configured = Set(configuration.allowedBundleIds)
        var result = accessibility?.surfaces() ?? []
        let existing = Set(result.map(\.id))
        for bundleID in configured {
            for application in NSRunningApplication.runningApplications(withBundleIdentifier: bundleID) {
                let candidate = AccessibilitySurface(
                    id: "macos:\(bundleID):\(application.processIdentifier)",
                    bundleId: bundleID,
                    processId: application.processIdentifier,
                    label: application.localizedName
                )
                if !existing.contains(candidate.id) { result.append(candidate) }
            }
        }
        return result.sorted { $0.id < $1.id }
    }

    private func surfaceRevision(surfaces: [AccessibilitySurface]) -> String {
        surfaces.map(\.id).joined(separator: "|")
    }

    private func commands(bundleID: String) -> [AppleEventCommand] {
        configuration.appleEventCommands.filter { $0.bundleId == bundleID }.sorted { $0.name < $1.name }
    }

    private func describeCommand(_ command: AppleEventCommand) -> JSONValue {
        .object([
            "name": .string(command.name),
            "bundleId": .string(command.bundleId),
            "inputs": .array(command.parameters.map { parameter in
                .object([
                    "name": .string(parameter.input),
                    "type": .string(parameter.type.rawValue),
                    "required": .bool(parameter.required),
                ])
            }),
        ])
    }

    private func requireCommand(_ input: [String: JSONValue]) throws -> AppleEventCommand {
        let bundleID = try bundleIDForSurface(requiredString(input, "surfaceId"))
        let name = try requiredString(input, "command")
        guard let command = commands(bundleID: bundleID).first(where: { $0.name == name }) else {
            throw RuntimeError.denied("Apple Event command is not allowlisted for the surface")
        }
        return command
    }

    private func bundleIDForSurface(_ surfaceID: String) throws -> String {
        guard runningSurfaces().contains(where: { $0.id == surfaceID }),
              let bundleID = configuration.allowedBundleIds.first(where: { surfaceID.hasPrefix("macos:\($0):") }) else {
            throw RuntimeError.staleReference("application surface is unavailable or stale")
        }
        return bundleID
    }
}

private func viewerInput(_ name: String, _ input: [String: JSONValue]) throws -> ViewerInput {
    switch name {
    case "pointer.move":
        return try .move(x: requiredInt(input, "x"), y: requiredInt(input, "y"))
    case "pointer.click":
        let button = input["button"]?.stringValue
        guard input["button"] == nil || button != nil else { throw RuntimeError.invalidRequest("button must be a string") }
        return try .click(x: requiredInt(input, "x"), y: requiredInt(input, "y"), button: button ?? "left")
    case "pointer.drag":
        return try .drag(startX: requiredInt(input, "startX"), startY: requiredInt(input, "startY"),
                         endX: requiredInt(input, "endX"), endY: requiredInt(input, "endY"))
    case "pointer.scroll":
        return try .scroll(x: requiredInt(input, "x"), y: requiredInt(input, "y"), deltaY: requiredInt(input, "deltaY"))
    case "keyboard.type":
        return try .type(requiredString(input, "text"))
    case "keyboard.press":
        return try .press(requiredString(input, "key"))
    default:
        throw RuntimeError.denied("unsupported viewer input")
    }
}

private func requiredString(_ input: [String: JSONValue], _ name: String) throws -> String {
    guard let value = input[name]?.stringValue, !value.isEmpty else {
        throw RuntimeError.invalidRequest("\(name) is required")
    }
    return value
}

private func requiredInt(_ input: [String: JSONValue], _ name: String) throws -> Int {
    guard case .number(let value) = input[name], value.isFinite, value.rounded() == value, value >= Double(Int.min), value < Double(Int.max) else {
        throw RuntimeError.invalidRequest("\(name) must be an integer")
    }
    return Int(value)
}

private func encodeToJSON<T: Encodable>(_ value: T) throws -> JSONValue {
    let data = try JSONEncoder().encode(value)
    return try JSONDecoder().decode(JSONValue.self, from: data)
}

private func decode<T: Decodable>(_ type: T.Type, from value: JSONValue) throws -> T {
    let data = try JSONEncoder().encode(value)
    return try JSONDecoder().decode(type, from: data)
}
