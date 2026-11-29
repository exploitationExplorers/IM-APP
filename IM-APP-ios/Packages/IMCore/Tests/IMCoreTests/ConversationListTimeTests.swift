import XCTest
@testable import IMCore

final class ConversationListTimeTests: XCTestCase {
    private var calendar: Calendar!

    override func setUp() {
        super.setUp()
        var value = Calendar(identifier: .gregorian)
        value.timeZone = TimeZone(identifier: "Asia/Shanghai")!
        value.locale = Locale(identifier: "zh_CN")
        calendar = value
    }

    func testTodayShowsClockOnly() {
        let now = date(2026, 11, 27, 21, 0)
        XCTAssertEqual(ConversationListTime.label(for: date(2026, 11, 27, 20, 51), now: now, calendar: calendar), "20:51")
        XCTAssertEqual(ConversationListTime.label(for: date(2026, 11, 27, 9, 5), now: now, calendar: calendar), "09:05")
        XCTAssertEqual(ConversationListTime.label(for: date(2026, 11, 27, 0, 10), now: now, calendar: calendar), "00:10")
    }

    func testYesterdayKeepsClock() {
        let now = date(2026, 11, 27, 21, 0)
        XCTAssertEqual(ConversationListTime.label(for: date(2026, 11, 26, 17, 31), now: now, calendar: calendar), "昨天 17:31")
        let justAfterMidnight = date(2026, 11, 27, 0, 10)
        XCTAssertEqual(ConversationListTime.label(for: date(2026, 11, 26, 23, 50), now: justAfterMidnight, calendar: calendar), "昨天 23:50")
    }

    func testEarlierThisYearDropsClock() {
        let now = date(2026, 11, 27, 21, 0)
        XCTAssertEqual(ConversationListTime.label(for: date(2026, 11, 18, 17, 31), now: now, calendar: calendar), "11月18日")
        XCTAssertEqual(ConversationListTime.label(for: date(2026, 10, 28, 8, 0), now: now, calendar: calendar), "10月28日")
        XCTAssertEqual(ConversationListTime.label(for: date(2026, 1, 5, 8, 0), now: now, calendar: calendar), "1月5日")
    }

    func testPreviousYearIncludesYear() {
        let now = date(2026, 11, 27, 21, 0)
        XCTAssertEqual(ConversationListTime.label(for: date(2025, 11, 16, 12, 0), now: now, calendar: calendar), "2025年11月16日")
    }

    private func date(_ year: Int, _ month: Int, _ day: Int, _ hour: Int, _ minute: Int) -> Date {
        calendar.date(from: DateComponents(calendar: calendar, timeZone: calendar.timeZone, year: year, month: month, day: day, hour: hour, minute: minute))!
    }
}
