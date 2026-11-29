import XCTest
@testable import IMCore

final class MessageRecallSeqTests: XCTestCase {
    func testKeepsPositiveItemSequence() {
        XCTAssertEqual(MessageRecallSeq.resolve(itemSeq: 12, serialized: #"{"seq":99}"#), 12)
    }

    func testReadsSequenceLeftOnlyInSerializedMessage() {
        XCTAssertEqual(MessageRecallSeq.resolve(itemSeq: 0, serialized: #"{"clientMsgID":"m","seq":18}"#), 18)
        XCTAssertEqual(MessageRecallSeq.resolve(itemSeq: 0, serialized: #"{"Seq":7}"#), 7)
    }

    func testMissingSequenceStaysUnresolved() {
        XCTAssertEqual(MessageRecallSeq.resolve(itemSeq: 0, serialized: #"{"clientMsgID":"m"}"#), 0)
        XCTAssertEqual(MessageRecallSeq.resolve(itemSeq: 0, serialized: ""), 0)
    }
}
