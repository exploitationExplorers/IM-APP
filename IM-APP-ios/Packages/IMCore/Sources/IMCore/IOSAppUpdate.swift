import Foundation

public struct IOSUpdateConfiguration: Sendable {
    public let manifestURL: URL
    public let downloadPage: URL

    public init(manifestURL: String, downloadPage: String = "") throws {
        guard let manifest = Self.httpsURL(manifestURL), manifest.lastPathComponent == "update.json" else {
            throw APIError.invalidConfiguration
        }
        self.manifestURL = manifest
        if downloadPage.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            var parts = URLComponents(url: manifest, resolvingAgainstBaseURL: false)
            parts?.query = nil
            guard let base = parts?.url?.deletingLastPathComponent() else { throw APIError.invalidConfiguration }
            self.downloadPage = base.appendingPathComponent("index.html")
        } else {
            guard let page = Self.httpsURL(downloadPage) else { throw APIError.invalidConfiguration }
            self.downloadPage = page
        }
    }

    private static func httpsURL(_ value: String) -> URL? {
        let trimmed = value.trimmingCharacters(in: .whitespacesAndNewlines)
        guard let parts = URLComponents(string: trimmed), parts.scheme?.lowercased() == "https",
              let host = parts.host, !host.isEmpty, parts.user == nil, parts.password == nil,
              parts.fragment == nil else { return nil }
        return parts.url
    }
}

public struct IOSAppUpdateManifest: Decodable, Sendable {
    public let schemaVersion: Int
    public let bundleIdentifier: String
    public let build: Int
    public let version: String
    public let releaseNotes: String?

    public func updateMessage(bundleIdentifier: String, installedBuild: Int) throws -> String? {
        let version = version.trimmingCharacters(in: .whitespacesAndNewlines)
        guard schemaVersion == 1, self.bundleIdentifier == bundleIdentifier, installedBuild > 0,
              build > 0, !version.isEmpty, version.count <= 32,
              version.rangeOfCharacter(from: .controlCharacters) == nil else { throw APIError.invalidResponse }
        guard build > installedBuild else { return nil }
        let notes = releaseNotes?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let detail = notes.isEmpty ? "前往下载页安装新版。" : String(notes.prefix(500))
        return "版本 \(version)（\(build)）\n\n\(detail)"
    }
}
