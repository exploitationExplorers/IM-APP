import Foundation
import CryptoKit
import Security
import IMCore

struct NativeE2EEStatus: Decodable, Sendable {
    let enrolled: Bool
    let deviceReady: Bool
    let conversations: Bool
}

struct NativeE2EEDeviceSetup: Sendable {
    enum State: String, Sendable {
        case awaitingFingerprint, ready, active, pending, revoked

        var label: String {
            switch self {
            case .awaitingFingerprint: return "请将设备指纹交给试点管理员核对。"
            case .ready: return "可登记本机加密设备。"
            case .active: return "本机加密设备已登记。"
            case .pending: return "本机加密设备等待审批。"
            case .revoked: return "本机加密设备已撤销。"
            }
        }
    }

    let fingerprint: String
    let state: State
}

struct NativeE2EEDeviceIdentity: Sendable {
    let deviceID: String
    let publicKey: String
    let fingerprint: String
    fileprivate let privateKey: P256.Signing.PrivateKey
}

enum NativeE2EEError: LocalizedError {
    case unsupportedDataPlane
    case invalidIdentity
    case invalidChallenge
    case deviceNotAuthorized
    case peerHandshake

    var errorDescription: String? {
        switch self {
        case .unsupportedDataPlane: return "当前原生版本尚未开放加密聊天。"
        case .invalidIdentity: return "本机加密设备身份不可用，请重新登录后重试。"
        case .invalidChallenge: return "加密设备登记验证失败，请重试。"
        case .deviceNotAuthorized: return "本机设备还未获得加密试点授权。"
        case .peerHandshake: return "对方正在建立加密会话，请稍后重试。"
        }
    }
}

/// Authenticated pilot device registration for the current business account.
@MainActor
final class NativeE2EEController {
    fileprivate let business: NativeBusinessContext
    private let store: NativeE2EEIdentityStore

    init(business: NativeBusinessContext) {
        self.business = business
        self.store = NativeE2EEIdentityStore(scope: business.configuration.baseURL.absoluteString + "\n" + business.userID)
    }

    /// The Rust MLS artifact is only available in an explicitly linked pilot
    /// build. Store/production builds keep the data plane closed.
#if NATIVE_MLS_ENGINE
    var supportsDataPlane: Bool { true }
#else
    var supportsDataPlane: Bool { false }
#endif

    func status(peerUserID: String? = nil) async throws -> NativeE2EEStatus {
        do {
            return try await business.request("e2ee/pilot", query: peerUserID.map { [URLQueryItem(name: "peerUserId", value: $0)] } ?? [])
        } catch APIError.httpStatus(404), APIError.notFound {
            return NativeE2EEStatus(enrolled: false, deviceReady: false, conversations: false)
        }
    }

    fileprivate func identity() throws -> NativeE2EEDeviceIdentity {
        try store.loadOrCreate()
    }

    func deviceSetup(register: Bool) async throws -> NativeE2EEDeviceSetup? {
        let status = try await status()
        guard status.enrolled else { return nil }
        let identity = try identity()
        let devices: NativeE2EEDeviceDirectory = try await business.request("e2ee/devices", query: [
            URLQueryItem(name: "deviceId", value: identity.deviceID),
        ])
        if let existing = devices.devices.first(where: { $0.deviceId == identity.deviceID }) {
            guard existing.publicKey == identity.publicKey else { throw NativeE2EEError.invalidIdentity }
            guard let state = NativeE2EEDeviceSetup.State(rawValue: existing.status), [.active, .pending, .revoked].contains(state) else {
                throw NativeE2EEError.deviceNotAuthorized
            }
            try await publishIfActive(state, status: status, identity: identity)
            return NativeE2EEDeviceSetup(fingerprint: identity.fingerprint, state: state)
        }
        guard status.deviceReady else {
            return NativeE2EEDeviceSetup(fingerprint: identity.fingerprint, state: .awaitingFingerprint)
        }
        guard register else { return NativeE2EEDeviceSetup(fingerprint: identity.fingerprint, state: .ready) }
        let state = try await registerDevice(identity)
        try await publishIfActive(state, status: status, identity: identity)
        return NativeE2EEDeviceSetup(fingerprint: identity.fingerprint, state: state)
    }

    private func publishIfActive(_ state: NativeE2EEDeviceSetup.State, status: NativeE2EEStatus, identity: NativeE2EEDeviceIdentity) async throws {
#if NATIVE_MLS_ENGINE
        if state == .active, status.conversations { try await publishDevicePackage(identity) }
#endif
    }

