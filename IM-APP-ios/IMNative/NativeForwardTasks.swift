import UIKit
import IMCore


typealias NativeForwardAccepted = ForwardAccepted
struct NativeForwardProgress: Decodable {
    let id: String; let status: String; let sourceClientMsgId: String; let sourceSnapshot: ForwardMessageSnapshot
    let targetCount: Int; let successCount: Int; let failedCount: Int; let skippedCount: Int; let cancelledCount: Int; let pendingCount: Int; let processingCount: Int
    var deliveryState: ForwardBatchReceiptPolicy.DeliveryState {
        ForwardBatchReceiptPolicy.deliveryState(status: status, targetCount: targetCount, successCount: successCount, failedCount: failedCount, skippedCount: skippedCount, cancelledCount: cancelledCount, pendingCount: pendingCount, processingCount: processingCount)
    }
}
typealias NativeForwardSubmission = ForwardSubmission
