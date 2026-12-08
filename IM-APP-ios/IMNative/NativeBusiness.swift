import Foundation
import IMCore
import UIKit

struct NativePage<Item: Decodable>: Decodable {
    let items: [Item]
    let nextCursor: String?
    let hasMore: Bool
    let total: Int?
    private enum CodingKeys: String, CodingKey { case items, nextCursor, hasMore, total }
    init(from decoder: Decoder) throws {
        if let array = try? decoder.singleValueContainer().decode([Item].self) { items = array; nextCursor = nil; hasMore = false; total = nil; return }
        if let text = try? decoder.singleValueContainer().decode(String.self), let data = text.data(using: .utf8), text.first == "[" || text.first == "{" {
            self = try JSONDecoder().decode(Self.self, from: data); return
        }
        if let nested = try? decoder.container(keyedBy: NativeBusinessKey.self), nested.contains(NativeBusinessKey("data")) {
            self = try nested.decode(Self.self, forKey: NativeBusinessKey("data")); return
        }
        let c = try decoder.container(keyedBy: CodingKeys.self)
        items = try c.decode([Item].self, forKey: .items)
        nextCursor = try c.decodeIfPresent(String.self, forKey: .nextCursor)
        hasMore = try c.decodeIfPresent(Bool.self, forKey: .hasMore) ?? false
        total = (try? c.decode(Int.self, forKey: .total)) ?? (try? c.decode(String.self, forKey: .total)).flatMap(Int.init)
    }
}
struct NativeTag: Decodable { let id: String; let name: String; let memberCount: Int? }
struct NativeContact: Decodable {
    let id: String; let publicId: String?; let nickname: String; let avatar: String
    let commonGroups: [NativeGroup]?
    let remark: String?; let isBlocked: Bool?; let tags: [NativeTag]?; let friendSince: String?; let lastSeenAt: String?; let bio: String?
    let friendSource: String?
    var displayName: String { (remark?.isEmpty == false ? remark : nil) ?? nickname }
    var friendSourceLabel: String {
        switch friendSource {
        case "public_id": return "通过搜索聊天号添加"
        case "user_qrcode": return "通过扫描二维码添加"
        case "group": return "通过群聊添加"
        default: return "暂无来源记录"
        }
    }
}
struct NativeFriendRequest: Decodable { let id: String; let fromUser: NativeContact; let message: String; let status: String; let createdAt: String }
struct NativeFriendRequests: Decodable {
    let pending: [NativeFriendRequest]; let recent: [NativeFriendRequest]
    init(from decoder: Decoder) throws {
        if let all = try? decoder.singleValueContainer().decode([NativeFriendRequest].self) { pending = all.filter { $0.status == "pending" }; recent = all.filter { $0.status != "pending" }; return }
        let c = try decoder.container(keyedBy: NativeBusinessKey.self)
        if c.contains(NativeBusinessKey("data")) { self = try c.decode(Self.self, forKey: NativeBusinessKey("data")); return }
        pending = try c.decodeIfPresent([NativeFriendRequest].self, forKey: NativeBusinessKey("pending")) ?? []
        recent = try c.decodeIfPresent([NativeFriendRequest].self, forKey: NativeBusinessKey("recent")) ?? []
    }
}
struct NativeBusinessKey: CodingKey {
    let stringValue: String; let intValue: Int? = nil
    init(_ value: String) { stringValue = value }
    init?(stringValue: String) { self.stringValue = stringValue }
    init?(intValue: Int) { return nil }
}
extension KeyedDecodingContainer where Key == NativeBusinessKey {
    func value<T: Decodable>(_ key: String, _ type: T.Type = T.self) throws -> T? {
        let upper = key == "id" ? "ID" : key.prefix(1).uppercased() + key.dropFirst()
        return try decodeIfPresent(type, forKey: NativeBusinessKey(key)) ?? decodeIfPresent(type, forKey: NativeBusinessKey(upper))
    }
}
struct NativePrivacy: Decodable { let requireFriendApproval: Bool; let requireGroupApproval: Bool }
struct NativeQRIdentity: Decodable { let nickname: String?; let name: String?; let avatar: String? }
struct NativeQR: Decodable { let payload: String; let expiresAt: String?; let user: NativeQRIdentity?; let group: NativeQRIdentity? }
struct NativePeer: Decodable {
    let businessUserId: String; let imUserId: String; let nickname: String?; let avatar: String?; let canChat: Bool; let denyReason: String?
}
struct NativeGroupPeer: Decodable {
    let businessGroupId: String; let imGroupId: String; let canChat: Bool; let denyReason: String?; let mutedUntil: String?
}
struct NativeGroupPermissions: Decodable {
    let canEditProfile: Bool; let canEditAnnouncement: Bool; let canViewQRCode: Bool
    let canManageMembers: Bool; let canEditMyNickname: Bool; let canReport: Bool
}
struct NativeGroup: Decodable {
    let id: String; let name: String; let avatar: String; let publicId: String?; let publicIdChangeUsed: Bool?; let ownerId: String?; let memberCount: Int?
    let announcement: String?; let announcementImages: [String]?; let myRole: String?; let role: String?
    let joinMode: String?; let allMuted: Bool?; let allowMemberAddFriend: Bool?; let myNickname: String?; let remark: String?
    let canChat: Bool?; let denyReason: String?; let permissions: NativeGroupPermissions?; let status: String?
    var isOwner: Bool { ["owner", "100"].contains(myRole ?? "") || ["owner", "100"].contains(role ?? "") }
    var managementRole: GroupMemberRole {
        if isOwner { return .owner }
        return GroupMemberRole(serverValue: myRole ?? role)
    }
    var canManage: Bool { permissions?.canManageMembers ?? managementRole.canManage }
    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: NativeBusinessKey.self)
        guard let id: String = try c.value("id"), !id.isEmpty else { throw APIError.invalidResponse }; self.id = id
        name = try c.value("name") ?? ""; avatar = try c.value("avatar") ?? ""; publicId = try c.value("publicId"); publicIdChangeUsed = try c.value("publicIdChangeUsed"); ownerId = try c.value("ownerId"); memberCount = try c.value("memberCount")
        announcement = try c.value("announcement"); announcementImages = try c.value("announcementImages"); myRole = try c.value("myRole"); role = try c.value("role")
        joinMode = try c.value("joinMode"); allMuted = try c.value("allMuted"); allowMemberAddFriend = try c.value("allowMemberAddFriend"); myNickname = try c.value("myNickname"); remark = try c.value("remark")
        canChat = try c.value("canChat"); denyReason = try c.value("denyReason"); permissions = try c.value("permissions"); status = try c.value("status")
    }
}
struct NativeGroupMember: Decodable {
    let id: String; let nickname: String; let groupNickname: String?; let displayName: String?; let avatar: String
    let role: String; let memberRemark: String?; let isMuted: Bool?; let joinedAt: String?
    var name: String { displayName ?? groupNickname ?? nickname }
    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: NativeBusinessKey.self)
        guard let id: String = try c.value("id"), !id.isEmpty else { throw APIError.invalidResponse }; self.id = id
        nickname = try c.value("nickname") ?? ""; groupNickname = try c.value("groupNickname"); displayName = try c.value("displayName"); avatar = try c.value("avatar") ?? ""
        role = (try c.value("role", String.self) ?? "member").lowercased(); memberRemark = try c.value("memberRemark"); isMuted = try c.value("isMuted"); joinedAt = try c.value("joinedAt")
    }
}
struct NativeJoinRequest: Decodable { let id: String; let remark: String; let status: String; let createdAt: String; let applicant: NativeContact }
struct NativeAnnouncement: Decodable { let id: String; let content: String; let images: [String]?; let publisherName: String?; let createdAt: String }
struct NativeFavorites: Decodable {
    let id: String; let messageId: String; let type: String; let content: String; let senderId: String; let conversationId: String; let createdAt: String
}
struct NativeFileObject: Decodable {
    let id: String
    let url: String?
    let thumbnailUrl: String?
    let contentType: String?
    let size: Int64?
}
struct NativeUpload: Decodable {
    let file: NativeFileObject; let uploadUrl: String; let formUrl: String?; let formData: [String: String]?; let headers: [String: String]?
}

