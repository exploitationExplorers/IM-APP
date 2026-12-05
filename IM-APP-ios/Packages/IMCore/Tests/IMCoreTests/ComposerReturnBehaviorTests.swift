import XCTest
@testable import IMCore

final class ComposerReturnBehaviorTests: XCTestCase {
    func testReturnSendsWhenEnterToSendIsEnabled() {
        XCTAssertEqual(ComposerReturnBehavior.action(enterToSend: true), .send)
    }

    func testReturnInsertsNewlineWhenEnterToSendIsDisabled() {
        XCTAssertEqual(ComposerReturnBehavior.action(enterToSend: false), .insertNewline)
    }
}
