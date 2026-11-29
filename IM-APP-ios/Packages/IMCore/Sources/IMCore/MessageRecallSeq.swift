import Foundation

/// 撤回要用服务端序号。原生发送回调经常先成功、seq 仍是 0，序号可能只留在序列化消息里。
public enum MessageRecallSeq {
    public static func resolve(itemSeq: Int, serialized: String) -> Int {
        if itemSeq > 0 { return itemSeq }
        guard let data = serialized.data(using: .utf8),
              let object = try? JSONSerialization.jsonObject(with: data) as? [String: Any] else { return 0 }
        for key in ["seq", "Seq"] {
            if let number = object[key] as? NSNumber {
                let value = number.int64Value
                if value > 0 && value <= Int64(Int.max) { return Int(value) }
            }
        }
        return 0
    }
}
