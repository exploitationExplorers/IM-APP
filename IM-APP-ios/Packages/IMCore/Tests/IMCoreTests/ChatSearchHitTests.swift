import XCTest
@testable import IMCore

final class ChatSearchHitTests: XCTestCase {
    func testNicknameMatchStaysVisibleWhenBodyIsOnlyALine() {
        XCTAssertTrue(ChatSearchHit.matches(sender: "金猴 88", text: "————", keyword: "猴"))
        let row = ChatSearchHit.row(sender: "金猴 88", text: "————", time: "2026-11-26 21:03")
        XCTAssertEqual(row.title, "金猴 88")
        XCTAssertEqual(row.detail, "———— · 2026-11-26 21:03")
    }

    func testBodyMatchShowsSenderAndMessage() {
        let row = ChatSearchHit.row(sender: "少主", text: "猴羊 猴11", time: "2026-11-26 21:04")
        XCTAssertEqual(row.title, "少主")
        XCTAssertEqual(row.detail, "猴羊 猴11 · 2026-11-26 21:04")
    }

    func testMissingSenderFallsBackToMessageText() {
        let row = ChatSearchHit.row(sender: "  ", text: "猴羊 猴11", time: "")
        XCTAssertEqual(row.title, "猴羊 猴11")
        XCTAssertEqual(row.detail, "")
    }
}
