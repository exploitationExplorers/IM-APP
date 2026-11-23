import XCTest
@testable import IMCore

final class ChatSystemNoticeTests: XCTestCase {
    func testCollapsesOnlyConsecutiveNoticesWithSameMeaning() {
        let first = notice("one", name: "新群名")
        let retry = notice("retry", name: "新群名", pascalCase: true)
        let different = notice("two", name: "另一个名字")
        let chat = ChatTextItem(id: "chat", senderID: "owner", text: "你好", timestamp: 3, status: 2)
        let later = notice("later", name: "另一个名字")
        XCTAssertEqual(ChatSystemNotice.collapseConsecutiveDuplicates([first, retry, different, chat, later]).map(\.id),
                       ["one", "two", "chat", "later"])
    }

    func testMissingRenameDetailsNeverConflateDistinctMessages() {
        let messages = [notice("one", name: ""), notice("two", name: "")]
        XCTAssertEqual(ChatSystemNotice.collapseConsecutiveDuplicates(messages), messages)
    }

    func testMessageDuringRenameReplacesPreviewButKeepsNewTitle() throws {
        let rename = GroupRenamePresentation(name: "新群名", messageID: "old", sequence: 10, timestamp: 200)
        let awaitingTitle = try XCTUnwrap(rename.updated(sdkTitle: "旧群名", messageID: "new", sequence: 11, timestamp: 199))
        XCTAssertEqual(awaitingTitle.name, "新群名")
        XCTAssertNil(awaitingTitle.previewTimestamp)
        XCTAssertNil(awaitingTitle.updated(sdkTitle: "新群名", messageID: "new", sequence: 11, timestamp: 199))
    }

    func testTitleSyncBeforeNoticeRetainsPreviewUntilNextMessage() throws {
        let rename = GroupRenamePresentation(name: "新群名", messageID: "old", sequence: 10, timestamp: 200)
        let awaitingNotice = try XCTUnwrap(rename.updated(sdkTitle: "新群名", messageID: "old", sequence: 10, timestamp: 100))
        XCTAssertEqual(awaitingNotice.previewTimestamp, 200)
        XCTAssertNil(awaitingNotice.updated(sdkTitle: "新群名", messageID: "notice", sequence: 11, timestamp: 201))
    }

    private func notice(_ id: String, name: String, pascalCase: Bool = false) -> ChatTextItem {
        let payload = pascalCase
            ? #"{"NotificationElem":{"Detail":{"Group":{"GroupID":"group","GroupName":"\#(name)"},"OpUser":{"UserID":"owner"}}}}"#
            : #"{"notificationElem":{"detail":"{\"group\":{\"groupID\":\"group\",\"groupName\":\"\#(name)\"},\"opUser\":{\"userID\":\"owner\"}}"}}"#
        return ChatTextItem(id: id, senderID: "owner", text: "群名称已修改", timestamp: 1, status: 2,
                            contentType: 1520, serialized: payload)
    }
}
