import Foundation
import Network

enum ReceiverEvent {
    case connection(ConnectionPhase, String)
    case begin(ReceiveItem)
    case progress(String, Int64)
    case verifying(String)
    case waiting(String, String)
    case done(id: String, savedName: String, savedPath: String, sha256: String, size: Int64)
    case failed(id: String, name: String, code: String, message: String)
    case canceled(String)
}

private enum AttemptFailure: Error {
    case retry(String)
    case terminal(String)
}

private struct CachedAck {
    let savedName: String
    let savedPath: String
    let size: Int64
    let sha256: String
}

private final class IncomingFile {
    let id: String
    let name: String
    let size: Int64
    let tempURL: URL
    private var handle: FileHandle?
    var hasher = SHA256Accumulator()
    var received: Int64 = 0
    var nextIndex: Int = 0
    var verifying = false

    init(id: String, name: String, size: Int64, tempURL: URL) throws {
        self.id = id
        self.name = name
        self.size = size
        self.tempURL = tempURL
        guard FileManager.default.createFile(atPath: tempURL.path, contents: nil) else {
            throw NSError(domain: "VapraReceiver", code: 1,
                          userInfo: [NSLocalizedDescriptionKey: "无法创建临时接收文件"])
        }
        do {
            self.handle = try FileHandle(forWritingTo: tempURL)
        } catch {
            try? FileManager.default.removeItem(at: tempURL)
            throw error
        }
    }

    func write(_ data: Data) throws {
        guard let handle = handle else {
            throw NSError(domain: "VapraReceiver", code: 2,
                          userInfo: [NSLocalizedDescriptionKey: "临时接收文件未打开"])
        }
        try handle.write(contentsOf: data)
        hasher.update(data: data)
        received += Int64(data.count)
        nextIndex += 1
    }

    func closeHandle() throws {
        if let handle = handle {
            self.handle = nil
            try handle.close()
        }
    }

    func discard() {
        if let handle = handle {
            self.handle = nil
            try? handle.close()
        }
        try? FileManager.default.removeItem(at: tempURL)
    }
}

/// Owns one pairing session. All mutable engine state is confined to queue; UI
/// commands enqueue work and events are delivered through onEvent for the view
/// model to marshal to the main thread. The token is never printed or logged.
final class ReceiverEngine {
    struct Config {
        let host: String
        let port: Int
        let token: String
        let pcName: String
    }

    private enum EnginePhase {
        case idle
        case connecting
        case waitingHello
        case receiving
    }

    private let config: Config
    private let deviceName: String
    private let queue = DispatchQueue(label: "com.vapralan.receiver.session", qos: .userInitiated)
    private let tempDirectory: URL
    private var connection: NWConnection?
    private var timer: DispatchSourceTimer?
    private var decoder = WireFrameDecoder()
    private var phase: EnginePhase = .idle
    private var generation = 0
    private var stopped = false
    private var reconnectAttempts = 0
    private var lastActivity = Date()
    private var maxFileBytes: Int64 = 16 << 30
    private var current: IncomingFile?
    private var ignored = Set<String>()
    private var completed: [String: CachedAck] = [:]

    var onEvent: ((ReceiverEvent) -> Void)?

    private let maxReconnectAttempts = 5
    private let readIdleLimit: TimeInterval = 90
    private let connectTimeout: TimeInterval = 20
    private let handshakeTimeout: TimeInterval = 15

    init(config: Config, deviceName: String, tempDirectory: URL) {
        self.config = config
        self.deviceName = deviceName
        self.tempDirectory = tempDirectory
    }

    deinit {
        timer?.cancel()
        connection?.cancel()
    }

    /// Remove only the app-owned private staging directory at app launch.
    static func cleanupStaleTemps() {
        let base = FileManager.default.temporaryDirectory.appendingPathComponent("vapralan-receive", isDirectory: true)
        try? FileManager.default.removeItem(at: base)
    }

    func start() {
        queue.async { [weak self] in
            guard let self = self else { return }
            self.stopped = false
            self.beginAttempt()
        }
    }

    func stop() {
        queue.async { [weak self] in
            guard let self = self else { return }
            self.stopped = true
            self.generation += 1
            self.stopTimer()
            self.closeConnection()
            self.current?.discard()
            self.current = nil
            self.phase = .idle
        }
    }