    private func registerDevice(_ identity: NativeE2EEDeviceIdentity) async throws -> NativeE2EEDeviceSetup.State {
        let challenge: NativeE2EEChallenge = try await business.request("e2ee/devices/challenges", method: "POST", body: [
            "action": .string("register"),
            "deviceId": .string(identity.deviceID),
            "publicKey": .string(identity.publicKey),
        ])
        let payload = Data(base64Encoded: challenge.signingPayload)
        guard let payload, let intent = try? JSONDecoder().decode(NativeE2EEIntent.self, from: payload),
              intent.domain == "im-app:e2ee:device-intent:v1", intent.userId == business.userID,
              intent.action == "register", intent.deviceId == identity.deviceID,
              intent.actorDeviceId.isEmpty, intent.publicKey == identity.publicKey,
              let state = NativeE2EEDeviceSetup.State(rawValue: intent.newStatus), state == .active || state == .pending,
              intent.challengeId == challenge.challengeId,
              let expiresAt = Date.parseISO8601(intent.expiresAt), expiresAt > Date() else { throw NativeE2EEError.invalidChallenge }
        let signature = try identity.privateKey.signature(for: payload)
        // The backend accepts the fixed-width IEEE P1363 r||s encoding (64 bytes),
        // matching WebCrypto's ECDSA output. DER would be rejected by the handler.
        let signatureBase64 = signature.rawRepresentation.base64EncodedString()
        let _: NativeE2EERevision = try await business.request("e2ee/devices/register", method: "POST", body: [
            "challengeToken": .string(challenge.challengeToken),
            "signature": .string(signatureBase64),
        ])
        return state
    }

    func requireDataPlane() throws {
        guard supportsDataPlane else { throw NativeE2EEError.unsupportedDataPlane }
    }

    #if NATIVE_MLS_ENGINE
    private func deviceScope(_ device: NativeE2EEDeviceIdentity) -> String {
        "\(business.configuration.baseURL.absoluteString)\n\(business.userID)\nmls-device-v2\n\(device.deviceID)"
    }

