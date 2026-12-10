import AppKit
import CoreGraphics
import Foundation

// Keep a bounded trace of moves delivered to this fixture's monitor or views.
fileprivate struct MoveHistory {
    private(set) var count = 0
    private(set) var recent: [[String: Any]] = []

    mutating func record(_ event: NSEvent) {
        count += 1
        var observation: [String: Any] = [
            "sequence": count, "windowNumber": event.windowNumber, "timestamp": event.timestamp,
            "localX": event.locationInWindow.x, "localY": event.locationInWindow.y,
        ]
        if let cgEvent = event.cgEvent {
            observation["hasCGEvent"] = true
            observation["sourcePID"] = cgEvent.getIntegerValueField(.eventSourceUnixProcessID)
            observation["screenX"] = cgEvent.location.x
            observation["screenY"] = cgEvent.location.y
        }
        recent.append(observation)
        if recent.count > 16 { recent.removeFirst() }
    }
}

final class MarkedPanel: NSView {
    let marker: NSRect
    private(set) var hits = 0
    private(set) var clicks = 0
    fileprivate private(set) var moves = MoveHistory()
    private(set) var lastX = 0.0
    private(set) var lastY = 0.0
    init(frame: NSRect, markerX: CGFloat = 53, markerY: CGFloat = 41) {
        self.marker = NSRect(x: markerX, y: markerY, width: 18, height: 18)
        super.init(frame: frame)
    }

    required init?(coder: NSCoder) { return nil }

    override var isFlipped: Bool { true }
    override var acceptsFirstResponder: Bool { true }
    override func acceptsFirstMouse(for event: NSEvent?) -> Bool { true }

    override func draw(_ dirtyRect: NSRect) {
        NSColor(srgbRed: 0.1, green: 0.15, blue: 0.2, alpha: 1).setFill()
        bounds.fill()
        NSColor(srgbRed: 1, green: 0, blue: 1, alpha: 1).setFill()
        marker.fill()
    }

    override func mouseDown(with event: NSEvent) {
        let p = convert(event.locationInWindow, from: nil)
        clicks += 1
        if marker.contains(p) { hits += 1 }
        lastX = p.x
        lastY = p.y
    }

    override func mouseMoved(with event: NSEvent) { moves.record(event) }
}

@MainActor final class AccessibilityPanel: NSView {
    private let name: String
    private let field: NSTextField
    private var button: NSButton?
    private var replacedButtons: [NSButton] = []
    private(set) var markerPanel: MarkedPanel?
    private(set) var presses = 0
    var text: String { field.stringValue }

    init(frame: NSRect, name: String, withMarker: Bool = false) {
        self.name = name
        self.field = NSTextField(string: "Initial " + name)
        super.init(frame: frame)
        if withMarker {
            let panel = MarkedPanel(frame: bounds, markerX: name == "A" ? 53 : 142, markerY: 108)
            panel.autoresizingMask = [.width, .height]
            markerPanel = panel
            addSubview(panel)
        }
        field.frame = NSRect(x: 16, y: 58, width: 180, height: 24)
        field.setAccessibilityIdentifier("fixture.field." + name)
        addSubview(field)
        replaceButton()
    }

    required init?(coder: NSCoder) { return nil }

    func replaceButton() {
        let next = NSButton(title: "Press " + name, target: self, action: #selector(press))
        next.frame = NSRect(x: 16, y: 100, width: 100, height: 26)
        next.setAccessibilityIdentifier("fixture.button." + name)
        if let button {
            // Keep the original object alive after removal so the test checks
            // tree membership independently of the object's lifetime.
            replacedButtons.append(button)
            replaceSubview(button, with: next)
        } else {
            addSubview(next)
        }
        button = next
    }

    @objc private func press() { presses += 1 }
}

@MainActor final class Fixture: NSObject, NSApplicationDelegate {
    let accessibilityMode: Bool
    let extWindowMode: Bool
    var windows: [NSWindow] = []
    var pointerEvents = 0
    private var pointerMoves = MoveHistory()
    var keyboardEvents = 0
    var keyboardEventsByWindow: [Int: Int] = [:]
    var lastPointer: [String: Any] = [:]
    var monitor: Any?