    func cancel(id: String) {
        queue.async { [weak self] in
            guard let self = self, let incoming = self.current,
                  incoming.id == id, !incoming.verifying else { return }
            self.current = nil
            incoming.discard()
            self.ignored.insert(id)
            self.emit(.canceled(id))
            self.sendJSON(["type": "cancel", "id": id, "reason": "user_cancelled"])
        }
    }

    func retry(id: String) {
        queue.async { [weak self] in
            self?.sendJSON(["type": "retry", "id": id])
        }
    }

    private func emit(_ event: ReceiverEvent) {
        onEvent?(event)
    }

    private func stopTimer() {
        timer?.cancel()
        timer = nil
    }

    private func closeConnection() {
        connection?.stateUpdateHandler = nil
        connection?.cancel()
        connection = nil
    }

    private func beginAttempt() {
        guard !stopped else { return }
        generation += 1
        let gen = generation
        stopTimer()
        closeConnection()
        decoder = WireFrameDecoder()
        phase = .connecting
        let displayPort = config.port
        let attempt = reconnectAttempts == 0 ? ConnectionPhase.connecting : .reconnecting
        let prefix = reconnectAttempts == 0 ? "正在连接" : "正在重连（第 \(reconnectAttempts) 次）"
        emit(.connection(attempt, "\(prefix) \(config.host):\(displayPort)… 请确认 iPhone 与电脑在同一 Wi-Fi、电脑窗口仍在运行；首次连接需允许“本地网络”。"))
        let parameters = NWParameters.tcp
        if let tcp = parameters.defaultProtocolStack.transportProtocol as? NWProtocolTCP.Options {
            tcp.noDelay = true
            tcp.enableKeepalive = true
            tcp.keepaliveIdle = 30
            tcp.connectionTimeout = 10
        }
        guard let port = NWEndpoint.Port(rawValue: UInt16(config.port)) else {
            failedAttempt(gen, "配对端口无效")
            return
        }
        let newConnection = NWConnection(host: NWEndpoint.Host(config.host), port: port, using: parameters)
        connection = newConnection
        newConnection.stateUpdateHandler = { [weak self] state in
            self?.handleState(state, gen: gen)
        }
        newConnection.start(queue: queue)
        queue.asyncAfter(deadline: .now() + connectTimeout) { [weak self] in
            guard let self = self, gen == self.generation, self.phase == .connecting else { return }
            self.failedAttempt(gen, "连接超时：\(self.config.host):\(displayPort)。下一步：确认同一 Wi-Fi/非访客网络、电脑窗口与 Windows 防火墙，并检查“设置 → Vapra Receiver → 本地网络”；稍后会重试。")
        }
    }

    private func handleState(_ state: NWConnection.State, gen: Int) {
        guard gen == generation else { return }
        switch state {
        case .ready:
            guard phase == .connecting else { return }
            phase = .waitingHello
            sendHello(gen)
            scheduleHandshakeTimeout(gen)
            readNext(gen)
        case .waiting(let error):
            if phase == .connecting || phase == .waitingHello {
                emit(.connection(reconnectAttempts == 0 ? .connecting : .reconnecting,
                                 "等待局域网连接：\(Self.message(for: error))。请确认同一 Wi-Fi、本地网络权限与电脑窗口，仍会自动重试。"))
            }
        case .failed(let error):
            failedAttempt(gen, "连接失败：\(Self.message(for: error))。请检查同一 Wi-Fi/非访客网络、电脑窗口/Windows 防火墙与“本地网络”权限。")
        case .cancelled:
            if gen == generation, phase != .idle, !stopped {
                failedAttempt(gen, "连接已关闭")
            }
        default:
            break
        }
    }

    private static func message(for error: NWError) -> String {
        let detail = error.localizedDescription
        if detail.isEmpty { return "网络不可用" }
        return detail
    }

    private func scheduleHandshakeTimeout(_ gen: Int) {
        queue.asyncAfter(deadline: .now() + handshakeTimeout) { [weak self] in
            guard let self = self, gen == self.generation, self.phase == .waitingHello else { return }
            self.failedAttempt(gen, "PC 没有返回 hello_ok（\(self.config.host):\(self.config.port)）。下一步：在电脑重新运行同一 vapralan.exe send/start 会话并重新扫码。")
        }
    }

