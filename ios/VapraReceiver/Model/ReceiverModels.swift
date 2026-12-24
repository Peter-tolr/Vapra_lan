import Foundation

enum ConnectionPhase: Equatable {
    case idle
    case connecting
    case connected
    case reconnecting
    case authFailed
    case failed
    case stopped
}

enum ReceiveStatus: Equatable {
    case receiving
    case waiting
    case verifying
    case done
    case failed
    case canceled
}

struct ReceiveItem: Identifiable, Equatable {
    let id: String
    var name: String
    var size: Int64
    var sent: Int64 = 0
    var status: ReceiveStatus
    var savedName: String? = nil
    var savedPath: String? = nil
    var sha256: String? = nil
    var errorCode: String? = nil
    var errorMessage: String? = nil

    var fraction: Double {
        guard size > 0 else { return status == .done || status == .verifying ? 1 : 0 }
        return min(1, max(0, Double(sent) / Double(size)))
    }

    var percent: Int { Int((fraction * 100).rounded(.down)) }

    var statusText: String {
        switch status {
        case .receiving: return "接收中"
        case .waiting: return "连接中断，等待重连后重发"
        case .verifying: return "已收完，正在校验 SHA-256 并发布…"
        case .done: return "完成 · SHA-256 校验通过"
        case .failed: return "失败"
        case .canceled: return "已取消"
        }
    }
}
