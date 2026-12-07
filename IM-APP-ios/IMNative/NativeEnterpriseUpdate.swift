import IMCore
import UIKit

/// External signed builds use a version manifest; App Store builds keep their own update channel.
struct NativeEnterpriseUpdate: Sendable {
    struct Release: Sendable {
        let build: Int
        let message: String
        let downloadPage: URL

        @MainActor func present(from presenter: UIViewController) {
            let alert = UIAlertController(title: "发现新版本", message: message, preferredStyle: .alert)
            alert.addAction(UIAlertAction(title: "稍后", style: .cancel))
            alert.addAction(UIAlertAction(title: "立即更新", style: .default) { _ in
                UIApplication.shared.open(downloadPage)
            })
            presenter.present(alert, animated: true)
        }
    }

    private let configuration: IOSUpdateConfiguration
    private let bundleIdentifier: String
    private let installedBuild: Int

    init?(bundle: Bundle = .main) {
#if DEBUG
        let supportsExternalUpdate = true
#else
        let supportsExternalUpdate = bundle.object(forInfoDictionaryKey: "NativeDistributionChannel") as? String == "external"
#endif
        guard supportsExternalUpdate,
              let manifest = bundle.object(forInfoDictionaryKey: "NativeEnterpriseUpdateManifestURL") as? String,
              !manifest.isEmpty, !manifest.hasPrefix("$("),
              let bundleIdentifier = bundle.bundleIdentifier,
              let build = bundle.object(forInfoDictionaryKey: "CFBundleVersion") as? String,
              let installedBuild = Int(build), installedBuild > 0 else { return nil }
        let rawPage = bundle.object(forInfoDictionaryKey: "NativeIOSDownloadPageURL") as? String ?? ""
        let page = rawPage.hasPrefix("$(") ? "" : rawPage
        do { configuration = try IOSUpdateConfiguration(manifestURL: manifest, downloadPage: page) }
        catch { return nil } // Invalid/unconfigured channels cannot present an installation link.
        self.bundleIdentifier = bundleIdentifier
        self.installedBuild = installedBuild
    }

    func check() async throws -> Release? {
        let file = try await NativeBoundedDownload(limit: 64 * 1024).download(configuration.manifestURL)
        defer { try? FileManager.default.removeItem(at: file) }
        try Task.checkCancellation()
        let manifest = try JSONDecoder().decode(IOSAppUpdateManifest.self, from: Data(contentsOf: file))
        guard let message = try manifest.updateMessage(bundleIdentifier: bundleIdentifier, installedBuild: installedBuild) else { return nil }
        return Release(build: manifest.build, message: message, downloadPage: configuration.downloadPage)
    }
}
