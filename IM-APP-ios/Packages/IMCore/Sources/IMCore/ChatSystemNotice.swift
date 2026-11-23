import Foundation

/// Presentation-only normalization for OpenIM system notices. History and cursors retain all messages.
public enum ChatSystemNotice {
    public static let groupRenamedText = "群名称已修改"
    private static let groupCreatedText = "新群创建成功，一起来聊天吧"
    private static let friendsConnectedText = "你们已成为好友，现在可以开始聊天了"

    public static func text(for type: Int) -> String? {
        switch type {
        case 1201, 1204: return friendsConnectedText
        case 1501: return groupCreatedText
        case 1520: return groupRenamedText
        default: return nil
        }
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
            let notification = MessagePayload.object(MessagePayload.value(root, "notificationElem")) ?? [:]
            let detail = MessagePayload.object(MessagePayload.value(notification, "detail"))
                ?? MessagePayload.object(MessagePayload.value(root, "content")) ?? [:]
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