    private func publishDevicePackage(_ device: NativeE2EEDeviceIdentity) async throws {
        let scope = deviceScope(device)
        let key = NativeE2EESessionKey(scope: scope, peerUserID: "publication")
        var record = NativeE2EESessionStore.load(key) ?? NativeE2EESessionRecord()
        let now = Int(Date().timeIntervalSince1970)
        if record.packageBlockedUntil > now { return }
        let freshFor = record.packageAvailable >= 4 ? 3600 : 60
        if record.packageCheckedAt > now - freshFor { return }
        var available = record.packageAvailable
        var probe = true
        var blockedUntil = 0
        for _ in 0..<4 {
            if !probe && available >= 4 { break }
            probe = false
            let expiry = now + 6 * 24 * 60 * 60
            let command = Data(#"{"action":"generate_key_package"}"#.utf8)
            let reply = try await NativeMLS.shared.updateDevice(scope: scope, identity: "\(business.userID):\(device.deviceID)", operationID: UUID(), command: command)
            guard let result = try JSONSerialization.jsonObject(with: reply) as? [String: String], let value = result["key_package"],
                  let package = Data(base64Encoded: value), (1...8192).contains(package.count) else { throw NativeE2EEError.invalidIdentity }
            let digest = SHA256.hash(data: package).map { String(format: "%02x", $0) }.joined()
            let payload = try signaturePayload(["im-app:e2ee:mls-package-upload:v1", business.userID, device.deviceID, digest, String(expiry)])
            let signature = try device.privateKey.signature(for: payload).rawRepresentation.base64EncodedString()
            do {
                let uploaded: NativeE2EEPackageUpload = try await business.request("e2ee/key-packages/upload", method: "POST", body: [
                    "deviceId": .string(device.deviceID), "keyPackage": .string(value),
                    "expiresAt": .number(Double(expiry)), "signature": .string(signature),
                ])
                available = uploaded.available ?? (available + 1)
            } catch APIError.httpStatus(429) {
                blockedUntil = now + 15 * 60
                break
            }
        }
        record.packageAvailable = available
        record.packageCheckedAt = now
        record.packageBlockedUntil = blockedUntil
        try NativeE2EESessionStore.save(key, record)
    }

    /// The device vault holds KeyPackages and each separate MLS group state;
    /// conversation metadata binds that group to the server policy and peer.
    func prepareOutgoingText(_ text: String, conversationID: String, peerUserID: String, messageID: String) async throws -> NativeE2EEOutgoing {
        if business.userID > peerUserID { try await waitForPeerGroup(conversationID: conversationID, peerUserID: peerUserID) }
        for attempt in 0..<4 {
            do {
                return try await prepareOutgoingAttempt(text, conversationID: conversationID, peerUserID: peerUserID, messageID: messageID)
            } catch NativeE2EEError.peerHandshake where attempt < 3 {
                try await Task.sleep(nanoseconds: 800_000_000)
                if business.userID > peerUserID { try await waitForPeerGroup(conversationID: conversationID, peerUserID: peerUserID) }
            }
        }
        throw NativeE2EEError.peerHandshake
    }

    private func waitForPeerGroup(conversationID: String, peerUserID: String) async throws {
        let scope = "\(business.configuration.baseURL.absoluteString)\n\(business.userID)\n\(conversationID)"
        let sessionKey = NativeE2EESessionKey(scope: scope, peerUserID: peerUserID)
        let deadline = Date().addingTimeInterval(3)
        while Date() < deadline {
            if let record = NativeE2EESessionStore.load(sessionKey), !record.groupID.isEmpty { return }
            try await Task.sleep(nanoseconds: 300_000_000)
        }
    }

    private func prepareOutgoingAttempt(_ text: String, conversationID: String, peerUserID: String, messageID: String) async throws -> NativeE2EEOutgoing {
        try requireDataPlane()
        let pilot = try await status(peerUserID: peerUserID)
        guard pilot.enrolled && pilot.conversations else { throw NativeE2EEError.deviceNotAuthorized }
        let device = try identity()
        guard try await deviceSetup(register: true)?.state == .active else { throw NativeE2EEError.deviceNotAuthorized }
        let scope = "\(business.configuration.baseURL.absoluteString)\n\(business.userID)\n\(conversationID)"
        let sessionKey = NativeE2EESessionKey(scope: scope, peerUserID: peerUserID)
        var record = NativeE2EESessionStore.load(sessionKey) ?? NativeE2EESessionRecord()
        if record.groupID.isEmpty {
            let peer = try await claimPeerPackage(peerUserID: peerUserID, device: device)
            let create = try await advance(scope: scope, identity: "\(business.userID):\(device.deviceID)", sessionKey: sessionKey, record: &record, command: [
                "action": "create", "conversation": conversationID, "key_package": peer.keyPackage,
                "peer_identity": "\(peerUserID):\(peer.deviceId)", "expires_at": peer.expiresAt,
            ])
            guard let groupID = create["group_id"] as? String, let welcome = create["welcome"] as? String else { throw NativeE2EEError.invalidChallenge }
            record.groupID = groupID; record.welcome = welcome; record.peerDeviceID = peer.deviceId
            record.transcriptHash = try transcriptHash(conversationID: conversationID, groupID: groupID, peerUserID: peerUserID, deviceID: device.deviceID, peerDeviceID: peer.deviceId)
            let proposal: NativeE2EEProposal
            do {
                proposal = try await business.request("e2ee/conversations/proposals", method: "POST", body: [
                    "deviceId": .string(device.deviceID), "peerUserId": .string(peerUserID), "transcriptHash": .string(record.transcriptHash),
                ])
            } catch APIError.httpStatus(409) {
                throw NativeE2EEError.peerHandshake
            }
            let detail: NativeE2EEProposalDetail = try await business.request("e2ee/conversations/proposals/detail", query: [URLQueryItem(name: "proposalId", value: proposal.proposalId)])
            guard detail.proposalId == proposal.proposalId, detail.conversationId == conversationID,
                  detail.peerUserId == peerUserID, detail.transcriptHash == proposal.transcriptHash,
                  detail.policyRevision == proposal.policyRevision, detail.status == "pending",
                  let signingPayload = Data(base64Encoded: detail.signingPayload),
                  let intent = try? JSONSerialization.jsonObject(with: signingPayload) as? [String: Any],
                  intent["domain"] as? String == "im-app:e2ee:conversation-transcript:v1",
                  intent["proposalId"] as? String == proposal.proposalId,
                  intent["conversationId"] as? String == conversationID,
                  intent["transcriptHash"] as? String == proposal.transcriptHash else { throw NativeE2EEError.invalidChallenge }
            let signature = try device.privateKey.signature(for: signingPayload).rawRepresentation.base64EncodedString()
            let _: NativeE2EERevision = try await business.request("e2ee/conversations/proposals/sign", method: "POST", body: [
                "proposalId": .string(proposal.proposalId), "deviceId": .string(device.deviceID), "signature": .string(signature),
            ])
            record.proposalID = proposal.proposalId; record.policyRevision = proposal.policyRevision
            let _ = try await advance(scope: scope, identity: "\(business.userID):\(device.deviceID)", sessionKey: sessionKey, record: &record, command: [
                "action": "bind_group", "conversation": conversationID, "group_id": groupID,
                "transcript_hash": record.transcriptHash, "policy_revision": proposal.policyRevision,
            ])
            try NativeE2EESessionStore.save(sessionKey, record)
            return NativeE2EEOutgoing(welcome: NativeE2EEWireEnvelope(businessKey: "e2ee_welcome", version: 1, conversationId: conversationID, messageId: nil, peerUserId: peerUserID, senderDeviceId: device.deviceID, proposalId: proposal.proposalId, transcriptHash: record.transcriptHash, policyRevision: proposal.policyRevision, groupId: groupID, protocolMessage: nil, welcome: welcome), ciphertext: nil)
        }
        let detail: NativeE2EEProposalDetail = try await business.request("e2ee/conversations/proposals/detail", query: [URLQueryItem(name: "proposalId", value: record.proposalID)])
        guard detail.conversationId == conversationID, detail.transcriptHash == record.transcriptHash else { throw NativeE2EEError.invalidChallenge }
        if detail.status != "active" {
            guard detail.status == "pending", !record.groupID.isEmpty, !record.welcome.isEmpty else { throw NativeE2EEError.deviceNotAuthorized }
            return NativeE2EEOutgoing(welcome: NativeE2EEWireEnvelope(businessKey: "e2ee_welcome", version: 1, conversationId: conversationID, messageId: nil, peerUserId: peerUserID, senderDeviceId: device.deviceID, proposalId: record.proposalID, transcriptHash: record.transcriptHash, policyRevision: record.policyRevision, groupId: record.groupID, protocolMessage: nil, welcome: record.welcome), ciphertext: nil)
        }
        record.policyRevision = detail.policyRevision
        let result = try await advance(scope: scope, identity: "\(business.userID):\(device.deviceID)", sessionKey: sessionKey, record: &record, command: [
            "action": "send", "conversation": conversationID, "group_id": record.groupID, "message": messageID,
            "transcript_hash": record.transcriptHash, "policy_revision": record.policyRevision, "text": text,
        ])
        guard let ciphertext = result["ciphertext"] as? String else { throw NativeE2EEError.invalidChallenge }
        try NativeE2EESessionStore.save(sessionKey, record)
        try rememberOutgoing(text, messageID: messageID)
        return NativeE2EEOutgoing(welcome: nil, ciphertext: NativeE2EEWireEnvelope(businessKey: "e2ee_message", version: 1, conversationId: conversationID, messageId: messageID, peerUserId: nil, senderDeviceId: device.deviceID, proposalId: nil, transcriptHash: record.transcriptHash, policyRevision: record.policyRevision, groupId: record.groupID, protocolMessage: ciphertext, welcome: nil))
    }

    func outgoingPlaintext(_ messageID: String) -> String? {
        let key = NativeE2EESessionKey(scope: business.configuration.baseURL.absoluteString + "\n" + business.userID, peerUserID: "outgoing-plaintext")
        guard !messageID.isEmpty, let text = NativeE2EESessionStore.load(key)?.seen[messageID], !text.isEmpty else { return nil }
        return text
    }

    private func rememberOutgoing(_ text: String, messageID: String) throws {
        guard !messageID.isEmpty, !text.isEmpty else { return }
        let key = NativeE2EESessionKey(scope: business.configuration.baseURL.absoluteString + "\n" + business.userID, peerUserID: "outgoing-plaintext")
        var record = NativeE2EESessionStore.load(key) ?? NativeE2EESessionRecord()
        record.seen[messageID] = text
        if record.seen.count > 500 {
            for name in record.seen.keys.sorted().prefix(record.seen.count - 500) { record.seen.removeValue(forKey: name) }
        }
        try NativeE2EESessionStore.save(key, record)
    }

    func waitForActive(conversationID: String, peerUserID: String) async throws {
        let scope = "\(business.configuration.baseURL.absoluteString)\n\(business.userID)\n\(conversationID)"
        guard let record = NativeE2EESessionStore.load(NativeE2EESessionKey(scope: scope, peerUserID: peerUserID)), !record.proposalID.isEmpty else { throw NativeE2EEError.invalidChallenge }
        let deadline = Date().addingTimeInterval(15)
        while Date() < deadline {
            let detail: NativeE2EEProposalDetail = try await business.request("e2ee/conversations/proposals/detail", query: [URLQueryItem(name: "proposalId", value: record.proposalID)])
            if detail.status == "active" {
                guard detail.transcriptHash == record.transcriptHash else { throw NativeE2EEError.invalidChallenge }
                return
            }
            try await Task.sleep(nanoseconds: 400_000_000)
        }
        throw NativeE2EEError.deviceNotAuthorized
    }

    #if NATIVE_MLS_ENGINE
    /// Validates and consumes an incoming native MLS control/message envelope.
    /// Welcome is acknowledged as a control message; application messages
    /// return their authenticated plaintext for presentation.
    func resolveIncoming(_ envelope: NativeE2EEWireEnvelope, conversationID: String, messageID: String, senderUserID: String) async throws -> String? {
        guard envelope.validate(for: conversationID, message: envelope.isMessage ? messageID : nil) else {
            throw NativeE2EEError.invalidChallenge
        }
        guard envelope.isWelcome || envelope.senderDeviceId?.isEmpty == false else { throw NativeE2EEError.invalidChallenge }
        let device = try identity()
        let peer = senderUserID == business.userID ? envelope.peerUserId ?? "" : senderUserID
        guard !peer.isEmpty, peer != business.userID else { return nil }
        let scope = "\(business.configuration.baseURL.absoluteString)\n\(business.userID)\n\(conversationID)"
        let sessionKey = NativeE2EESessionKey(scope: scope, peerUserID: peer)
        var record = NativeE2EESessionStore.load(sessionKey) ?? NativeE2EESessionRecord()
        if envelope.isWelcome {
            guard envelope.peerUserId == business.userID, let proposalID = envelope.proposalId,
                  let welcome = envelope.welcome, let groupID = envelope.groupId,
                  let senderDeviceID = envelope.senderDeviceId else { throw NativeE2EEError.invalidChallenge }
            if !record.groupID.isEmpty {
                guard record.groupID == groupID, record.proposalID == proposalID, record.transcriptHash == envelope.transcriptHash else { throw NativeE2EEError.invalidChallenge }
                return nil
            }
            let detail: NativeE2EEProposalDetail = try await business.request("e2ee/conversations/proposals/detail", query: [URLQueryItem(name: "proposalId", value: proposalID)])
            guard detail.status == "pending" || detail.status == "active", detail.conversationId == conversationID,
                  detail.peerUserId == peer, detail.transcriptHash == envelope.transcriptHash,
                  detail.policyRevision == envelope.policyRevision else { throw NativeE2EEError.invalidChallenge }
            let joined = try await advance(scope: scope, identity: "\(business.userID):\(device.deviceID)", sessionKey: sessionKey, record: &record, command: [
                "action": "join", "conversation": conversationID, "welcome": welcome, "group_id": groupID,
                "peer_identity": "\(peer):\(senderDeviceID)", "transcript_hash": envelope.transcriptHash,
                "policy_revision": envelope.policyRevision,
            ])
            _ = joined
            record.groupID = groupID; record.peerDeviceID = senderDeviceID; record.proposalID = proposalID
            record.transcriptHash = envelope.transcriptHash; record.policyRevision = envelope.policyRevision; record.welcome = welcome
            if detail.status == "pending", let payload = Data(base64Encoded: detail.signingPayload) {
                let signature = try device.privateKey.signature(for: payload).rawRepresentation.base64EncodedString()
                let _: NativeE2EERevision = try await business.request("e2ee/conversations/proposals/sign", method: "POST", body: [
                    "proposalId": .string(proposalID), "deviceId": .string(device.deviceID), "signature": .string(signature),
                ])
            }
            try NativeE2EESessionStore.save(sessionKey, record)
            return nil
        }
        guard envelope.messageId == messageID, let senderDeviceID = envelope.senderDeviceId,
              let ciphertext = envelope.protocolMessage, !record.groupID.isEmpty,
              record.transcriptHash == envelope.transcriptHash, record.policyRevision == envelope.policyRevision else { throw NativeE2EEError.invalidChallenge }
        if let cached = record.seen[messageID] { return cached }
        let result = try await advance(scope: scope, identity: "\(business.userID):\(device.deviceID)", sessionKey: sessionKey, record: &record, command: [
            "action": "receive", "conversation": conversationID, "group_id": record.groupID, "message": messageID,
            "transcript_hash": envelope.transcriptHash, "policy_revision": envelope.policyRevision,
            "sender": "\(peer):\(senderDeviceID)", "ciphertext": ciphertext,
        ])
        guard let text = result["text"] as? String else { throw NativeE2EEError.invalidChallenge }
        try rememberOutgoing(text, messageID: messageID)
        record.seen[messageID] = text
        if record.seen.count > 500 {
            for key in record.seen.keys.sorted().prefix(record.seen.count - 500) { record.seen.removeValue(forKey: key) }
        }
        try NativeE2EESessionStore.save(sessionKey, record)
        return text
    }
    #endif

    private func advance(scope: String, identity: String, sessionKey: NativeE2EESessionKey, record: inout NativeE2EESessionRecord, command: [String: Any]) async throws -> [String: Any] {
        let data = try JSONSerialization.data(withJSONObject: command, options: [.sortedKeys])
        let operation = Self.operationID(scope: scope, command: data)
        let reply: Data
        if let previous = record.operationID {
            reply = try await NativeMLS.shared.advance(scope: scope, identity: identity, operationID: operation, previousOperationID: previous, command: data)
            record.operationID = operation
            try NativeE2EESessionStore.save(sessionKey, record)
        } else {
            reply = try await NativeMLS.shared.updateDevice(scope: try deviceScope(self.identity()), identity: identity, operationID: operation, command: data)
        }
        guard let object = try JSONSerialization.jsonObject(with: reply) as? [String: Any] else { throw NativeE2EEError.invalidChallenge }
        return object
    }

    private static func operationID(scope: String, command: Data) -> UUID {
        let bytes = Array(SHA256.hash(data: Data((scope + "\n").utf8) + command).prefix(16))
        return UUID(uuid: (bytes[0], bytes[1], bytes[2], bytes[3], bytes[4], bytes[5], bytes[6], bytes[7], bytes[8], bytes[9], bytes[10], bytes[11], bytes[12], bytes[13], bytes[14], bytes[15]))
    }

    private func claimPeerPackage(peerUserID: String, device: NativeE2EEDeviceIdentity) async throws -> NativeE2EEClaimedPackage {
        let directory: NativeE2EEPeerDirectory = try await business.request("e2ee/peer-devices", query: [URLQueryItem(name: "userId", value: peerUserID)])
        guard let peer = directory.devices.first(where: { $0.status == "active" }) else { throw NativeE2EEError.deviceNotAuthorized }
        let requestID = UUID().uuidString.lowercased(); let expires = Int(Date().timeIntervalSince1970) + 120
        let payload = Data("[\"im-app:e2ee:mls-package-claim:v1\",\"\(business.userID)\",\"\(business.sessionID)\",\"\(device.deviceID)\",\"\(peerUserID)\",\"\(peer.deviceId)\",\"\(peer.fingerprint)\",\"\(requestID)\",\"\(expires)\"]".utf8)
        let signature = try device.privateKey.signature(for: payload).rawRepresentation.base64EncodedString()
        let claimed: NativeE2EEClaimedPackage = try await business.request("e2ee/key-packages/claim", method: "POST", body: [
            "deviceId": .string(device.deviceID), "peerUserId": .string(peerUserID), "peerDeviceId": .string(peer.deviceId),
            "peerKeyFingerprint": .string(peer.fingerprint), "requestId": .string(requestID), "proofExpiresAt": .number(Double(expires)), "signature": .string(signature),
        ])
        guard claimed.userId == peerUserID, claimed.deviceId == peer.deviceId,
              claimed.devicePublicKey == peer.publicKey, claimed.expiresAt > Int(Date().timeIntervalSince1970),
              let package = Data(base64Encoded: claimed.keyPackage), package.count <= 8192,
              let publicBytes = Data(base64Encoded: claimed.devicePublicKey), publicBytes.count == 65,
              let signatureBytes = Data(base64Encoded: claimed.signature), let p1363 = try? P256.Signing.ECDSASignature(rawRepresentation: signatureBytes) else { throw NativeE2EEError.invalidChallenge }
        let digest = SHA256.hash(data: package).map { String(format: "%02x", $0) }.joined()
        let uploadPayload = Data("[\"im-app:e2ee:mls-package-upload:v1\",\"\(peerUserID)\",\"\(peer.deviceId)\",\"\(digest)\",\"\(claimed.expiresAt)\"]".utf8)
        let signingKey = try P256.Signing.PublicKey(x963Representation: publicBytes)
        guard signingKey.isValidSignature(p1363, for: uploadPayload) else { throw NativeE2EEError.invalidChallenge }
        return claimed
    }

    private func transcriptHash(conversationID: String, groupID: String, peerUserID: String, deviceID: String, peerDeviceID: String) throws -> String {
        let value = "{\"conversationId\":\"\(conversationID)\",\"groupId\":\"\(groupID)\",\"userId\":\"\(business.userID)\",\"peerUserId\":\"\(peerUserID)\",\"deviceId\":\"\(deviceID)\",\"peerDeviceId\":\"\(peerDeviceID)\"}"
        return SHA256.hash(data: Data(value.utf8)).map { String(format: "%02x", $0) }.joined()
    }

    private func signaturePayload(_ fields: [String]) throws -> Data {
        try JSONSerialization.data(withJSONObject: fields, options: [.fragmentsAllowed])
    }
    #endif
}

private struct NativeE2EEDeviceDirectory: Decodable, Sendable {
    struct Device: Decodable, Sendable { let deviceId: String; let publicKey: String; let status: String }
    let devices: [Device]
}

private struct NativeE2EEChallenge: Decodable, Sendable {
    let signingPayload: String
    let challengeToken: String
    let challengeId: String
}

private struct NativeE2EEIntent: Decodable, Sendable {
    let domain: String
    let userId: String
    let action: String
    let deviceId: String
    let actorDeviceId: String
    let publicKey: String
    let newStatus: String
    let challengeId: String
    let expiresAt: String
}

private struct NativeE2EERevision: Decodable, Sendable { let revision: Int }

#if NATIVE_MLS_ENGINE
struct NativeE2EEOutgoing: Sendable {
    let welcome: NativeE2EEWireEnvelope?
    let ciphertext: NativeE2EEWireEnvelope?

