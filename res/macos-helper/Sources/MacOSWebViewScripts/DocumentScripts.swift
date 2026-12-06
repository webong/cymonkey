import ExtWeb
import ExtWebKit
import Foundation
import WebKit

public enum DocumentScriptTiming: Sendable {
    case documentStart
    case documentEnd

    var metadata: String {
        switch self {
        case .documentStart: return "document-start"
        case .documentEnd: return "document-end"
        }
    }
}

public struct InstalledDocumentScript: Equatable, Sendable {
    public let id: String
    public let origins: [String]
    public let timing: DocumentScriptTiming
    public let forMainFrameOnly: Bool
}

public enum DocumentScriptError: Error, Equatable {
    case invalidID
    case duplicateID
    case emptySource
    case invalidOrigin
}

/// Maps approved Cymonkey source to ext's profiled registration on a caller-owned view.
/// The host must pass the view's exclusive content controller: WebKit cannot
/// determine whether another view shares that controller.
@MainActor
public final class MacOSWebViewScriptInstaller {
    private let attachment: AttachedWebView
    private var records: [String: UserscriptRecord] = [:]
    private var descriptions: [String: InstalledDocumentScript] = [:]

    public init(webView: WKWebView, exclusiveScriptController: WKUserContentController) {
        attachment = AttachedWebView(webView, target: "cymonkey-macos",
                                     exclusiveScriptController: exclusiveScriptController)
    }

    public var installedScripts: [InstalledDocumentScript] {
        descriptions.values.sorted { $0.id < $1.id }
    }

    /// The host reviews source, origin, stage, and frame scope before calling.
    /// An unsupported profile fails before ext alters native registrations.
    @discardableResult
    public func installApprovedScript(
        id: String,
        source: String,
        allowedOrigins: [URL],
        timing: DocumentScriptTiming,
        forMainFrameOnly: Bool = true
    ) throws -> InstalledDocumentScript {
        guard id.range(of: #"^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$"#, options: .regularExpression) != nil else {
            throw DocumentScriptError.invalidID
        }
        guard records[id] == nil else { throw DocumentScriptError.duplicateID }
        guard !source.isEmpty else { throw DocumentScriptError.emptySource }
        let parsed = allowedOrigins.compactMap(Self.approvedOrigin)
        guard !parsed.isEmpty, parsed.count == allowedOrigins.count else {
            throw DocumentScriptError.invalidOrigin
        }
        let origins = Array(Set(parsed)).sorted()
        let hosts = Array(Set(allowedOrigins.compactMap { $0.host?.lowercased() })).sorted()
        let matches = hosts.map { "https://\($0)/*" }
        let encoded = try JSONSerialization.data(withJSONObject: origins, options: [.withoutEscapingSlashes])
        guard let originList = String(data: encoded, encoding: .utf8) else {
            throw DocumentScriptError.invalidOrigin
        }
        let metadata = (["// ==UserScript==", "// @name \(id)"]
            + matches.map { "// @match \($0)" }
            + ["// @grant none", "// @run-at \(timing.metadata)", "// @inject-into page"]
            + (forMainFrameOnly ? ["// @noframes"] : [])
            + ["// ==/UserScript=="]).joined(separator: "\n")
        let guarded = "(() => { if (!\(originList).includes(location.origin)) return;\n\(source)\n})()"
        var record = UserscriptRecord(target: attachment.target, id: id, name: id,
                                      matches: matches, excludeMatches: [], enabled: true,
                                      source: metadata + "\n" + guarded)
        record.revision = WebViewUserscripts.revision(of: record)
        var next = records
        next[id] = record
        try attachment.replaceProfiledUserscripts(next.values.sorted { $0.id < $1.id })
        records = next
        let description = InstalledDocumentScript(id: id, origins: origins, timing: timing,
                                                  forMainFrameOnly: forMainFrameOnly)
        descriptions[id] = description
        return description
    }

    public func removeApprovedScript(id: String) throws {
        guard records[id] != nil else { return }
        var next = records
        next.removeValue(forKey: id)
        try attachment.replaceProfiledUserscripts(next.values.sorted { $0.id < $1.id })
        records = next
        descriptions.removeValue(forKey: id)
    }

    public func close() { attachment.close() }

    private static func approvedOrigin(_ url: URL) -> String? {
        guard url.scheme?.lowercased() == "https",
              let host = url.host?.lowercased(), !host.isEmpty, !host.contains(":"),
              url.user == nil, url.password == nil,
              url.path.isEmpty || url.path == "/",
              url.query == nil, url.fragment == nil else { return nil }
        return "https://\(host)\(url.port.flatMap { $0 == 443 ? nil : ":\($0)" } ?? "")"
    }
}
