import Foundation
import UIKit
import Network
import Combine

struct UserAlert: Identifiable {
    let id = UUID()
    let message: String
}

final class ReceiverViewModel: ObservableObject {
    @Published private(set) var phase: ConnectionPhase = .idle
    @Published private(set) var statusDetail = "扫描电脑浮窗中的发送二维码，或手动输入 host / port / token。iPhone 只主动连接同一局域网内的 RFC1918 IPv4 电脑。"
    @Published private(set) var items: [ReceiveItem] = []
    @Published private(set) var activePair: PairInfo? = nil
    @Published private(set) var networkLabel = "正在读取网络…"
    @Published var alert: UserAlert? = nil

    private var engine: ReceiverEngine?
    private var generation = 0
    private var lastPair: PairInfo?
    private let monitor = NWPathMonitor()
    private let monitorQueue = DispatchQueue(label: "com.vapralan.receiver.path")
    private let stagingDirectory = FileManager.default.temporaryDirectory
        .appendingPathComponent("vapralan-receive", isDirectory: true)

    init() {
        ReceiverEngine.cleanupStaleTemps()
        activePair = nil
        monitor.pathUpdateHandler = { [weak self] path in
            let label = Self.networkDescription(path)
            DispatchQueue.main.async { self?.networkLabel = label }
        }
        monitor.start(queue: monitorQueue)
    }

    deinit {
        monitor.cancel()
    }

    private static func networkDescription(_ path: NWPath) -> String {
        if path.status != .satisfied { return "无活动网络" }
        if path.usesInterfaceType(.wifi) { return "Wi‑Fi" }
        if path.usesInterfaceType(.wiredEthernet) { return "以太网/适配器" }
        if path.usesInterfaceType(.cellular) { return "蜂窝网络（通常无法连接 PC 局域网）" }
        if path.usesInterfaceType(.loopback) { return "本机回环" }
        return "其他网络"
    }

    private var deviceName: String {
        "iOS \(UIDevice.current.systemVersion) · \(UIDevice.current.model)"
    }

    func connect(pairURI raw: String) {
        do { connect(pair: try Pairing.parse(raw)) }
        catch { alert = UserAlert(message: error.localizedDescription) }
    }

    func connectManual(host: String, port: String, token: String, pcName: String) -> Bool {
        do {
            connect(pair: try Pairing.manual(host: host, port: port, token: token, pcName: pcName))
            return true
        } catch {
            alert = UserAlert(message: error.localizedDescription)
            return false
        }
    }

    func connect(pair: PairInfo) {
        let normalized = PairInfo(host: pair.host, port: pair.port, token: pair.token,
                                  pcName: String((pair.pcName.isEmpty ? "PC" : pair.pcName).prefix(120)))
        generation += 1
        let gen = generation
        engine?.stop()
        let newEngine = ReceiverEngine(
            config: ReceiverEngine.Config(host: normalized.host, port: normalized.port,
                                          token: normalized.token, pcName: normalized.pcName),
            deviceName: deviceName, tempDirectory: stagingDirectory)
        newEngine.onEvent = { [weak self] event in
            DispatchQueue.main.async {
                guard let self = self, self.generation == gen else { return }
                self.apply(event)
            }
        }
        engine = newEngine
        lastPair = normalized
        activePair = normalized
        items = []
        phase = .connecting
        statusDetail = "正在连接 \(normalized.host):\(normalized.port)… 请确认 iPhone 与电脑在同一 Wi-Fi，并允许“本地网络”。"
        UIApplication.shared.isIdleTimerDisabled = true
        newEngine.start()
    }

    /// Re-connect using the current in-memory pairing (new token each PC restart;
    /// after a restart the user must scan again). Also the button for retrying
    /// after the finite backoff schedule gave up.
    func retryConnection() {
        guard let pair = lastPair else {
            alert = UserAlert(message: "还没有配对信息。请先扫码或手动输入 host / port / token。")
            return
        }
        connect(pair: pair)
    }

    func disconnect() {
        generation += 1
        engine?.stop()
        engine = nil
        phase = .stopped
        statusDetail = "已停止。需要继续接收时请重新连接或重新扫描电脑浮窗中的二维码。"
        for index in items.indices {
            switch items[index].status {
            case .receiving, .verifying, .waiting:
                items[index].status = .canceled
                items[index].errorCode = "STOPPED"
                items[index].errorMessage = "已停止连接"
            default: break
            }
        }
        UIApplication.shared.isIdleTimerDisabled = false
    }

    func cancel(_ item: ReceiveItem) {
        guard phase == .connected else {
            alert = UserAlert(message: "当前未连接电脑，无法取消正在接收的文件。")
            return
        }
        engine?.cancel(id: item.id)
    }

    func retry(_ item: ReceiveItem) {
        guard phase == .connected else {
            alert = UserAlert(message: "当前未连接电脑。请先“重试连接”或重新扫码。")
            return
        }
        engine?.retry(id: item.id)
    }

    func clearFinished() {
        items.removeAll { $0.status == .done || $0.status == .canceled || $0.status == .failed }
    }

    func foregroundReturned() {
        if phase == .reconnecting {
            statusDetail = "已回到前台，将继续有限退避重连。"
        }
    }

    private func apply(_ event: ReceiverEvent) {
        switch event {
        case .connection(let newPhase, let detail):
            phase = newPhase
            statusDetail = detail
            if newPhase == .authFailed || newPhase == .failed || newPhase == .stopped {
                UIApplication.shared.isIdleTimerDisabled = false
            }
        case .begin(let item):
            if let index = items.firstIndex(where: { $0.id == item.id }) {
                items[index] = item
            } else {
                items.append(item)
            }
        case .progress(let id, let sent):
            guard let index = items.firstIndex(where: { $0.id == id }) else { return }
            items[index].sent = sent
            items[index].status = .receiving
            items[index].errorCode = nil
            items[index].errorMessage = nil
        case .verifying(let id):
            guard let index = items.firstIndex(where: { $0.id == id }) else { return }
            items[index].status = .verifying
            items[index].sent = items[index].size
        case .waiting(let id, let message):
            guard let index = items.firstIndex(where: { $0.id == id }) else { return }
            items[index].status = .waiting
            items[index].errorCode = nil
            items[index].errorMessage = message
        case .done(let id, let savedName, let savedPath, let sha256, let size):
            if let index = items.firstIndex(where: { $0.id == id }) {
                items[index].status = .done
                items[index].sent = size
                items[index].size = size
                items[index].savedName = savedName
                items[index].savedPath = savedPath
                items[index].sha256 = sha256
                items[index].errorCode = nil
                items[index].errorMessage = nil
            } else {
                var item = ReceiveItem(id: id, name: savedName, size: size, sent: size, status: .done)
                item.savedName = savedName
                item.savedPath = savedPath
                item.sha256 = sha256
                items.append(item)
            }
        case .failed(let id, let name, let code, let message):
            if let index = items.firstIndex(where: { $0.id == id }) {
                items[index].status = .failed
                items[index].errorCode = code
                items[index].errorMessage = message
            } else {
                var item = ReceiveItem(id: id, name: name, size: 0, status: .failed)
                item.errorCode = code
                item.errorMessage = message
                items.append(item)
            }
        case .canceled(let id):
            guard let index = items.firstIndex(where: { $0.id == id }) else { return }
            items[index].status = .canceled
            items[index].errorCode = "CANCELED"
            items[index].errorMessage = "已取消"
        }
    }
}