    func serializedEnvelope(_ envelope: NativeE2EEWireEnvelope) throws -> String {
        var value: [String: Any] = [
            "businessKey": envelope.businessKey, "version": envelope.version,
            "conversationId": envelope.conversationId, "transcriptHash": envelope.transcriptHash,
            "policyRevision": envelope.policyRevision,
        ]
        if envelope.isWelcome {
            value["peerUserId"] = envelope.peerUserId ?? ""
            value["senderDeviceId"] = envelope.senderDeviceId ?? ""
            value["proposalId"] = envelope.proposalId ?? ""
            value["groupId"] = envelope.groupId ?? ""
            value["welcome"] = envelope.welcome ?? ""
        } else {
            value["messageId"] = envelope.messageId ?? ""
            value["senderDeviceId"] = envelope.senderDeviceId ?? ""
            value["protocolMessage"] = envelope.protocolMessage ?? ""
        }
        let data = try JSONSerialization.data(withJSONObject: value, options: [.sortedKeys])
        return String(decoding: data, as: UTF8.self)
    }
}

private struct NativeE2EEPeerDirectory: Decodable, Sendable {
    struct Device: Decodable, Sendable {
        let deviceId: String
        let publicKey: String
        let fingerprint: String
        let status: String
    }
    let devices: [Device]
}

private struct NativeE2EEClaimedPackage: Decodable, Sendable {
    let userId: String
    let deviceId: String
    let devicePublicKey: String
    let keyPackage: String
    let expiresAt: Int
    let signature: String
}

private struct NativeE2EEProposal: Decodable, Sendable {
    let proposalId: String
    let transcriptHash: String
    let policyRevision: Int
}

private struct NativeE2EEProposalDetail: Decodable, Sendable {
    let proposalId: String
    let conversationId: String
    let peerUserId: String
    let transcriptHash: String
    let policyRevision: Int
    let status: String
    let signingPayload: String
}

private struct NativeE2EEPackageUpload: Decodable, Sendable {
    let packageHash: String
    let available: Int?
}

private struct NativeE2EESessionKey: Hashable, Sendable {
    let scope: String
    let peerUserID: String
}

private struct NativeE2EESessionRecord: Codable, Sendable {
    var operationID: UUID?
    var keyPackage = ""
    var packageUploadedUntil = 0
    var packageExpiresAt = 0
    var groupID = ""
    var peerDeviceID = ""
    var proposalID = ""
    var transcriptHash = ""
    var policyRevision = 0
    var welcome = ""
    var seen: [String: String] = [:]
    var packageAvailable = 0
    var packageCheckedAt = 0
    var packageBlockedUntil = 0

