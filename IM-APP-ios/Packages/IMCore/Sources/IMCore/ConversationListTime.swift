import Foundation

/// 会话列表右侧时间，和微信一致：
/// 今天 `HH:mm`，昨天 `昨天 HH:mm`，今年更早 `M月d日`，跨年 `yyyy年M月d日`。
public enum ConversationListTime {
    public static func label(for date: Date, now: Date = Date(), calendar: Calendar = .current) -> String {
        let clock = Self.clock(date, calendar: calendar)
        if calendar.isDate(date, inSameDayAs: now) {
            return clock
        }
        if let yesterday = calendar.date(byAdding: .day, value: -1, to: calendar.startOfDay(for: now)),
           calendar.isDate(date, inSameDayAs: yesterday) {
            return "昨天 \(clock)"
        }
        let month = calendar.component(.month, from: date)
        let day = calendar.component(.day, from: date)
        let monthDay = "\(month)月\(day)日"
        if calendar.component(.year, from: date) == calendar.component(.year, from: now) {
            return monthDay
        }
        return "\(calendar.component(.year, from: date))年\(monthDay)"
    }

    private static func clock(_ date: Date, calendar: Calendar) -> String {
        let hour = calendar.component(.hour, from: date)
        let minute = calendar.component(.minute, from: date)
        return String(format: "%02d:%02d", hour, minute)
    }
}
