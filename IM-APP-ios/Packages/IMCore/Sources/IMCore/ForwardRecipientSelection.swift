import Foundation

/// Normalize recipient IDs; callers must validate current group access before saving or sending.
public struct ForwardRecipientSelection: Equatable, Sendable {
    public let userIDs: [String]
    public let groupIDs: [String]

    public init(userIDs: [String], groupIDs: [String], imGroupIDs: [String]) throws {
        let users = try userIDs.map { id -> String in
            guard let uuid = UUID(uuidString: id) else { throw APIError.invalidResponse }
            return uuid.uuidString.lowercased()
        }
        let recentGroups = try imGroupIDs.map { id -> String in
            let businessID = GroupVisibility.businessUserID(id)
            guard !businessID.isEmpty else { throw APIError.invalidResponse }
            return businessID
        }
        let groups = try groupIDs.map { id -> String in
            guard !id.isEmpty, id == id.trimmingCharacters(in: .whitespacesAndNewlines),
                  id.utf8.count <= 64, !id.contains("/") else { throw APIError.invalidResponse }
            return UUID(uuidString: id)?.uuidString.lowercased() ?? id
        }
        self.userIDs = Array(Set(users)).sorted()
        self.groupIDs = Array(Set(groups + recentGroups)).sorted()
    }
}


/// A refusal belongs in the recipient picker, before any message or durable send is created.
public enum ForwardGroupRestriction: Equatable, Sendable {
    case muted, memberMuted, dissolved, notMember, unavailable

    public static func check(canChat: Bool?, denyReason: String?, status: String? = nil,
                             allMuted: Bool = false, role: GroupMemberRole = .unknown) -> Self? {
        if status == "dismissed" || denyReason == "group_inactive" { return .dissolved }
        if denyReason == "not_member" { return .notMember }
        if denyReason == "member_muted" { return .memberMuted }
        if denyReason == "group_muted" || (allMuted && !role.canManage) { return .muted }
        guard canChat == true, status == nil || status == "active" else { return .unavailable }
        return nil
    }

    public func notice(groupName: String) -> String {
        let name = groupName.isEmpty ? "该群聊" : "「\(groupName)」"
        switch self {
        case .muted: return "\(name)处于全员禁言状态，您当前无法向该群转发消息。"
        case .memberMuted: return "您在\(name)中已被禁言，无法转发消息。"
        case .dissolved: return "\(name)已解散，无法转发消息。"
        case .notMember: return "您已不在\(name)中，无法转发消息。"
        case .unavailable: return "\(name)当前无法接收转发，请确认群状态和发言权限。"
        }
    }
}
