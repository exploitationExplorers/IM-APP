import XCTest
@testable import IMCore

final class ChatSystemNoticeTests: XCTestCase {
    func testGroupAnnouncementNoticeSupportsSDKPayloadsAndMissingActor() {
        let camelCase = #"{"notificationElem":{"detail":"{\"opUser\":{\"nickname\":\"群管理员\"}}"}}"#
        let pascalCase = #"{"NotificationElem":{"Detail":{"OpUser":{"Nickname":"群主"}}}}"#
        XCTAssertEqual(ChatSystemNotice.text(for: 1519, serialized: camelCase), "群管理员 修改了群公告")
        XCTAssertEqual(ChatSystemNotice.text(for: 1519, serialized: pascalCase), "群主 修改了群公告")
        XCTAssertEqual(ChatSystemNotice.text(for: 1519), "群公告已更新")
        XCTAssertEqual(ChatSystemNotice.text(for: 1510), "有新成员加入群聊")
        XCTAssertNil(ChatSystemNotice.text(for: 1502))
    }

    func testMuteNoticesSupportBothSDKPayloadStyles() {
        let camel = #"{"notificationElem":{"detail":"{\"opUser\":{\"nickname\":\"小王\"},\"mutedUser\":{\"nickname\":\"小明\"}}"}}"#
        let pascal = #"{"NotificationElem":{"Detail":{"OpUser":{"Nickname":"小王"},"MutedUser":{"Nickname":"小明"}}}}"#
        for payload in [camel, pascal] {
            XCTAssertEqual(ChatSystemNotice.text(for: 1514, serialized: payload), "小王 开启了全员禁言")
            XCTAssertEqual(ChatSystemNotice.text(for: 1515, serialized: payload), "小王 关闭了全员禁言")
            XCTAssertEqual(ChatSystemNotice.text(for: 1512, serialized: payload), "小明 被 小王 禁言")
            XCTAssertEqual(ChatSystemNotice.text(for: 1513, serialized: payload), "小明 被 小王 取消禁言")
        }
    }

    func testMuteNoticesRemainMeaningfulWithoutOperatorDetails() {
        let system = #"{"content":{"opUser":{"userID":"imAdmin","nickname":"系统管理员"},"mutedUser":{"nickname":"小明"}}}"#
        XCTAssertEqual(ChatSystemNotice.text(for: 1514, serialized: system), "已开启全员禁言")
        XCTAssertEqual(ChatSystemNotice.text(for: 1515), "已关闭全员禁言")
        XCTAssertEqual(ChatSystemNotice.text(for: 1512, serialized: system), "小明 已被禁言")
        XCTAssertEqual(ChatSystemNotice.text(for: 1513), "已取消成员禁言")
    }

    func testQuitAndKickNoticesNameThePeopleInThePayload() {
        let quit = #"{"notificationElem":{"detail":"{\"quitUser\":{\"nickname\":\"小明\"}}"}}"#
        let kick = #"{"NotificationElem":{"Detail":{"OpUser":{"Nickname":"小王","RoleLevel":60},"KickedUserList":[{"Nickname":"小明"},{"Nickname":"小林"}]}}}"#
        let owner = #"{"content":{"opUser":{"nickname":"小王","userID":"owner"},"group":{"ownerUserID":"owner"},"kickedUserList":[{"nickname":"小明"}]}}"#
        let system = #"{"content":{"opUser":{"nickname":"系统管理员","userID":"imAdmin"},"kickedUserList":[{"nickname":"小明"}]}}"#
        XCTAssertEqual(ChatSystemNotice.text(for: 1504, serialized: quit), "小明退出了群聊")
        XCTAssertEqual(ChatSystemNotice.text(for: 1508, serialized: kick), "管理员小王将小明、小林移出群聊")
        XCTAssertEqual(ChatSystemNotice.text(for: 1508, serialized: owner), "群主小王将小明移出群聊")
        XCTAssertEqual(ChatSystemNotice.text(for: 1508, serialized: system), "小明被移出群聊")
        XCTAssertEqual(ChatSystemNotice.text(for: 1504), "有成员退出了群聊")
        XCTAssertEqual(ChatSystemNotice.text(for: 1508), "有成员被移出群聊")
    }

    func testInviteNoticeNamesTheInvitedMembers() {
        let sdk = #"{"notificationElem":{"detail":"{\"opUser\":{\"nickname\":\"小王\"},\"invitedUserList\":[{\"nickname\":\"小明\"},{\"nickname\":\"小林\"}]}"}}"#
        let system = #"{"NotificationElem":{"Detail":{"OpUser":{"UserID":"imAdmin","Nickname":"系统管理员"},"InvitedUserList":[{"Nickname":"小明"}]}}}"#
        let missingNames = #"{"content":{"invitedUserList":[{"userID":"member"}]}}"#
        XCTAssertEqual(ChatSystemNotice.text(for: 1509, serialized: sdk), "小王邀请小明、小林加入群聊")
        XCTAssertEqual(ChatSystemNotice.text(for: 1509, serialized: system), "小明受邀加入群聊")
        XCTAssertEqual(ChatSystemNotice.text(for: 1509, serialized: missingNames), "有新成员受邀加入群聊")
    }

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
