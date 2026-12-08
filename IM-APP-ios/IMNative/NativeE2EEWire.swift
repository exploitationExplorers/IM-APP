import Foundation

/// The custom-message envelope is shared with the H5 client. Keep this parser
/// strict: an unrecognised or incomplete envelope must stay out of the normal
/// chat timeline until the native MLS data plane can authenticate it.
struct NativeE2EEWireEnvelope: Codable, Sendable {
    let businessKey: String
    let version: Int
    let conversationId: String
    let messageId: String?
    let peerUserId: String?
    let senderDeviceId: String?
    let proposalId: String?
    let transcriptHash: String
    let policyRevision: Int
    let groupId: String?
    let protocolMessage: String?
    let welcome: String?

    var isWelcome: Bool { businessKey == "e2ee_welcome" }
    var isMessage: Bool { businessKey == "e2ee_message" }

    func validateStructure(message: String? = nil) -> Bool {
        let validHash = transcriptHash.range(of: "^[0-9a-f]{64}$", options: .regularExpression) != nil
        guard version == 1, validHash, policyRevision > 0, (isWelcome || isMessage) else { return false }
        if let message, messageId != message { return false }
        if isWelcome {
            return groupId?.isEmpty == false && messageId == nil && peerUserId?.isEmpty == false && senderDeviceId?.isEmpty == false && proposalId?.isEmpty == false && welcome?.isEmpty == false && protocolMessage == nil
        }
        return messageId?.isEmpty == false && senderDeviceId?.isEmpty == false && protocolMessage?.isEmpty == false && proposalId == nil && welcome == nil
    }

    func validate(for conversation: String, message: String? = nil) -> Bool {
        return !conversationId.isEmpty && conversationId == conversation && validateStructure(message: message)
    }
}

enum NativeE2EEWire {
    static func envelope(from serialized: String) -> NativeE2EEWireEnvelope? {
        guard let data = serialized.data(using: .utf8) else { return nil }
        return try? JSONDecoder().decode(NativeE2EEWireEnvelope.self, from: data)
    }

    static func isControl(serialized: String) -> Bool {
        guard let envelope = envelope(from: serialized) else { return false }
        return envelope.isWelcome || envelope.isMessage
    }

    static func envelope(inMessage serialized: String) -> NativeE2EEWireEnvelope? {
        guard let bytes = serialized.data(using: .utf8),
              let message = try? JSONSerialization.jsonObject(with: bytes) as? [String: Any],
              let custom = (message["customElem"] as? [String: Any]) ?? (message["CustomElem"] as? [String: Any]),
              let value = (custom["data"] as? String) ?? (custom["Data"] as? String) else { return nil }
        return envelope(from: value)
    }

    static func isE2EEControl(inMessage serialized: String) -> Bool {
        guard let bytes = serialized.data(using: .utf8),
              let message = try? JSONSerialization.jsonObject(with: bytes) as? [String: Any],
              let custom = (message["customElem"] as? [String: Any]) ?? (message["CustomElem"] as? [String: Any]),
              let value = (custom["data"] as? String) ?? (custom["Data"] as? String),
              let data = value.data(using: .utf8),
              let envelope = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
              let key = envelope["businessKey"] as? String else { return false }
        return key.hasPrefix("e2ee_")
    }
}
