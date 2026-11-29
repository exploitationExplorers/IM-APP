import Foundation

/// Treat notification payloads as untrusted input. Only SDK conversation targets
/// are accepted; payloads can never open arbitrary URLs or change accounts.
public struct PushNotificationRoute: Equatable, Sendable {
    public let accountID: String
    public let targetID: String
    public let conversationID: String
    public let sessionType: Int

    public init?(payload: [String: String]) {
        guard let account = payload["accountID"], let uuid = UUID(uuidString: account),
              let sender = payload["senderID"], Self.isIMID(sender),
              let conversation = payload["conversationID"] else { return nil }
        let ownID = uuid.uuidString.replacingOccurrences(of: "-", with: "").lowercased()
        let group = payload["groupID"] ?? ""
        if !group.isEmpty {
            guard Self.isIMID(group), conversation == "sg_" + group else { return nil }
            targetID = group
            sessionType = 3
        } else {
            guard sender != ownID, conversation == "si_" + [sender, ownID].sorted().joined(separator: "_") else { return nil }
            targetID = sender
            sessionType = 1
        }
        accountID = uuid.uuidString.lowercased()
        conversationID = conversation
    }

    private static func isIMID(_ value: String) -> Bool {
        value.count == 32 && value.utf8.allSatisfy { (48...57).contains($0) || (97...102).contains($0) }
    }
}