    private enum CodingKeys: String, CodingKey { case operationID, keyPackage, packageUploadedUntil, packageExpiresAt, groupID, peerDeviceID, proposalID, transcriptHash, policyRevision, welcome, seen, packageAvailable, packageCheckedAt, packageBlockedUntil }
    init() {}
    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        operationID = try c.decodeIfPresent(UUID.self, forKey: .operationID)
        keyPackage = try c.decodeIfPresent(String.self, forKey: .keyPackage) ?? ""
        packageUploadedUntil = try c.decodeIfPresent(Int.self, forKey: .packageUploadedUntil) ?? 0
        packageExpiresAt = try c.decodeIfPresent(Int.self, forKey: .packageExpiresAt) ?? 0
        groupID = try c.decodeIfPresent(String.self, forKey: .groupID) ?? ""
        peerDeviceID = try c.decodeIfPresent(String.self, forKey: .peerDeviceID) ?? ""
        proposalID = try c.decodeIfPresent(String.self, forKey: .proposalID) ?? ""
        transcriptHash = try c.decodeIfPresent(String.self, forKey: .transcriptHash) ?? ""
        policyRevision = try c.decodeIfPresent(Int.self, forKey: .policyRevision) ?? 0
        welcome = try c.decodeIfPresent(String.self, forKey: .welcome) ?? ""
        seen = try c.decodeIfPresent([String: String].self, forKey: .seen) ?? [:]
        packageAvailable = try c.decodeIfPresent(Int.self, forKey: .packageAvailable) ?? 0
        packageCheckedAt = try c.decodeIfPresent(Int.self, forKey: .packageCheckedAt) ?? 0
        packageBlockedUntil = try c.decodeIfPresent(Int.self, forKey: .packageBlockedUntil) ?? 0
    }
    func encode(to encoder: Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        try c.encodeIfPresent(operationID, forKey: .operationID)
        try c.encode(keyPackage, forKey: .keyPackage)
        try c.encode(packageUploadedUntil, forKey: .packageUploadedUntil)
        try c.encode(packageExpiresAt, forKey: .packageExpiresAt)
        try c.encode(groupID, forKey: .groupID)
        try c.encode(peerDeviceID, forKey: .peerDeviceID)
        try c.encode(proposalID, forKey: .proposalID)
        try c.encode(transcriptHash, forKey: .transcriptHash)
        try c.encode(policyRevision, forKey: .policyRevision)
        try c.encode(welcome, forKey: .welcome)
        try c.encode(seen, forKey: .seen)
        try c.encode(packageAvailable, forKey: .packageAvailable)
        try c.encode(packageCheckedAt, forKey: .packageCheckedAt)
        try c.encode(packageBlockedUntil, forKey: .packageBlockedUntil)
    }
}

