import XCTest
@testable import IMCore

final class ForwardRecipientSelectionTests: XCTestCase {
    func testRecentGroupsResolveLocallyAndPublicGroupIDsRemainUsable() throws {
        let targets = try ForwardRecipientSelection(
            userIDs: ["10223CF6-59EC-4556-8C09-141915E190ED", "10223cf6-59ec-4556-8c09-141915e190ed"],
            groupIDs: ["889900", "20223cf6-59ec-4556-8c09-141915e190ed"],
            imGroupIDs: ["20223cf659ec45568c09141915e190ed"])
        XCTAssertEqual(targets.userIDs, ["10223cf6-59ec-4556-8c09-141915e190ed"])
        XCTAssertEqual(targets.groupIDs, ["20223cf6-59ec-4556-8c09-141915e190ed", "889900"])
    }

    func testMalformedTargetsFailBeforeAnySubmissionIsSaved() {
        for id in ["", "external-group", "20223cf659ec45568c09141915e190eZ"] {
            XCTAssertThrowsError(try ForwardRecipientSelection(userIDs: [], groupIDs: [], imGroupIDs: [id]))
        }
        XCTAssertThrowsError(try ForwardRecipientSelection(userIDs: ["not-a-uuid"], groupIDs: [], imGroupIDs: []))
        for id in ["", " group", "../group", String(repeating: "a", count: 65)] {
            XCTAssertThrowsError(try ForwardRecipientSelection(userIDs: [], groupIDs: [id], imGroupIDs: []))
        }
    }
    func testMutedMemberIsRejectedWithNamedNoticeBeforeSubmission() {
        let result = ForwardGroupRestriction.check(canChat: false, denyReason: "group_muted")
        XCTAssertEqual(result, .muted)
        XCTAssertEqual(result?.notice(groupName: "初心帮123"), "「初心帮123」处于全员禁言状态，您当前无法向该群转发消息。")
        XCTAssertEqual(ForwardGroupRestriction.check(canChat: true, denyReason: nil, allMuted: true, role: .member), .muted)
    }

    func testOwnerAndAdminCanForwardIntoTheirMutedGroup() {
        for role in [GroupMemberRole.owner, .admin] {
            XCTAssertNil(ForwardGroupRestriction.check(canChat: true, denyReason: nil, allMuted: true, role: role))
            XCTAssertEqual(ForwardGroupRestriction.check(canChat: false, denyReason: "member_muted", allMuted: true, role: role), .memberMuted)
        }
    }

    func testDissolvedAndRemovedGroupsCannotBeForwardTargets() {
        XCTAssertEqual(ForwardGroupRestriction.check(canChat: true, denyReason: nil, status: "dismissed", role: .owner), .dissolved)
        XCTAssertEqual(ForwardGroupRestriction.check(canChat: false, denyReason: "group_inactive"), .dissolved)
        XCTAssertEqual(ForwardGroupRestriction.check(canChat: false, denyReason: "not_member"), .notMember)
        XCTAssertEqual(ForwardGroupRestriction.dissolved.notice(groupName: "旧群"), "「旧群」已解散，无法转发消息。")
    }

    func testUnknownAccessFailsClosedAndRegularGroupsRemainAllowed() {
        XCTAssertEqual(ForwardGroupRestriction.check(canChat: nil, denyReason: nil), .unavailable)
        XCTAssertEqual(ForwardGroupRestriction.check(canChat: false, denyReason: "future_reason"), .unavailable)
        XCTAssertEqual(ForwardGroupRestriction.check(canChat: true, denyReason: nil, status: "disabled"), .unavailable)
        XCTAssertNil(ForwardGroupRestriction.check(canChat: true, denyReason: nil, role: .member))
    }

}
