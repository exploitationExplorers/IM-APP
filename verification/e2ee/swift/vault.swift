import CryptoKit
import Foundation
import UIKit

@main
final class VaultFixture: UIResponder, UIApplicationDelegate {
    func application(_ application: UIApplication, configurationForConnecting session: UISceneSession, options: UIScene.ConnectionOptions) -> UISceneConfiguration {
        let configuration = UISceneConfiguration(name: nil, sessionRole: session.role)
        configuration.delegateClass = VaultFixtureScene.self
        return configuration
    }
}

final class VaultFixtureScene: UIResponder, UIWindowSceneDelegate {
    var window: UIWindow?

    func scene(_ scene: UIScene, willConnectTo session: UISceneSession, options: UIScene.ConnectionOptions) {
        guard let windowScene = scene as? UIWindowScene else { return }
        let window = UIWindow(windowScene: windowScene)
        window.rootViewController = UIViewController()
        window.makeKeyAndVisible()
        self.window = window
        Task { await run() }
    }

    private func run() async {
        let arguments = CommandLine.arguments
        let output = FileManager.default.urls(for: .documentDirectory, in: .userDomainMask)[0].appendingPathComponent("result.txt")
        let result: String
        do {
            guard arguments.count == 4, let operation = UUID(uuidString: arguments[2]) else { throw CocoaError(.fileReadCorruptFile) }
            result = try await verify(scope: "mls-simulator-fixture:" + arguments[1], operation: operation, action: arguments[3])
        } catch {
            result = "error: \(error)"
        }
        do { try Data(result.utf8).write(to: output, options: .atomic) }
        catch { NSLog("MLS fixture could not write its result: %@", String(describing: error)) }
    }

    private func verify(scope: String, operation: UUID, action: String) async throws -> String {
        let identity = "swift-local-fixture"
        let digest = SHA256.hash(data: Data(scope.utf8)).map { String(format: "%02x", $0) }.joined()
        let file = try FileManager.default.url(for: .applicationSupportDirectory, in: .userDomainMask, appropriateFor: nil, create: true)
            .appendingPathComponent("NativeMLS-v1", isDirectory: true).appendingPathComponent(digest + ".enc")
        switch action {
        case "write", "restore":
            let reply = try await NativeMLS.shared.advance(scope: scope, identity: identity, operationID: operation, previousOperationID: nil, command: nil)
            let sealed = try Data(contentsOf: file)
            guard String(decoding: reply, as: UTF8.self).contains("key_package"),
                  !String(decoding: sealed, as: UTF8.self).contains("key_package") else { throw CocoaError(.fileReadCorruptFile) }
            return SHA256.hash(data: reply).map { String(format: "%02x", $0) }.joined()
        case "verify-tamper":
            var sealed = try Data(contentsOf: file)
            sealed[sealed.count - 1] ^= 1
            try sealed.write(to: file, options: .atomic)
            do {
                _ = try await NativeMLS.shared.advance(scope: scope, identity: identity, operationID: operation, previousOperationID: nil, command: nil)
                throw CocoaError(.fileWriteUnknown)
            } catch CryptoKitError.authenticationFailure {
                try FileManager.default.removeItem(at: file)
                return "tamper rejected"
            }
        default:
            throw CocoaError(.fileReadCorruptFile)
        }
    }
}