private enum NativeE2EESessionStore {
    private static let service = (Bundle.main.bundleIdentifier ?? "com.im.nativebootstrap.staging") + ".e2ee.sessions"
    static func load(_ session: NativeE2EESessionKey) -> NativeE2EESessionRecord? {
        guard let data = read(session), let record = try? JSONDecoder().decode(NativeE2EESessionRecord.self, from: data) else { return nil }
        return record
    }
    static func save(_ session: NativeE2EESessionKey, _ record: NativeE2EESessionRecord) throws {
        let data = try JSONEncoder().encode(record)
        var query = attributes(session)
        query[kSecValueData as String] = data
        let status = SecItemAdd(query as CFDictionary, nil)
        if status == errSecDuplicateItem {
            guard SecItemUpdate(attributes(session) as CFDictionary, [kSecValueData as String: data] as CFDictionary) == errSecSuccess else { throw NativeE2EEError.invalidIdentity }
        } else if status != errSecSuccess { throw NativeE2EEError.invalidIdentity }
    }
    private static func read(_ session: NativeE2EESessionKey) -> Data? {
        var query = attributes(session)
        query[kSecReturnData as String] = true
        query[kSecMatchLimit as String] = kSecMatchLimitOne
        var result: CFTypeRef?
        guard SecItemCopyMatching(query as CFDictionary, &result) == errSecSuccess else { return nil }
        return result as? Data
    }
    private static func attributes(_ session: NativeE2EESessionKey) -> [String: Any] {
        let identity = Data((session.scope + "\n" + session.peerUserID).utf8)
        let account = SHA256.hash(data: identity).map { String(format: "%02x", $0) }.joined()
        return [kSecClass as String: kSecClassGenericPassword, kSecAttrService as String: service,
                kSecAttrAccount as String: account, kSecAttrSynchronizable as String: false,
                kSecAttrAccessible as String: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly]
    }
}
#endif