    init(accessibilityMode: Bool, extWindowMode: Bool) {
        self.accessibilityMode = accessibilityMode
        self.extWindowMode = extWindowMode
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        guard let screen = NSScreen.main else { exit(2) }
        let visible = screen.visibleFrame
        for (i, label) in ["A", "B"].enumerated() {
            // Identical geometry makes an exact window ID necessary for the
            // Accessibility test even when both windows belong to one app.
            let offset = accessibilityMode ? 0 : i
            let window = NSWindow(contentRect: NSRect(x: visible.minX + 35 + CGFloat(offset * 300),
                                                       y: visible.midY - 80, width: CGFloat(230 + 15 * offset), height: 150),
                                  styleMask: [.titled, .closable], backing: .buffered, defer: false)
            window.title = "Cymonkey Viewer Fixture " + label
            window.isReleasedWhenClosed = false
            if accessibilityMode {
                let panel = AccessibilityPanel(frame: window.contentLayoutRect, name: label, withMarker: extWindowMode)
                window.contentView = panel
                if let marker = panel.markerPanel {
                    window.acceptsMouseMovedEvents = true
                    window.makeFirstResponder(marker)
                }
            } else {
                window.contentView = MarkedPanel(frame: window.contentLayoutRect)
            }
            window.orderFront(nil)
            windows.append(window)
        }
        // The fixture configures and measures only its own ephemeral windows.
        NSApp.activate(ignoringOtherApps: true)
        windows[0].makeKeyAndOrderFront(nil)
        var events: NSEvent.EventTypeMask = [.leftMouseDown, .leftMouseUp, .keyDown, .keyUp]
        if extWindowMode { events.insert(.mouseMoved) }
        monitor = NSEvent.addLocalMonitorForEvents(matching: events) { [weak self] event in
            if event.type == .mouseMoved {
                self?.pointerMoves.record(event)
                return event
            }
            if event.type == .keyDown || event.type == .keyUp {
                self?.keyboardEvents += 1
                self?.keyboardEventsByWindow[event.windowNumber, default: 0] += 1
                return event
            }
            self?.pointerEvents += 1
            self?.lastPointer = [
                "type": Int(event.type.rawValue), "windowNumber": event.windowNumber,
                "x": event.locationInWindow.x, "y": event.locationInWindow.y,
            ]
            return event
        }
        DispatchQueue.global().async {
            while let command = readLine() {
                DispatchQueue.main.async { self.command(command) }
            }
            DispatchQueue.main.async { NSApp.terminate(nil) }
        }
    }

    func command(_ command: String) {
        switch command {
        case "focusA":
            NSApp.unhide(nil)
            NSApp.activate(ignoringOtherApps: true)
            windows[0].makeKeyAndOrderFront(nil)
        case "focusB":
            windows[1].makeKeyAndOrderFront(nil)
        case "nudgeB":
            let b = windows[1]
            b.setFrameOrigin(NSPoint(x: b.frame.minX + 45, y: b.frame.minY))
            b.makeKeyAndOrderFront(nil)
        case "moveA":
            let a = windows[0]
            a.setFrameOrigin(NSPoint(x: a.frame.minX + 29, y: a.frame.minY - 17))
            a.makeKeyAndOrderFront(nil)
        case "replaceButtonA":
            guard let panel = windows[0].contentView as? AccessibilityPanel else { exit(3) }
            panel.replaceButton()
        case "state":
            break
        default:
            exit(3)
        }
        let pid = ProcessInfo.processInfo.processIdentifier
        let generation = NSRunningApplication.current.launchDate.map {
            "\(pid):" + String(format: "%.6f", $0.timeIntervalSince1970)
        } ?? ""
        let onScreen = extWindowMode ? CGWindowListCopyWindowInfo(
            [.optionOnScreenOnly, .excludeDesktopElements], kCGNullWindowID
        ) as? [[String: Any]] : nil
        let state: [[String: Any]] = windows.map { window in
            let serverWindow = onScreen?.first {
                ($0[kCGWindowNumber as String] as? NSNumber)?.intValue == window.windowNumber
            }
            let serverBounds = serverWindow?[kCGWindowBounds as String] as? [String: NSNumber]
            let accessibility = window.contentView as? AccessibilityPanel
            let panel = window.contentView as? MarkedPanel ?? accessibility?.markerPanel
            return [
                "x": Int(window.frame.minX), "y": Int(window.frame.minY),
                "width": Int(window.frame.width), "height": Int(window.frame.height),
                "pid": pid, "windowNumber": window.windowNumber, "processGeneration": generation,
                "scale": window.backingScaleFactor, "focused": window.isKeyWindow,
                "appActive": NSApp.isActive, "windowVisible": window.isVisible,
                "mainWindow": window.isMainWindow,
                "windowServerVisible": window.occlusionState.contains(.visible),
                "serverObserved": serverBounds != nil,
                "serverX": serverBounds?["X"]?.intValue ?? 0, "serverY": serverBounds?["Y"]?.intValue ?? 0,
                "clicks": panel?.clicks ?? 0, "hits": panel?.hits ?? 0, "lastX": panel?.lastX ?? 0, "lastY": panel?.lastY ?? 0,
                "pointerEvents": pointerEvents, "lastPointer": lastPointer,
                "pointerMoves": panel?.moves.count ?? 0, "processPointerMoves": pointerMoves.count,
                "recentPointerMoves": panel?.moves.recent ?? [], "recentProcessPointerMoves": pointerMoves.recent,
                "keyboardEvents": keyboardEventsByWindow[window.windowNumber, default: 0],
                "processKeyboardEvents": keyboardEvents,
                "accessibilityPresses": accessibility?.presses ?? 0, "accessibilityText": accessibility?.text ?? "",
            ]
        }
        guard let data = try? JSONSerialization.data(withJSONObject: state) else { exit(4) }
        print(String(decoding: data, as: UTF8.self))
        fflush(stdout)
    }
}

@main struct ViewerFixtureMain {
    @MainActor static func main() {
        let app = NSApplication.shared
        let extWindowMode = CommandLine.arguments.contains("--ext-window")
        let accessibilityMode = extWindowMode || CommandLine.arguments.contains("--accessibility")
        if CommandLine.arguments.contains("--launch-owned-fixture") {
            launchOwnedFixture(mode: extWindowMode ? "--ext-window" : accessibilityMode ? "--accessibility" : nil)
            return
        }
        let fixture = Fixture(accessibilityMode: accessibilityMode, extWindowMode: extWindowMode)
        let socket = Bundle.main.bundleURL.deletingLastPathComponent().appendingPathComponent("fixture.sock").path
        guard attachSocket(path: socket) else { exit(6) }
        app.delegate = fixture
        app.setActivationPolicy(.regular)
        app.run()
    }