    private func sendHello(_ gen: Int) {
        guard gen == generation else { return }
        sendJSON(["type": "hello", "v": Wire.version, "token": config.token, "device": deviceName], gen: gen)
    }

    private func startTimer(_ gen: Int) {
        stopTimer()
        let source = DispatchSource.makeTimerSource(queue: queue)
        source.schedule(deadline: .now() + .seconds(5), repeating: .seconds(5), leeway: .milliseconds(500))
        source.setEventHandler { [weak self] in
            guard let self = self, gen == self.generation, self.phase == .receiving else { return }
            if Date().timeIntervalSince(self.lastActivity) > self.readIdleLimit {
                self.failedAttempt(gen, "超过 90 秒未收到电脑数据。下一步：确认电脑窗口仍在并保持同一 Wi-Fi，稍后自动重连。")
                return
            }
            self.sendJSON(["type": "heartbeat"], gen: gen)
        }
        timer = source
        source.resume()
    }

    private func sendJSON(_ object: [String: Any], gen explicitGen: Int? = nil) {
        guard !stopped else { return }
        let gen = explicitGen ?? generation
        guard gen == generation, let connection = connection else { return }
        let data: Data
        do { data = try Wire.jsonFrame(object) }
        catch {
            emit(.connection(.failed, "无法生成控制消息：\(error.localizedDescription)"))
            return
        }
        connection.send(content: data, contentContext: .defaultMessage, isComplete: false,
                        completion: .contentProcessed { [weak self] error in
            guard let self = self, gen == self.generation else { return }
            if let error = error {
                self.failedAttempt(gen, "发送失败：\(Self.message(for: error))")
            }
        })
    }

    private func readNext(_ gen: Int) {
        guard gen == generation, !stopped, let connection = connection else { return }
        connection.receive(minimumIncompleteLength: 1, maximumLength: 64 * 1024) { [weak self] data, _, isComplete, error in
            guard let self = self, gen == self.generation else { return }
            if let error = error {
                self.failedAttempt(gen, "连接中断：\(Self.message(for: error))")
                return
            }
            if let data = data, !data.isEmpty {
                self.lastActivity = Date()
                do {
                    let frames = try self.decoder.append(data)
                    for frame in frames {
                        try self.handleFrame(frame, gen: gen)
                        if self.genChanged(gen) { return }
                    }
                } catch let failure as AttemptFailure {
                    self.handleFailure(failure, gen: gen)
                    return
                } catch {
                    self.failedAttempt(gen, "协议错误：\(error.localizedDescription)")
                    return
                }
            }
            if isComplete {
                if self.decoder.bufferedByteCount > 0 {
                    self.failedAttempt(gen, "连接在协议帧中途关闭（截断帧），未发布任何半文件。下一步：确认电脑仍运行同一发送会话，将自动重连。")
                } else {
                    self.failedAttempt(gen, "电脑关闭了连接。下一步：确认电脑仍运行同一发送会话，将自动重连。")
                }
                return
            }
            if self.genChanged(gen) { return }
            self.readNext(gen)
        }
    }

    private func genChanged(_ gen: Int) -> Bool { gen != generation }

    private func handleFailure(_ failure: AttemptFailure, gen: Int) {
        switch failure {
        case .retry(let message): failedAttempt(gen, message)
        case .terminal(let message): terminalFailure(gen, message)
        }
    }