private final class NativeE2EEIdentityStore: Sendable {
    private let service = (Bundle.main.bundleIdentifier ?? "com.im.nativebootstrap.staging") + ".e2ee.identity"
    private let account: String

    init(scope: String) {
        account = Data(SHA256.hash(data: Data(scope.utf8))).base64EncodedString()
    }

    func loadOrCreate() throws -> NativeE2EEDeviceIdentity {
        if let data = try read() {
            guard let saved = try? JSONDecoder().decode(SavedIdentity.self, from: data),
                  UUID(uuidString: saved.deviceID)?.uuidString.lowercased() == saved.deviceID,
                  let raw = Data(base64Encoded: saved.privateKey),
                  let key = try? P256.Signing.PrivateKey(rawRepresentation: raw) else { throw NativeE2EEError.invalidIdentity }
            return Self.identity(deviceID: saved.deviceID, key: key)
        }
        let key = P256.Signing.PrivateKey()
        let saved = SavedIdentity(deviceID: UUID().uuidString.lowercased(), privateKey: key.rawRepresentation.base64EncodedString())
        try write(JSONEncoder().encode(saved))
        return Self.identity(deviceID: saved.deviceID, key: key)
    }

    private static func identity(deviceID: String, key: P256.Signing.PrivateKey) -> NativeE2EEDeviceIdentity {
        let raw = key.publicKey.x963Representation
        let publicKey = raw.base64EncodedString()
        let digest = SHA256.hash(data: raw)
        let fingerprint = digest.map { String(format: "%02x", $0) }.joined()
        return NativeE2EEDeviceIdentity(deviceID: deviceID, publicKey: publicKey, fingerprint: fingerprint, privateKey: key)
    }

