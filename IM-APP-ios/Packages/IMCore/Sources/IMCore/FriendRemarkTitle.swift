import Foundation

/// 好友备注的展示和会话列表搜索。
/// 列表标题用备注；搜索仍能用原昵称或最后一条消息找到这个人。
public enum FriendRemarkTitle {
    public static func display(remark: String, sdkTitle: String) -> String {
        let remark = remark.trimmingCharacters(in: .whitespacesAndNewlines)
        return remark.isEmpty ? sdkTitle : remark
    }

    public static func listMatches(keyword: String, remark: String, sdkTitle: String, preview: String) -> Bool {
        let key = keyword.trimmingCharacters(in: .whitespacesAndNewlines)
        if key.isEmpty { return true }
        let title = display(remark: remark, sdkTitle: sdkTitle)
        return contains(title, key) || contains(sdkTitle, key) || contains(preview, key)
    }

    private static func contains(_ value: String, _ key: String) -> Bool {
        value.range(of: key, options: [.caseInsensitive, .diacriticInsensitive]) != nil
    }
}