    private func handleFrame(_ frame: WireFrame, gen: Int) throws {
        guard gen == generation else { return }
        if phase == .waitingHello {
            guard frame.kind == Wire.kindJSON else { throw AttemptFailure.retry("握手帧不是 JSON") }
            let message: ControlMessage
            do { message = try Wire.decodeControl(frame.body) }
            catch { throw AttemptFailure.retry("握手帧不是有效 JSON") }
            if message.type == "error" {
                let code = message.code ?? "PAIR_FAILED"
                let text = message.message ?? "配对失败：\(code)"
                if code == "TOKEN_INVALID" || code == "VERSION_UNSUPPORTED" {
                    throw AttemptFailure.terminal("配对失败（\(config.host):\(config.port)）：\(text)。下一步：重新扫描电脑浮窗中的发送二维码，并确认电脑仍是同一个启动会话。")
                }
                throw AttemptFailure.retry("电脑拒绝连接：\(text)。下一步：检查是否已有另一台手机连接，稍后自动重连。")
            }
            guard message.type == "hello_ok", message.v == Wire.version else {
                throw AttemptFailure.retry("hello_ok 类型或版本不匹配")
            }
            guard message.chunkSize == Wire.chunkSize else {
                throw AttemptFailure.retry("电脑的分片大小不兼容：需要 v1 / 4 MiB")
            }
            if let limit = message.maxFileBytes, limit > 0 { maxFileBytes = limit }
            reconnectAttempts = 0
            phase = .receiving
            lastActivity = Date()
            emit(.connection(.connected, "已连接 \(message.name ?? config.pcName) · \(config.host):\(config.port) · 请保持此 App 在前台"))
            startTimer(gen)
            return
        }
        guard phase == .receiving else { return }
        if frame.kind == Wire.kindChunk {
            try handleChunk(frame)
            return
        }
        guard frame.kind == Wire.kindJSON else { throw AttemptFailure.retry("收到未知帧类型") }
        let message: ControlMessage
        do { message = try Wire.decodeControl(frame.body) }
        catch { throw AttemptFailure.retry("电脑控制消息不是有效 JSON") }
        switch message.type {
        case "file_begin":
            try beginFile(message)
        case "file_end":
            try finishFile(message)
        case "heartbeat":
            sendJSON(["type": "heartbeat_ack"])
        case "heartbeat_ack", "cancel_ack":
            break
        case "cancel":
            remoteCancel(id: message.id ?? "")
        case "error":
            remoteError(message)
        default:
            throw AttemptFailure.retry("电脑发来未知控制消息")
        }
    }

    private func validFileID(_ id: String) -> Bool {
        guard !id.isEmpty, id.count <= 128 else { return false }
        return id.unicodeScalars.allSatisfy { $0.value > 0x20 && $0.value != 0x7f && $0 != "/" && $0 != "\\" }
    }

    private func beginFile(_ message: ControlMessage) throws {
        let id = message.id ?? ""
        guard validFileID(id) else { throw AttemptFailure.retry("电脑发来无效文件 ID") }
        if current != nil { throw AttemptFailure.retry("上一个文件未结束时收到了新的 file_begin") }
        let rawName = message.name ?? ""
        guard let clean = Pairing.sanitizeFileName(rawName) else {
            let shown = String(rawName.prefix(80))
            ignored.insert(id)
            emit(.failed(id: id, name: shown.isEmpty ? "无效文件名" : shown,
                         code: "INVALID_NAME", message: "文件名不安全，已拒绝"))
            sendJSON(["type": "error", "id": id, "code": "INVALID_NAME", "message": "文件名不安全，已拒绝"])
            return
        }
        guard let size = message.size, size >= 0, size <= maxFileBytes else {
            let code = (message.size ?? -1) < 0 ? "INVALID_SIZE" : "FILE_TOO_LARGE"
            ignored.insert(id)
            emit(.failed(id: id, name: clean, code: code,
                         message: "文件大小无效或超过电脑端上限"))
            sendJSON(["type": "error", "id": id, "code": code, "message": "文件大小无效或超过上限"])
            return
        }
        let tempURL = tempDirectory.appendingPathComponent("recv-\(UUID().uuidString).part")
        let incoming: IncomingFile
        do {
            try FileManager.default.createDirectory(at: tempDirectory, withIntermediateDirectories: true)
            incoming = try IncomingFile(id: id, name: clean, size: size, tempURL: tempURL)
        } catch {
            ignored.insert(id)
            emit(.failed(id: id, name: clean, code: "STORAGE_FAILED", message: "无法创建或打开临时接收文件"))
            sendJSON(["type": "error", "id": id, "code": "STORAGE_FAILED", "message": "无法创建或打开临时接收文件"])
            return
        }
        ignored.remove(id)
        current = incoming
        emit(.begin(ReceiveItem(id: id, name: clean, size: size, sent: 0, status: .receiving)))
    }

