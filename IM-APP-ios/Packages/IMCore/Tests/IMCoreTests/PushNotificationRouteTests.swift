import XCTest
@testable import IMCore

final class PushNotificationRouteTests: XCTestCase {
    let account = "11111111-1111-4111-8111-111111111111"
    let own = "11111111111141118111111111111111"
    let peer = "22222222222242228222222222222222"
    let group = "33333333333343338333333333333333"

    func testPrivateMessageOpensSenderForMatchingConversation() throws {
        let route = try XCTUnwrap(PushNotificationRoute(payload: ["accountID": account, "senderID": peer, "conversationID": "si_" + [own, peer].sorted().joined(separator: "_")]))
        XCTAssertEqual(route.accountID, account)
        XCTAssertEqual(route.targetID, peer)
        XCTAssertEqual(route.sessionType, 1)
    }
    func testGroupMessageOpensGroup() throws {
        let route = try XCTUnwrap(PushNotificationRoute(payload: ["accountID": account, "senderID": peer, "groupID": group, "conversationID": "sg_" + group]))
        XCTAssertEqual(route.targetID, group)
        XCTAssertEqual(route.sessionType, 3)
    }
    func testRejectsForgedConversationAndURLs() {
        for target in ["https://example.invalid", "si_other", "sg_" + group] {
            XCTAssertNil(PushNotificationRoute(payload: ["accountID": account, "senderID": peer, "conversationID": target]))
        }
        XCTAssertNil(PushNotificationRoute(payload: ["accountID": "bad", "senderID": peer, "conversationID": "sg_" + group, "groupID": group]))
        XCTAssertNil(PushNotificationRoute(payload: ["accountID": account, "senderID": "https://example.invalid", "conversationID": "sg_" + group, "groupID": group]))
    }
}