    // Normal foreground LaunchServices launch for this test-owned app.
    // A hidden launch can't exercise WindowServer capture or focus.
    @MainActor static func launchOwnedFixture(mode: String?) {
        let url = Bundle.main.bundleURL
        let options = NSWorkspace.OpenConfiguration()
        options.activates = true
        options.createsNewApplicationInstance = true
        options.addsToRecentItems = false
        options.allowsRunningApplicationSubstitution = false
        if let mode { options.arguments = [mode] }
        var result: Result<NSRunningApplication, any Error>?
        NSWorkspace.shared.openApplication(at: url, configuration: options) { app, error in
            DispatchQueue.main.async {
                if let app { result = .success(app) }
                else { result = .failure(error ?? CocoaError(.fileNoSuchFile)) }
            }
        }
        let deadline = Date().addingTimeInterval(5)
        while result == nil, Date() < deadline {
            RunLoop.main.run(until: .now.addingTimeInterval(0.05))
        }
        switch result {
        case .success(let running):
            print("Launched test fixture via LaunchServices: pid=\(running.processIdentifier) processIdentity=\(running.launchDate != nil)")
        case .failure(let error):
            fputs("Could not launch the disposable fixture: \(error)\n", stderr)
            exit(7)
        case nil:
            fputs("LaunchServices did not finish launching the fixture\n", stderr)
            exit(7)
        }
    }

    static func attachSocket(path: String) -> Bool {
        let fd = Darwin.socket(AF_UNIX, SOCK_STREAM, 0)
        var address = sockaddr_un()
        address.sun_family = sa_family_t(AF_UNIX)
        let maxLength = MemoryLayout.size(ofValue: address.sun_path)
        let octets = Array(path.utf8)
        guard fd >= 0, octets.count < maxLength else { return false }
        defer { close(fd) }
        address.sun_len = UInt8(MemoryLayout<sockaddr_un>.size)
        withUnsafeMutableBytes(of: &address.sun_path) { buffer in
            buffer.copyBytes(from: octets)
        }
        let connected = withUnsafePointer(to: &address) { pointer in
            pointer.withMemoryRebound(to: sockaddr.self, capacity: 1) {
                Darwin.connect(fd, $0, socklen_t(MemoryLayout<sockaddr_un>.size))
            }
        }
        return connected == 0 && dup2(fd, STDIN_FILENO) >= 0 && dup2(fd, STDOUT_FILENO) >= 0
    }
}
