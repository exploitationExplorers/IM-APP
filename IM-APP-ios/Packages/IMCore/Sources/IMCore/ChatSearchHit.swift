import Foundation

/// 聊天记录搜索的命中展示。本地索引会命中正文，也会因为原文里带昵称而命中；
/// 列表如果只画正文，昵称对得上、正文是分隔线时，用户就看不到要找的人。
public enum ChatSearchHit {
    public static func matches(sender: String, text: String, keyword: String) -> Bool {
        let key = keyword.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        guard !key.isEmpty else { return false }
        return sender.lowercased().contains(key) || text.lowercased().contains(key)
    }

    public static func row(sender: String, text: String, time: String) -> (title: String, detail: String) {
        let who = sender.trimmingCharacters(in: .whitespacesAndNewlines)
        let body = text.trimmingCharacters(in: .whitespacesAndNewlines)
        let title = who.isEmpty ? (body.isEmpty ? "成员" : body) : who
        let preview = body.isEmpty || body == title ? "" : body
        let detail = [preview, time.trimmingCharacters(in: .whitespacesAndNewlines)].filter { !$0.isEmpty }.joined(separator: " · ")
        return (title, detail)
    }
}