    private func handleChunk(_ frame: WireFrame) throws {
        let chunk: ChunkData
        do { chunk = try Wire.parseChunk(frame) }
        catch {
            let failID = current?.id ?? ""
            if let incoming = current {
                failedCurrent(incoming, code: "CHUNK_INVALID", message: "分片元数据、序号或长度无效，未发布")
            }
            sendJSON(["type": "error", "id": failID, "code": "CHUNK_INVALID", "message": "分片元数据、序号或长度无效"])
            throw AttemptFailure.retry("电脑发来无效分片")
        }
        guard let incoming = current else {
            if ignored.contains(chunk.id) { return }
            throw AttemptFailure.retry("收到不属于当前文件的分片")
        }
        guard incoming.id == chunk.id else {
            if ignored.contains(chunk.id) { return }
            throw AttemptFailure.retry("收到不属于当前文件的分片")
        }
        let remain = incoming.size - incoming.received
        let expected = min(Int64(Wire.chunkSize), remain)
        guard chunk.index == incoming.nextIndex, Int64(chunk.length) == expected, remain >= 0 else {
            failedCurrent(incoming, code: "CHUNK_INVALID", message: "分片序号或长度不符合预期，未发布")
            sendJSON(["type": "error", "id": incoming.id, "code": "CHUNK_INVALID", "message": "分片序号或长度不符合预期"])
            return
        }
        do {
            try incoming.write(chunk.payload)
            emit(.progress(incoming.id, incoming.received))
        } catch {
            failedCurrent(incoming, code: "WRITE_FAILED", message: "写入 App 临时文件失败，未发布")
            sendJSON(["type": "error", "id": incoming.id, "code": "WRITE_FAILED", "message": "写入 App 临时文件失败，未发布"])
        }
    }

    private func failedCurrent(_ incoming: IncomingFile, code: String, message: String) {
        if current?.id == incoming.id { current = nil }
        ignored.insert(incoming.id)
        incoming.discard()
        emit(.failed(id: incoming.id, name: incoming.name, code: code, message: message))
    }

    private func finishFile(_ message: ControlMessage) throws {
        let id = message.id ?? ""
        guard let incoming = current, incoming.id == id else {
            if ignored.contains(id) { return }
            throw AttemptFailure.retry("file_end 没有对应的当前文件")
        }
        incoming.verifying = true
        emit(.verifying(id))
        do { try incoming.closeHandle() }
        catch {
            current = nil
            ignored.insert(id)
            incoming.discard()
            emit(.failed(id: id, name: incoming.name, code: "WRITE_FAILED", message: "关闭临时文件失败，未发布"))
            sendJSON(["type": "error", "id": id, "code": "WRITE_FAILED", "message": "关闭临时文件失败，未发布"])
            return
        }
        let expected = (message.sha256 ?? "").lowercased()
        let digest = incoming.hasher.finalHex()
        if incoming.received != incoming.size || expected.count != 64 || expected != digest {
            let code = incoming.received != incoming.size ? "CHUNK_MISSING" : "CHECKSUM_MISMATCH"
            current = nil
            ignored.insert(id)
            incoming.discard()
            let text = code == "CHECKSUM_MISMATCH" ? "SHA-256 不一致，临时文件已删除，未发布" : "分片未到齐，未发布"
            emit(.failed(id: id, name: incoming.name, code: code, message: text))
            sendJSON(["type": "error", "id": id, "code": code, "message": text])
            return
        }
        if let cached = completed[id], cached.size == incoming.size, cached.sha256 == digest {
            current = nil
            incoming.discard()
            emit(.done(id: id, savedName: cached.savedName, savedPath: cached.savedPath,
                       sha256: digest, size: incoming.size))
            sendAck(id: id, savedName: cached.savedName, savedPath: cached.savedPath,
                    size: incoming.size, sha256: digest)
            return
        }
        do {
            let saved = try publish(incoming)
            current = nil
            completed[id] = CachedAck(savedName: saved.0, savedPath: saved.1,
                                      size: incoming.size, sha256: digest)
            emit(.done(id: id, savedName: saved.0, savedPath: saved.1,
                       sha256: digest, size: incoming.size))
            sendAck(id: id, savedName: saved.0, savedPath: saved.1,
                    size: incoming.size, sha256: digest)
        } catch {
            current = nil
            ignored.insert(id)
            incoming.discard()
            emit(.failed(id: id, name: incoming.name, code: "STORAGE_FAILED",
                         message: "保存到 App Documents/VapraLan 失败：\(error.localizedDescription)"))
            sendJSON(["type": "error", "id": id, "code": "STORAGE_FAILED",
                      "message": "手机保存失败：\(error.localizedDescription)"])
        }
    }