enum NativeSessionValidationError: LocalizedError {
    case unavailableAfterRejection
    var errorDescription: String? { "暂时无法验证已保存的登录，请联网后重试。" }
}

@MainActor
final class NativeBusinessContext {
    let api: APIClient
    let configuration: APIConfiguration
    private let uploadTransport = URLSessionTransport()
    private var authentication: AuthResult
    var accessToken: String { authentication.accessToken }
    /// The API session identifier is the JWT `jti` (older tokens used `id`).
    /// It is needed for signed E2EE package claims and is never sent as a
    /// substitute for the access token.
    var sessionID: String {
        let parts = authentication.accessToken.split(separator: ".")
        guard parts.count > 1 else { return "" }
        var value = String(parts[1]).replacingOccurrences(of: "-", with: "+").replacingOccurrences(of: "_", with: "/")
        value += String(repeating: "=", count: (4 - value.count % 4) % 4)
        guard let data = Data(base64Encoded: value), let object = try? JSONSerialization.jsonObject(with: data) as? [String: Any] else { return "" }
        return (object["jti"] as? String) ?? (object["id"] as? String) ?? ""
    }
    var refreshToken: String { authentication.refreshToken }
    var logoutWarning: String?
    private var refreshTask: Task<Void, Error>?
    private var profileTask: Task<Void, Error>?
    private var pendingProfileValidation = false
    private var invalidProfile = false
    private let ownerIsActive: () -> Bool
    let userID: String
    var profile: UserProfile
    var media: MediaURLPolicy { MediaURLPolicy(businessBaseURL: configuration.baseURL, accountScope: userID) }
    init(account: BusinessAccountSession, configuration: APIConfiguration, ownerIsActive: @escaping () -> Bool) {
        self.configuration = configuration; api = APIClient(configuration: configuration)
        authentication = account.authentication; userID = account.profile.id; profile = account.profile
        self.ownerIsActive = ownerIsActive
    }
    func request<T: Decodable>(_ path: String, method: String = "GET", query: [URLQueryItem] = [], body: [String: JSONValue]? = nil) async throws -> T {
        guard ownerIsActive() else { throw APIError.cancelled }
        guard !invalidProfile else { throw APIError.profileMismatch }
        if pendingProfileValidation { try await finishProfileValidation() }
        let used = accessToken
        do { let result: T = try await api.businessRequest(path, method: method, query: query, body: body, accessToken: used); try Task.checkCancellation(); guard ownerIsActive() else { throw APIError.cancelled }; return result }
        catch {
            guard expired(error), !path.hasPrefix("auth/") else { throw error }
            do {
                if used == accessToken { try await refreshSession() }
                guard ownerIsActive() else { throw APIError.cancelled }
                let result: T = try await api.businessRequest(path, method: method, query: query, body: body, accessToken: accessToken)
                try Task.checkCancellation()
                guard ownerIsActive() else { throw APIError.cancelled }
                return result
            } catch {
                if expired(error) { throw APIError.business(code: 401, message: "登录已过期，请退出后重新登录。") }
                // Once IM bootstrap receives an authentication challenge, a failed refresh
                // cannot authorize reusing a cached SDK login.
                if path == "im/token", let failure = error as? APIError,
                   failure == .transport || failure == .timedOut {
                    throw NativeSessionValidationError.unavailableAfterRejection
                }
                throw error
            }
        }
    }
    func change(_ path: String, method: String = "POST", body: [String: JSONValue]? = [:]) async throws {
        let _: EmptyReply = try await request(path, method: method, body: body)
    }
    func refreshProfile() async throws {
        let fresh: UserProfile = try await request("me")
        guard fresh.id == userID else { throw APIError.profileMismatch }; profile = fresh
    }
    func refreshRestoredProfile() async throws {
        let auth = authentication
        let fresh: UserProfile
        do {
            fresh = try await api.currentUser(accessToken: auth.accessToken, expectedUserID: userID)
        } catch {
            guard ownerIsActive(), refreshToken == auth.refreshToken else { return }
            if case APIError.profileMismatch = error { invalidProfile = true }
            throw error
        }
        try Task.checkCancellation()
        guard ownerIsActive(), refreshToken == auth.refreshToken else { return }
        let saved = SavedBusinessLogin(account: BusinessAccountSession(authentication: auth, profile: fresh), configuration: configuration)
        try await NativeSessionVault.shared.save(saved, expectedRefreshToken: auth.refreshToken)
        guard ownerIsActive(), refreshToken == auth.refreshToken else { return }
        profile = fresh
    }

