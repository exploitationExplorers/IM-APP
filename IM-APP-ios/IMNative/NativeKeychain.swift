import Foundation
import Security
import IMCore

struct SavedBusinessLogin: Codable, Sendable {
    let schema: Int
    let apiBaseURL: String
    let authentication: AuthResult
    let profile: UserProfile
    var expiresAt: Date
    var imCredential: IMBootstrapCredential?

    init(account: BusinessAccountSession, configuration: APIConfiguration, expiresAt: Date? = nil) {
        schema = 1; apiBaseURL = configuration.baseURL.absoluteString
        authentication = account.authentication; profile = account.profile
        self.expiresAt = expiresAt ?? Date().addingTimeInterval(TimeInterval(account.authentication.expiresIn))
        imCredential = nil
    }
    func validate(expectedConfiguration: APIConfiguration? = nil) throws -> APIConfiguration {
        guard schema == 1, !profile.id.isEmpty, profile.id == authentication.user.id,
              !authentication.accessToken.isEmpty, !authentication.refreshToken.isEmpty,
              authentication.expiresIn > 0, expiresAt.timeIntervalSince1970.isFinite else { throw NativeVaultError.invalid }
        let configuration = try APIConfiguration(baseURL: apiBaseURL)
        if let expectedConfiguration, configuration.baseURL != expectedConfiguration.baseURL {
            throw NativeVaultError.serverChanged
        }
        return configuration
    }
    var account: BusinessAccountSession { BusinessAccountSession(authentication: authentication, profile: profile) }
}

enum NativeVaultError: LocalizedError {
    case invalid, unavailable, serverChanged
    var errorDescription: String? {
        switch self {
        case .invalid: return "已保存的登录信息格式无效，请重新登录；聊天记录未删除。"
        case .unavailable: return "暂时无法读写安全登录信息，请解锁设备后重试；聊天记录未删除。"
        case .serverChanged: return "服务地址已更新，请重新登录。"
        }
    }
}

/// 首次解锁后可用、不可云同步的 Keychain 项；不保存密码。
actor NativeSessionVault {
    static let shared = NativeSessionVault()
    private let service = (Bundle.main.bundleIdentifier ?? "com.im.nativebootstrap.staging") + ".business.login"
    private let accountName = "current-session-v1"

    private var query: [String: Any] {
        [kSecClass as String: kSecClassGenericPassword,
         kSecAttrService as String: service, kSecAttrAccount as String: accountName,
         kSecAttrSynchronizable as String: false]
    }

    func load() throws -> SavedBusinessLogin? {
        try Task.checkCancellation()
        var request = query
        request[kSecReturnData as String] = true
        request[kSecMatchLimit as String] = kSecMatchLimitOne
        var item: CFTypeRef?
        let status = SecItemCopyMatching(request as CFDictionary, &item)
        if status == errSecItemNotFound { return nil }
        guard status == errSecSuccess, let data = item as? Data else { throw NativeVaultError.unavailable }
        guard data.count <= 256 * 1024, let saved = try? JSONDecoder().decode(SavedBusinessLogin.self, from: data) else { throw NativeVaultError.invalid }
        _ = try saved.validate()
        return saved
    }

    func save(_ saved: SavedBusinessLogin, expectedRefreshToken: String? = nil, preserveIMCredential: Bool = true) throws {
        try Task.checkCancellation()
        var saved = saved
        let existing: SavedBusinessLogin?
        do { existing = try load() }
        catch NativeVaultError.invalid {
            // 用户重新完成登录时允许替换损坏旧项；后台刷新仍必须匹配旧会话。
            guard expectedRefreshToken == nil else { throw NativeVaultError.invalid }
            existing = nil
        }
        if let expected = expectedRefreshToken {
            guard let existing = existing, existing.profile.id == saved.profile.id,
                  existing.apiBaseURL == saved.apiBaseURL,
                  existing.authentication.refreshToken == expected else { throw CancellationError() }
        }
        if let old = existing, old.profile.id == saved.profile.id, old.apiBaseURL == saved.apiBaseURL,
           old.authentication.accessToken == saved.authentication.accessToken {
            saved.expiresAt = min(old.expiresAt, saved.expiresAt)
        }
        if preserveIMCredential, saved.imCredential == nil, let old = existing, old.profile.id == saved.profile.id, old.apiBaseURL == saved.apiBaseURL,
           expectedRefreshToken != nil || old.authentication.refreshToken == saved.authentication.refreshToken { saved.imCredential = old.imCredential }
        _ = try saved.validate()
        let data = try JSONEncoder().encode(saved)
        guard data.count <= 256 * 1024 else { throw NativeVaultError.invalid }
        let updates: [String: Any] = [kSecValueData as String: data,
            kSecAttrAccessible as String: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly]
        var status = SecItemUpdate(query as CFDictionary, updates as CFDictionary)
        if status == errSecItemNotFound {
            status = SecItemAdd(query.merging(updates) { _, new in new } as CFDictionary, nil)
        }
        guard status == errSecSuccess else { throw NativeVaultError.unavailable }
    }

    func saveIMCredential(_ credential: IMBootstrapCredential, expectedRefreshToken: String) throws {
        guard var saved = try load(), saved.profile.id == credential.businessUserID, saved.apiBaseURL == credential.apiBaseURL,
              saved.authentication.refreshToken == expectedRefreshToken else { throw CancellationError() }
        _ = try credential.validated(businessUserID: saved.profile.id, configuration: saved.validate())
        saved.imCredential = credential
        try save(saved, expectedRefreshToken: expectedRefreshToken)
    }

    func clearIMCredential(expectedUserID: String, apiBaseURL: String, expectedRefreshToken: String, token: String) throws {
        guard var saved = try load(), saved.profile.id == expectedUserID, saved.apiBaseURL == apiBaseURL,
              saved.authentication.refreshToken == expectedRefreshToken, saved.imCredential?.token.token == token else { return }
        saved.imCredential = nil
        try save(saved, expectedRefreshToken: expectedRefreshToken, preserveIMCredential: false)
    }

    func clear(expectedUserID: String? = nil, expectedRefreshToken: String? = nil) throws {
        if expectedUserID != nil || expectedRefreshToken != nil, let existing = try load() {
            if let expected = expectedUserID, existing.profile.id != expected { return }
            if let expected = expectedRefreshToken, existing.authentication.refreshToken != expected { return }
        }
        let status = SecItemDelete(query as CFDictionary)
        guard status == errSecSuccess || status == errSecItemNotFound else { throw NativeVaultError.unavailable }
    }
}
