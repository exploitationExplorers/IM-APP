import Foundation
import IMCore

/// 账号级转发用例：持久化幂等批次、提交、核对结果与图片缓存重绑。
/// 不拥有 SDK；生命周期及账号代次由 NativeIMService 注入。
@MainActor
final class NativeForwardDeliveryCoordinator {
    private let context: NativeBusinessContext
    private let ledger: ForwardSubmissionLedger
    private let ownerIsActive: () -> Bool
    private let onChange: () -> Void
    private var tasks: [String: Task<Void, Never>] = [:]
    private var notices: [String: String] = [:]
    private var stopped = false

    init(context: NativeBusinessContext, accountDirectory: URL,
         ownerIsActive: @escaping () -> Bool, onChange: @escaping () -> Void) {
        self.context = context
        ledger = ForwardSubmissionLedger(file: accountDirectory.appendingPathComponent("outbox/forward-submissions.json"))
        self.ownerIsActive = ownerIsActive
        self.onChange = onChange
    }

    func submissions() async throws -> [NativeForwardSubmission] {
        try requireActive()
        let rows = try await ledger.submissions()
        try requireActive()
        return rows
    }

    func save(_ submission: NativeForwardSubmission) async throws {
        try requireActive()
        try await ledger.save(submission)
        try requireActive()
    }

    func isRunning(_ key: String) -> Bool { tasks[key] != nil }

    func takeNotice(in conversationID: String) -> String? {
        notices.removeValue(forKey: conversationID)
    }

    func stop() async {
        stopped = true
        tasks.values.forEach { $0.cancel() }
        tasks.removeAll()
        notices.removeAll()
        await ledger.stop()
    }

    func dispatch(_ submission: NativeForwardSubmission) {
        guard !stopped, ownerIsActive(), tasks[submission.key] == nil else { return }
        tasks[submission.key] = Task { [weak self] in
            guard let self = self else { return }
            defer { self.tasks[submission.key] = nil }
            do {
                try self.requireActive()
                guard try await self.submissions().contains(where: { $0.key == submission.key && $0.body == submission.body }) else {
                    throw APIError.invalidResponse
                }
                if submission.accepted == nil { try await self.prepareGroups(submission) }
                let cacheEpoch = await NativeImageCache.shared.mutationEpoch()
                try self.requireActive()
                let accepted: NativeForwardAccepted = try await self.context.request("forward-batches", method: "POST", body: submission.body)
                try self.requireActive()
                guard ForwardBatchReceiptPolicy.isAccepted(status: accepted.status, batchID: accepted.batchId, taskIDs: accepted.taskIds),
                      accepted.taskIds.count == Set(submission.messageIDs).count else { throw APIError.invalidResponse }
                try await self.ledger.record(accepted, for: submission)
                try self.requireActive()
                self.onChange()
                // 缓存仅是优化：失败不能推翻已经持久化的服务端受理结果。
                var initial: [String: NativeForwardProgress] = [:]
                do { initial = try await self.rebindImages(submission, accepted: accepted, cacheEpoch: cacheEpoch) }
                catch { try self.requireActive() }
                let outcome = try await self.confirmDelivery(submission, accepted: accepted, initial: initial)
                try self.requireActive()
                self.notices[submission.sourceConversationID] = outcome
                self.onChange()
            } catch APIError.business(code: -1, message: let message) {
                guard !self.stopped, self.ownerIsActive(), !Task.isCancelled else { return }
                self.notices[submission.sourceConversationID] = message
                self.onChange()
            } catch APIError.business(code: 1, message: "invalid forward request: no eligible targets") {
                guard !self.stopped, self.ownerIsActive(), !Task.isCancelled else { return }
                // 多消息批次可在拒绝前已提交一部分，继续保留原批次用于核对。
                self.notices[submission.sourceConversationID] = "接收对象当前不可用。部分消息可能已发送，请先查看聊天记录。"
                self.onChange()
            } catch {
                guard !self.stopped, self.ownerIsActive(), !Task.isCancelled else { return }
                self.notices[submission.sourceConversationID] = "暂未确认转发结果，请稍后查看聊天记录。"
                self.onChange()
            }
        }
    }