    private struct SavedIdentity: Codable { let deviceID: String; let privateKey: String }

    private var query: [String: Any] {
        [kSecClass as String: kSecClassGenericPassword,
         kSecAttrService as String: service,
         kSecAttrAccount as String: account,
         kSecAttrSynchronizable as String: false]
    }

    private func read() throws -> Data? {
        var request = query
        request[kSecReturnData as String] = true
        request[kSecMatchLimit as String] = kSecMatchLimitOne
        var result: CFTypeRef?
        let status = SecItemCopyMatching(request as CFDictionary, &result)
        if status == errSecItemNotFound { return nil }
        guard status == errSecSuccess, let data = result as? Data else { throw NativeE2EEError.invalidIdentity }
        return data
    }

    private func write(_ data: Data) throws {
        let attributes: [String: Any] = [
            kSecValueData as String: data,
            kSecAttrAccessible as String: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly,
        ]
        let status = SecItemAdd(query.merging(attributes) { _, next in next } as CFDictionary, nil)
        guard status == errSecSuccess else { throw NativeE2EEError.invalidIdentity }
    }
}

private extension Date {
    static func parseISO8601(_ value: String) -> Date? {
        let formatter = ISO8601DateFormatter()
        formatter.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return formatter.date(from: value) ?? ISO8601DateFormatter().date(from: value)
    }
}