    func imToken(restoringAccessExpiresAt: Date? = nil) async throws -> IMToken {
        if let expiresAt = restoringAccessExpiresAt, expiresAt <= Date().addingTimeInterval(60) {
            // A locally expired access token is expected after a long idle period. Refresh it
            // before asking for an IM token so a network outage is distinct from a server rejection.
            try await refreshSession()
        }
        var body: [String: JSONValue] = ["platformId": .number(1)]
        if NativeOpenIMBridge.supportsMobileDelivery() { body["mobileDelivery"] = .bool(true) }
        func requestToken() async throws -> IMToken {
            try await request("im/token", method: "POST", body: body)
        }
        let raw: IMToken
        do {
            raw = try await requestToken()
        } catch APIError.httpStatus(503) {
            try await Task.sleep(nanoseconds: 1_000_000_000)
            do {
                raw = try await requestToken()
            } catch let failure as APIError where failure == .transport || failure == .timedOut {
                throw APIError.httpStatus(503)
            }
        }
        return try IMBootstrapCredential(businessUserID: userID, apiBaseURL: configuration.baseURL.absoluteString, token: raw)
            .validForLogin(businessUserID: userID, configuration: configuration)
    }
    private func expired(_ error: Error) -> Bool {
        if let apiError = error as? APIError { switch apiError { case .httpStatus(401), .business(code: 401, message: _): return true; default: return false } }; return false
    }
    private func refreshSession() async throws {
        if let task = refreshTask { try await task.value; return }
        let oldRefresh = refreshToken
        let task = Task { @MainActor in
            guard self.ownerIsActive() else { throw APIError.cancelled }
            let device = UIDevice.current.identifierForVendor?.uuidString ?? "ios-native"
            let pair = try await self.api.refreshToken(RefreshTokenRequest(refreshToken: oldRefresh, deviceId: device))
            try Task.checkCancellation(); guard self.ownerIsActive() else { throw APIError.cancelled }
            let auth = AuthResult(accessToken: pair.accessToken, refreshToken: pair.refreshToken, expiresIn: pair.expiresIn, user: self.profile)
            // 旋转后先保存新token，避免 /me 失败或强杀使旧refresh被重复消费。
            try await NativeSessionVault.shared.save(SavedBusinessLogin(account: BusinessAccountSession(authentication: auth, profile: self.profile), configuration: self.configuration), expectedRefreshToken: oldRefresh)
            try Task.checkCancellation(); guard self.ownerIsActive() else { throw APIError.cancelled }
            // 新refresh已旋转，立即保留新pair；资料验证失败后也不能再消费旧refresh。
            self.authentication = auth; self.pendingProfileValidation = true
            try await self.finishProfileValidation()
        }
        refreshTask = task
        defer { refreshTask = nil }
        do { try await task.value }
        catch { if expired(error) { throw APIError.business(code: 401, message: "登录已过期，请退出后重新登录。") }; throw error }
    }
    private func finishProfileValidation() async throws {
        guard !invalidProfile else { throw APIError.profileMismatch }
        if let task = profileTask { try await task.value; return }
        let auth = authentication
        let task = Task { @MainActor in
            do {
                let profile = try await self.api.currentUser(accessToken: auth.accessToken, expectedUserID: self.userID)
                try Task.checkCancellation(); guard self.ownerIsActive(), self.authentication.refreshToken == auth.refreshToken else { throw APIError.cancelled }
                try await NativeSessionVault.shared.save(SavedBusinessLogin(account: BusinessAccountSession(authentication: auth, profile: profile), configuration: self.configuration), expectedRefreshToken: auth.refreshToken)
                guard self.ownerIsActive() else { throw APIError.cancelled }; self.profile = profile; self.pendingProfileValidation = false
            } catch APIError.profileMismatch { self.invalidProfile = true; throw APIError.profileMismatch }
        }
        profileTask = task; defer { profileTask = nil }; try await task.value
    }
    func contacts(keyword: String = "", sort: String = "recent", cursor: String? = nil) async throws -> NativePage<NativeContact> {
        var query = [URLQueryItem(name: "limit", value: "50"), URLQueryItem(name: "sort", value: sort)]
        if !keyword.isEmpty { query.append(URLQueryItem(name: "keyword", value: keyword)) }
        if let cursor = cursor, !cursor.isEmpty { query.append(URLQueryItem(name: "cursor", value: cursor)) }
        return try await request("contacts", query: query)
    }
    func upload(data: Data, filename: String, contentType: String, purpose: String, completing: () -> Void = {}) async throws -> NativeFileObject {
        let upload: NativeUpload = try await request("files/uploads", method: "POST", body: ["purpose": .string(purpose), "fileName": .string(filename), "contentType": .string(contentType), "size": .number(Double(data.count))])
        guard let url = URL(string: upload.formUrl ?? upload.uploadUrl) else { throw APIError.invalidResponse }
        let preparation = Task.detached(priority: .userInitiated) {
            try Task.checkCancellation()
            return try ObjectStorageUpload.encode(url: url, data: data, contentType: contentType, fields: upload.formData, headers: upload.headers ?? [:])
        }
        let encoded = try await withTaskCancellationHandler(operation: { try await preparation.value }, onCancel: { preparation.cancel() })
        try Task.checkCancellation(); guard ownerIsActive() else { throw APIError.cancelled }
        let response = try await uploadTransport.upload(encoded.request, body: encoded.body)
        guard (200..<300).contains(response.status) else { throw APIError.httpStatus(response.status) }
        try Task.checkCancellation(); guard ownerIsActive() else { throw APIError.cancelled }
        completing()
        return try await request("files/uploads/complete", method: "POST", body: ["fileId": .string(upload.file.id)])
    }
}