    private func prepareGroups(_ submission: NativeForwardSubmission) async throws {
        guard case .array(let values)? = submission.body["targetGroupIds"] else { return }
        let ids = try values.map { value -> String in
            guard case .string(let id) = value else { throw APIError.invalidResponse }
            return id
        }
        // Legacy business groups may still need SDK membership repair. This work is
        // account-owned and runs after the picker has durably queued the submission.
        for start in stride(from: 0, to: ids.count, by: 6) {
            try requireActive()
            try await withThrowingTaskGroup(of: Void.self) { group in
                for id in ids[start..<min(start + 6, ids.count)] {
                    group.addTask { @MainActor in
                        try self.requireActive()
                        do {
                            let peer: NativeGroupPeer = try await self.context.request("im/groups/\(id)")
                            if let refusal = ForwardGroupRestriction.check(canChat: peer.canChat, denyReason: peer.denyReason) {
                                throw APIError.business(code: -1, message: refusal.notice(groupName: peer.name ?? ""))
                            }
                        } catch let error as APIError where error.isNotFound {
                            throw APIError.business(code: -1, message: "群聊不存在或您已不在群内，无法转发消息。")
                        } catch APIError.business(code: 1, message: "群聊不存在或无权访问") {
                            throw APIError.business(code: -1, message: "群聊不存在或您已不在群内，无法转发消息。")
                        }
                        try self.requireActive()
                    }
                }
                try await group.waitForAll()
            }
        }
    }

    private func requireActive() throws {
        try Task.checkCancellation()
        guard !stopped, ownerIsActive() else { throw APIError.cancelled }
    }

    private func progress(_ id: String, submission: NativeForwardSubmission) async throws -> NativeForwardProgress {
        try requireActive()
        let result: NativeForwardProgress = try await context.request("forward-task-progress", query: [URLQueryItem(name: "taskId", value: id)])
        try requireActive()
        guard result.id == id, submission.messageIDs.contains(result.sourceClientMsgId) else { throw APIError.invalidResponse }
        return result
    }

    private func confirmDelivery(_ submission: NativeForwardSubmission, accepted: NativeForwardAccepted,
                                 initial: [String: NativeForwardProgress]) async throws -> String {
        var remaining = Set(accepted.taskIds)
        var latest: [String: NativeForwardProgress] = [:]
        let deadline = Date().addingTimeInterval(30)
        for attempt in 0..<30 {
            for id in remaining.sorted() {
                try requireActive()
                guard Date() < deadline else { return Self.notice(for: latest, accepted: accepted) }
                let result: NativeForwardProgress
                if attempt == 0, let cached = initial[id] { result = cached }
                else { result = try await progress(id, submission: submission) }
                latest[id] = result
                switch result.deliveryState {
                case .success, .failure: remaining.remove(id)
                case .unconfirmed, .pending: break
                }
            }
            if remaining.isEmpty { return Self.notice(for: latest, accepted: accepted) }
            if attempt < 29 { try await Task.sleep(nanoseconds: 1_000_000_000) }
        }
        return Self.notice(for: latest, accepted: accepted)
    }

    private func rebindImages(_ submission: NativeForwardSubmission, accepted: NativeForwardAccepted,
                              cacheEpoch: UUID) async throws -> [String: NativeForwardProgress] {
        guard case .array(let sources)? = submission.body["messages"] else { return [:] }
        var originals: [String: ForwardMessageSnapshot] = [:]
        var initial: [String: NativeForwardProgress] = [:]
        for value in sources {
            guard case .object(let row) = value, case .string(let id)? = row["sourceClientMsgId"],
                  let snapshot = row["sourceSnapshot"], submission.messageIDs.contains(id) else { continue }
            originals[id] = try JSONDecoder().decode(ForwardMessageSnapshot.self, from: JSONEncoder().encode(snapshot))
        }
        let policy = context.media
        for id in accepted.taskIds {
            let result = try await progress(id, submission: submission)
            initial[id] = result
            guard let original = originals[result.sourceClientMsgId] else { continue }
            for (source, archived) in original.imageCopies(to: result.sourceSnapshot) {
                guard policy.absolute(source)?.scheme == "https", policy.absolute(archived)?.scheme == "https" else { continue }
                for variant in [MediaURLPolicy.Variant.list, .preview] {
                    try requireActive()
                    await NativeImageCache.shared.aliasCached(from: policy.cacheIdentity(policy.image(source, variant: variant)),
                        to: policy.cacheIdentity(policy.image(archived, variant: variant)), expectedEpoch: cacheEpoch)
                    try requireActive()
                }
            }
        }
        return initial
    }

