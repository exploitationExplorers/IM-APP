import XCTest
@testable import IMCore

final class IOSAppUpdateTests: XCTestCase {
    private func manifest(build: Int = 298, bundle: String = "com.ykl.yklapp", schema: Int = 1, version: String = "1.0.166", notes: String? = nil) throws -> IOSAppUpdateManifest {
        var values: [String: Any] = ["schemaVersion": schema, "bundleIdentifier": bundle, "build": build, "version": version]
        if let notes { values["releaseNotes"] = notes }
        return try JSONDecoder().decode(IOSAppUpdateManifest.self, from: JSONSerialization.data(withJSONObject: values))
    }

    func testHigherBuildPromptsEvenWhenMarketingVersionIsUnchanged() throws {
        let message = try manifest(notes: "修复禁言和输入框").updateMessage(bundleIdentifier: "com.ykl.yklapp", installedBuild: 297)
        XCTAssertEqual(message, "版本 1.0.166（298）\n\n修复禁言和输入框")
    }

    func testSameAndOlderBuildsDoNotPrompt() throws {
        for build in [296, 297] {
            XCTAssertNil(try manifest(build: build).updateMessage(bundleIdentifier: "com.ykl.yklapp", installedBuild: 297))
        }
    }

    func testWrongAppUnsupportedSchemaAndInvalidVersionsAreRejected() throws {
        for item in [try manifest(bundle: "com.other.app"), try manifest(schema: 2), try manifest(build: 0), try manifest(version: " "), try manifest(version: "1\n2"), try manifest(version: String(repeating: "a", count: 33))] {
            XCTAssertThrowsError(try item.updateMessage(bundleIdentifier: "com.ykl.yklapp", installedBuild: 297))
        }
    }

    func testNotesAreOptionalAndBounded() throws {
        XCTAssertTrue(try XCTUnwrap(manifest().updateMessage(bundleIdentifier: "com.ykl.yklapp", installedBuild: 297)).contains("前往下载页"))
        let message = try XCTUnwrap(manifest(notes: String(repeating: "中", count: 1000)).updateMessage(bundleIdentifier: "com.ykl.yklapp", installedBuild: 297))
        XCTAssertEqual(message.filter { $0 == "中" }.count, 500)
    }

    func testCustomDownloadPageKeepsPathAndQuery() throws {
        let config = try IOSUpdateConfiguration(manifestURL: "https://example.org/ios/update.json?v=1", downloadPage: "https://download.example.org/app/?channel=ios")
        XCTAssertEqual(config.downloadPage.absoluteString, "https://download.example.org/app/?channel=ios")
        XCTAssertEqual(config.manifestURL.query, "v=1")
    }

    func testLegacyManifestKeepsSameDirectoryPageWithoutManifestQuery() throws {
        let config = try IOSUpdateConfiguration(manifestURL: "https://example.org/native/update.json?check=1")
        XCTAssertEqual(config.downloadPage.absoluteString, "https://example.org/native/index.html")
    }

    func testRejectsUnsafeOrUnconfiguredLinks() {
        for url in ["", "$(NATIVE_ENTERPRISE_UPDATE_MANIFEST_URL)", "http://example.org/update.json", "https://name:secret@example.org/update.json", "https://example.org/update.json#fragment", "https://example.org/index.html"] {
            XCTAssertThrowsError(try IOSUpdateConfiguration(manifestURL: url))
        }
        for page in ["javascript:alert(1)", "http://example.org/app/", "https://name:secret@example.org/app/", "https://example.org/app/#fragment"] {
            XCTAssertThrowsError(try IOSUpdateConfiguration(manifestURL: "https://example.org/update.json", downloadPage: page))
        }
    }
}