    /// Publish after verification by atomic rename within the app container. The
    /// destination directory lives in App Documents so Files.app can expose it.
    private func publish(_ incoming: IncomingFile) throws -> (String, String) {
        let fm = FileManager.default
        guard let docs = fm.urls(for: .documentDirectory, in: .userDomainMask).first else {
            throw NSError(domain: "VapraReceiver", code: 3,
                          userInfo: [NSLocalizedDescriptionKey: "找不到 App Documents 目录"])
        }
        let folder = docs.appendingPathComponent("VapraLan", isDirectory: true)
        try fm.createDirectory(at: folder, withIntermediateDirectories: true)
        var n = 0
        while n < 10000 {
            let candidate = Pairing.candidateName(incoming.name, n)
            if Pairing.sanitizeFileName(candidate) != candidate {
                n += 1
                continue
            }
            let dest = folder.appendingPathComponent(candidate, isDirectory: false)
            if fm.fileExists(atPath: dest.path) {
                n += 1
                continue
            }
            do {
                try fm.moveItem(at: incoming.tempURL, to: dest)
                return (candidate, dest.path)
            } catch {
                if fm.fileExists(atPath: dest.path) {
                    n += 1
                    continue
                }
                throw error
            }
        }
        throw NSError(domain: "VapraReceiver", code: 4,
                      userInfo: [NSLocalizedDescriptionKey: "同名文件过多，无法生成不覆盖的保存名"])
    }

    private func sendAck(id: String, savedName: String, savedPath: String, size: Int64, sha256: String) {
        sendJSON(["type": "file_ack", "id": id, "savedName": savedName, "savedPath": savedPath,
                  "size": size, "sha256": sha256])
    }

    private func remoteCancel(id: String) {
        guard let incoming = current, incoming.id == id, !incoming.verifying else { return }
        current = nil
        ignored.insert(id)
        incoming.discard()
        emit(.canceled(id))
        sendJSON(["type": "cancel_ack", "id": id])
    }

    private func remoteError(_ message: ControlMessage) {
        let id = message.id ?? ""
        if let incoming = current, incoming.id == id {
            current = nil
            ignored.insert(id)
            incoming.discard()
            emit(.failed(id: id, name: incoming.name, code: message.code ?? "REMOTE_ERROR",
                         message: message.message ?? "电脑端发送失败"))
        } else {
            ignored.insert(id)
        }
    }

    private func failedAttempt(_ gen: Int, _ detail: String) {
        guard gen == generation else { return }
        generation += 1
        stopTimer()
        closeConnection()
        phase = .idle
        if let incoming = current {
            current = nil
            ignored.insert(incoming.id)
            inboundDiscard(incoming)
        }
        guard !stopped else { return }
        if reconnectAttempts >= maxReconnectAttempts {
            emit(.connection(.failed, "\(detail) 已停止自动重连。请检查同一 Wi-Fi/非访客网络、电脑窗口与 Windows 防火墙、“本地网络”权限后，点“重试连接”或重新扫码。"))
            return
        }
        reconnectAttempts += 1
        let delay = min(8, pow(2, Double(reconnectAttempts - 1)))
        emit(.connection(.reconnecting, "\(detail) 约 \(Int(delay)) 秒后自动重连（第 \(reconnectAttempts)/\(maxReconnectAttempts) 次）。"))
        let marker = generation
        queue.asyncAfter(deadline: .now() + delay) { [weak self] in
            guard let self = self, !self.stopped, self.generation == marker else { return }
            self.beginAttempt()
        }
    }

    private func inboundDiscard(_ incoming: IncomingFile) {
        incoming.discard()
        emit(.waiting(incoming.id, "连接中断，等待重连后从文件开头重发"))
    }

    private func terminalFailure(_ gen: Int, _ detail: String) {
        guard gen == generation else { return }
        generation += 1
        stopTimer()
        closeConnection()
        phase = .idle
        stopped = true
        if let incoming = current {
            current = nil
            ignored.insert(incoming.id)
            inboundDiscard(incoming)
        }
        emit(.connection(.authFailed, detail))
    }
}