    private static func notice(for results: [String: NativeForwardProgress], accepted: NativeForwardAccepted) -> String {
        let rows = accepted.taskIds.compactMap { results[$0] }
        guard rows.count == accepted.taskIds.count,
              rows.allSatisfy({ $0.deliveryState == .success || $0.deliveryState == .failure }),
              rows.allSatisfy({ $0.targetCount > 0 && $0.successCount >= 0 && $0.successCount <= $0.targetCount }) else {
            return "转发结果尚未全部确认，请稍后查看聊天记录。"
        }
        if rows.allSatisfy({ $0.deliveryState == .success }) { return "转发成功" }
        let sent = rows.reduce(0) { $0 + $1.successCount }
        let notSent = rows.reduce(0) { $0 + $1.targetCount - $1.successCount }
        if sent > 0 { return "部分成功：已送出 \(sent) 条，\(notSent) 条未送达。请查看目标会话，避免重复转发。" }
        return "转发未送达，请检查接收对象的群状态或发言权限。"
    }
}


extension NativeBusinessContext {
    /// Public group numbers use details; internal UUIDs require the IM resolver.
    /// Every selected group must pass before the caller creates any outgoing messages.
    func validateForwardGroups(_ targets: [String: String]) async throws {
        let groups = targets.sorted { $0.key < $1.key }
        var refusals: [String] = []
        for start in stride(from: 0, to: groups.count, by: 6) {
            try Task.checkCancellation()
            let result = try await withThrowingTaskGroup(of: String?.self) { tasks in
                for (id, name) in groups[start..<min(start + 6, groups.count)] {
                    tasks.addTask { @MainActor in try await self.forwardGroupRefusal(id: id, name: name) }
                }
                var notices: [String] = []
                for try await notice in tasks { if let notice { notices.append(notice) } }
                return notices
            }
            refusals += result
        }
        try Task.checkCancellation()
        if !refusals.isEmpty {
            throw APIError.business(code: -1, message: refusals.sorted().joined(separator: "\n"))
        }
    }

    private func forwardGroupRefusal(id: String, name: String) async throws -> String? {
        guard !id.isEmpty, id.utf8.count <= 64, !id.contains("/") else { throw APIError.invalidResponse }
        if UUID(uuidString: id) != nil {
            return try await forwardGroupPeerRefusal(id: id, name: name)
        }
        do {
            let group: NativeGroup = try await request("groups/\(id)")
            return ForwardGroupRestriction.check(canChat: group.canChat, denyReason: group.denyReason,
                status: group.status, allMuted: group.allMuted == true, role: group.managementRole)?
                .notice(groupName: name.isEmpty ? group.name : name)
        } catch let error as APIError where error.isNotFound || error == .business(code: 1, message: "群不存在或无权访问") {
            // Distinguish a recently dissolved group from lost membership after list loading.
            return try await forwardGroupPeerRefusal(id: id, name: name)
        }
    }

    private func forwardGroupPeerRefusal(id: String, name: String) async throws -> String? {
        let group: NativeGroupPeer
        do { group = try await request("im/groups/\(id)") }
        catch let error as APIError where error.isNotFound || error == .business(code: 1, message: "群聊不存在或无权访问") {
            return ForwardGroupRestriction.unavailable.notice(groupName: name)
        }
        return ForwardGroupRestriction.check(canChat: group.canChat, denyReason: group.denyReason)?
            .notice(groupName: name.isEmpty ? (group.name ?? "") : name)
    }
}
