import XCTest
@testable import IMCore

final class FriendRemarkTitleTests: XCTestCase {
    func testRemarkReplacesNicknameAndSearchStillFindsBoth() {
        XCTAssertEqual(FriendRemarkTitle.display(remark: "技术", sdkTitle: "用户7728"), "技术")
        XCTAssertEqual(FriendRemarkTitle.display(remark: "  ", sdkTitle: "用户7728"), "用户7728")
        XCTAssertTrue(FriendRemarkTitle.listMatches(keyword: "技术", remark: "技术", sdkTitle: "用户7728", preview: "[撤回]"))
        XCTAssertTrue(FriendRemarkTitle.listMatches(keyword: "7728", remark: "技术", sdkTitle: "用户7728", preview: "[撤回]"))
        XCTAssertTrue(FriendRemarkTitle.listMatches(keyword: "撤回", remark: "技术", sdkTitle: "用户7728", preview: "[撤回]"))
        XCTAssertFalse(FriendRemarkTitle.listMatches(keyword: "钱包充值", remark: "技术", sdkTitle: "用户7728", preview: "[撤回]"))
        XCTAssertTrue(FriendRemarkTitle.listMatches(keyword: "  ", remark: "技术", sdkTitle: "用户7728", preview: "[撤回]"))
    }
}
