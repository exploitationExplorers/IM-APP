import Foundation

/// Presentation-only normalization for OpenIM system notices. History and cursors retain all messages.
public enum ChatSystemNotice {
    public static let groupAnnouncementType = 1519
    public static let groupRenamedText = "群名称已修改"
    private static let groupCreatedText = "新群创建成功，一起来聊天吧"
    private static let friendsConnectedText = "你们已成为好友，现在可以开始聊天了"

    public static func text(for type: Int, serialized: String = "") -> String? {
        switch type {
        case 1201, 1204: return friendsConnectedText
        case 1501: return groupCreatedText
        case 1504, 1508: return membershipText(for: type, serialized: serialized)
        case 1509: return invitedMembersText(serialized: serialized)
        case 1510: return "有新成员加入群聊"
        case 1512...1515: return muteText(for: type, serialized: serialized)
        case groupAnnouncementType:
            guard let root = MessagePayload.object(serialized) else { return "群公告已更新" }
            let actor = MessagePayload.object(MessagePayload.value(detail(in: root), "opUser")) ?? [:]
            let name = MessagePayload.text(actor, "nickname").trimmingCharacters(in: .whitespacesAndNewlines)
            return name.isEmpty || name == "imAdmin" ? "群公告已更新" : "\(name) 修改了群公告"
        case 1520: return groupRenamedText
        default: return nil
        }
    }

    private static func muteText(for type: Int, serialized: String) -> String {
        let info = MessagePayload.object(serialized).map(detail(in:)) ?? [:]
        let actor = memberName(MessagePayload.object(MessagePayload.value(info, "opUser")) ?? [:])
        if type == 1514 || type == 1515 {
            let action = type == 1514 ? "开启了全员禁言" : "关闭了全员禁言"
            return actor.isEmpty ? (type == 1514 ? "已开启全员禁言" : "已关闭全员禁言") : "\(actor) \(action)"
        }
        let member = memberName(MessagePayload.object(MessagePayload.value(info, "mutedUser")) ?? [:])
        let action = type == 1512 ? "禁言" : "取消禁言"
        guard !member.isEmpty else { return type == 1512 ? "已开启成员禁言" : "已取消成员禁言" }
        return actor.isEmpty ? "\(member) 已被\(action)" : "\(member) 被 \(actor) \(action)"
    }

    private static func membershipText(for type: Int, serialized: String) -> String {
        let info = MessagePayload.object(serialized).map(detail(in:)) ?? [:]
        if type == 1504 {
            let member = MessagePayload.object(MessagePayload.value(info, "quitUser")) ?? [:]
            let name = memberName(member)
            return name.isEmpty ? "有成员退出了群聊" : "\(name)退出了群聊"
        }
        let members = MessagePayload.value(info, "kickedUserList") as? [[String: Any]] ?? []
        let names = members.map(memberName).filter { !$0.isEmpty }.joined(separator: "、")
        let removed = names.isEmpty ? "有成员" : names
        let actor = MessagePayload.object(MessagePayload.value(info, "opUser")) ?? [:]
        let name = memberName(actor)
        guard !name.isEmpty else { return "\(removed)被移出群聊" }
        let group = MessagePayload.object(MessagePayload.value(info, "group")) ?? [:]
        let actorID = MessagePayload.text(actor, "userID")
        let ownerID = MessagePayload.text(group, "ownerUserID")
        // OpenIM's member role levels: owner 100, administrator 60.
        let role = MessagePayload.number(actor, "roleLevel")
        let title = role == 100 || (!actorID.isEmpty && actorID == ownerID) ? "群主" : role == 60 ? "管理员" : ""
        let target = names.isEmpty ? "成员" : names
        return "\(title)\(name)将\(target)移出群聊"
    }

    private static func invitedMembersText(serialized: String) -> String {
        let info = MessagePayload.object(serialized).map(detail(in:)) ?? [:]
        let members = MessagePayload.value(info, "invitedUserList") as? [[String: Any]] ?? []
        let names = members.map(memberName).filter { !$0.isEmpty }.joined(separator: "、")
        guard !names.isEmpty else { return "有新成员受邀加入群聊" }
        let actor = MessagePayload.object(MessagePayload.value(info, "opUser")) ?? [:]
        let name = memberName(actor)
        return name.isEmpty ? "\(names)受邀加入群聊" : "\(name)邀请\(names)加入群聊"
    }

    private static func memberName(_ member: [String: Any]) -> String {
        let name = MessagePayload.text(member, "nickname")
        let id = MessagePayload.text(member, "userID")
        return name == "imAdmin" || id == "imAdmin" ? "" : name
    }

    private static func detail(in root: [String: Any]) -> [String: Any] {
        let notification = MessagePayload.object(MessagePayload.value(root, "notificationElem")) ?? [:]
        return MessagePayload.object(MessagePayload.value(notification, "detail"))
            ?? MessagePayload.object(MessagePayload.value(root, "content")) ?? [:]
    }

    public static func collapseConsecutiveDuplicates(_ messages: [ChatTextItem]) -> [ChatTextItem] {
        var previous: Key?
        return messages.filter { message in
            let current = key(for: message)
            defer { previous = current }
            return current == nil || previous != current
        }
    }

    private enum Key: Equatable {
        case groupCreated
        case friendsConnected
        case groupRenamed(groupID: String, operatorID: String, name: String)
    }

    private static func key(for message: ChatTextItem) -> Key? {
        guard message.status != 4 else { return nil }
        switch message.contentType {
        case 1201, 1204: return .friendsConnected // Both are scoped to this one room.
        case 1501: return .groupCreated
        case 1520:
            guard let root = MessagePayload.object(message.serialized) else { return nil }
            let detail = detail(in: root)
            let group = MessagePayload.object(MessagePayload.value(detail, "group")) ?? [:]
            let actor = MessagePayload.object(MessagePayload.value(detail, "opUser")) ?? [:]
            let groupID = MessagePayload.text(group, "groupID")
            let actorID = MessagePayload.text(actor, "userID")
            let name = MessagePayload.text(group, "groupName")
            let resolvedGroupID = groupID.isEmpty ? MessagePayload.text(root, "groupID") : groupID
            let resolvedActorID = actorID.isEmpty ? message.senderID : actorID
            guard !resolvedGroupID.isEmpty, !resolvedActorID.isEmpty, !name.isEmpty else { return nil }
            return .groupRenamed(groupID: resolvedGroupID, operatorID: resolvedActorID, name: name)
        default: return nil
        }
    }
}

/// A successful rename can reach the business API before its title reaches the SDK.
/// New messages end the temporary preview independently of the title.
public struct GroupRenamePresentation: Sendable {
    public let name: String
    public private(set) var previewTimestamp: Int64?
    private let previousMessageID: String
    private let previousSequence: Int

    public init(name: String, messageID: String, sequence: Int, timestamp: Int64) {
        self.name = name
        previewTimestamp = timestamp
        previousMessageID = messageID
        previousSequence = sequence
    }

    public func updated(sdkTitle: String, messageID: String, sequence: Int, timestamp: Int64) -> Self? {
        var state = self
        let hasNewMessage = sequence > previousSequence || (!messageID.isEmpty && messageID != previousMessageID)
        if let previewTimestamp, hasNewMessage || timestamp > previewTimestamp {
            state.previewTimestamp = nil
        }
        return sdkTitle == name && state.previewTimestamp == nil ? nil : state
    }
}
