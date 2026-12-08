#if NATIVE_MLS_ENGINE
import CryptoKit
import Foundation
import Security

/// One serialized owner of the local MLS state. OpenIM keeps its own history.
/// State and the prepared reply share a save boundary before the caller can send.
actor NativeMLS {
    static let shared = NativeMLS()
    private let service = (Bundle.main.bundleIdentifier ?? "com.im.nativebootstrap.staging") + ".mls.v1"
    private let maxStateBytes = 2 * 1024 * 1024
    private let maxReplyBytes = 64 * 1024

    private struct Record: Codable {
        let state: Data
        let reply: Data
        let operationID: UUID
        let commandHash: Data
    }

    enum Failure: LocalizedError {
        case invalidScope, staleOperation, storage, protocolError

        var errorDescription: String? {
            switch self {
            case .invalidScope: return "加密设备或会话标识无效。"
            case .staleOperation: return "请先核对上一笔加密操作的结果。"
            case .storage: return "本机加密状态不可用。"
            case .protocolError: return "无法处理这条加密消息。"
            }
        }
    }

    /// For the initial operation command is nil. `previousOperationID` prevents
    /// concurrent callers from advancing a state they have not yet reconciled.
    func advance(scope: String, identity: String, operationID: UUID, previousOperationID: UUID?, command: Data?) throws -> Data {
        try update(scope: scope, identity: identity, operationID: operationID, previousOperationID: previousOperationID, command: command, deviceScoped: false)
    }

    /// Incoming Welcome messages consume packages from the same device vault
    /// in which they were generated, before any conversation existed.
    func updateDevice(scope: String, identity: String, operationID: UUID, command: Data) throws -> Data {
        try update(scope: scope, identity: identity, operationID: operationID, previousOperationID: nil, command: command, deviceScoped: true)
    }

    private func update(scope: String, identity: String, operationID: UUID, previousOperationID: UUID?, command: Data?, deviceScoped: Bool) throws -> Data {
        try Task.checkCancellation()
        guard !scope.isEmpty, scope.utf8.count <= 2048,
              !identity.isEmpty, identity.utf8.count <= 128 else { throw Failure.invalidScope }
        let digest = SHA256.hash(data: Data(scope.utf8)).map { String(format: "%02x", $0) }.joined()
        let binding = Data((service + "\n" + digest + "\n" + identity).utf8)
        let file = try recordURL(digest)
        let key = try storageKey(create: !FileManager.default.fileExists(atPath: file.path))
        let prior = try read(file, key: key, binding: binding)
        let commandHash = Data(SHA256.hash(data: command ?? Data()))
        if let prior, prior.operationID == operationID {
            guard prior.commandHash == commandHash else { throw Failure.staleOperation }
            return prior.reply
        }
        if !deviceScoped {
            guard prior?.operationID == previousOperationID, (prior == nil) == (command == nil) else { throw Failure.staleOperation }
        }
        let identityBytes = Data(identity.utf8)
        let state: Data
        if deviceScoped, prior == nil {
            state = try execute(identity: identityBytes, state: Data(), command: Data()).state
        } else {
            state = prior?.state ?? Data()
        }
        let result = try execute(identity: identityBytes, state: state, command: command ?? Data())
        let record = Record(state: result.state, reply: result.reply, operationID: operationID, commandHash: commandHash)
        let plain = try JSONEncoder().encode(record)
        guard let encrypted = try AES.GCM.seal(plain, using: key, authenticating: binding).combined else { throw Failure.storage }
        try Task.checkCancellation()
        try encrypted.write(to: file, options: [.atomic, .completeFileProtectionUntilFirstUserAuthentication])
        return record.reply
    }

    private func read(_ file: URL, key: SymmetricKey, binding: Data) throws -> Record? {
        do {
            let handle = try FileHandle(forReadingFrom: file)
            defer { try? handle.close() }
            let limit = 2 * (maxStateBytes + maxReplyBytes)
            guard let sealed = try handle.read(upToCount: limit + 1), sealed.count <= limit else { throw Failure.storage }
            let box = try AES.GCM.SealedBox(combined: sealed)
            let plain = try AES.GCM.open(box, using: key, authenticating: binding)
            return try JSONDecoder().decode(Record.self, from: plain)
        } catch let error as CocoaError where error.code == .fileReadNoSuchFile || error.code == .fileNoSuchFile {
            return nil
        }
    }

    private func recordURL(_ digest: String) throws -> URL {
        let manager = FileManager.default
        var root = try manager.url(for: .applicationSupportDirectory, in: .userDomainMask, appropriateFor: nil, create: true)
            .appendingPathComponent("NativeMLS-v1", isDirectory: true)
        try manager.createDirectory(at: root, withIntermediateDirectories: true, attributes: [.protectionKey: FileProtectionType.completeUntilFirstUserAuthentication])
        var values = URLResourceValues()
        values.isExcludedFromBackup = true
        try root.setResourceValues(values)
        return root.appendingPathComponent(digest + ".enc")
    }

    private func storageKey(create: Bool) throws -> SymmetricKey {
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: "state-key",
            kSecAttrSynchronizable as String: false,
        ]
        var value: CFTypeRef?
        let lookup = query.merging([kSecReturnData as String: true]) { _, next in next }
        let status = SecItemCopyMatching(lookup as CFDictionary, &value)
        if status == errSecSuccess, let data = value as? Data, data.count == 32 {
            return SymmetricKey(data: data)
        }
        guard status == errSecItemNotFound, create else { throw Failure.storage }
        let key = SymmetricKey(size: .bits256)
        let attributes = query.merging([
            kSecValueData as String: key.withUnsafeBytes { Data($0) },
            kSecAttrAccessible as String: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly,
        ]) { _, next in next }
        guard SecItemAdd(attributes as CFDictionary, nil) == errSecSuccess else { throw Failure.storage }
        return key
    }

    private func execute(identity: Data, state: Data, command: Data) throws -> (state: Data, reply: Data) {
        var output = IME2EEResult()
        defer { im_e2ee_result_clear(&output) }
        let code = identity.withUnsafeBytes { identityBytes in
            state.withUnsafeBytes { stateBytes in
                command.withUnsafeBytes { commandBytes in
                    im_e2ee_execute(
                        identityBytes.bindMemory(to: UInt8.self).baseAddress, identityBytes.count,
                        stateBytes.bindMemory(to: UInt8.self).baseAddress, stateBytes.count,
                        commandBytes.bindMemory(to: UInt8.self).baseAddress, commandBytes.count,
                        &output
                    )
                }
            }
        }
        guard code == 0, let state = output.state.data, output.state.len > 0, output.state.len <= maxStateBytes,
              let reply = output.reply.data, output.reply.len > 0, output.reply.len <= maxReplyBytes else { throw Failure.protocolError }
        return (Data(bytes: state, count: output.state.len), Data(bytes: reply, count: output.reply.len))
    }
}
#endif
