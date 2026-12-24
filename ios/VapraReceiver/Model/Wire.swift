import Foundation

struct WireFrame {
    let kind: UInt8
    let body: Data
}

enum WireError: LocalizedError, Equatable {
    case invalidFrame
    case frameTooLarge
    case controlTooLarge
    case invalidChunk
    case invalidJSON

    var errorDescription: String? {
        switch self {
        case .invalidFrame: return "收到的协议帧无效"
        case .frameTooLarge: return "收到的帧超过 v1 上限"
        case .controlTooLarge: return "控制帧超过 64 KiB"
        case .invalidChunk: return "分片元数据或长度无效"
        case .invalidJSON: return "控制消息不是有效 JSON"
        }
    }
}

struct ControlMessage: Decodable {
    let type: String
    let v: Int?
    let id: String?
    let name: String?
    let size: Int64?
    let sha256: String?
    let chunkSize: Int?
    let maxFileBytes: Int64?
    let code: String?
    let message: String?
    let reason: String?
}

struct ChunkHeader: Decodable {
    let type: String
    let id: String
    let index: Int
    let length: Int
}

struct ChunkData {
    let id: String
    let index: Int
    let length: Int
    let payload: Data
}

/// Version-1 LAN PC → phone wire format. All integer fields are big-endian.
/// Frame length is checked before a body is keyed out of the bounded buffer.
enum Wire {
    static let version = 1
    static let chunkSize = 4 * 1024 * 1024
    static let maxControl = 64 * 1024
    static let maxFrame = chunkSize + 64 * 1024
    static let kindJSON: UInt8 = 1
    static let kindChunk: UInt8 = 2

    static func beUInt32(_ data: Data) -> UInt32? {
        guard data.count >= 4 else { return nil }
        let b = [UInt8](data.prefix(4))
        return (UInt32(b[0]) << 24) | (UInt32(b[1]) << 16) | (UInt32(b[2]) << 8) | UInt32(b[3])
    }

    static func frame(kind: UInt8, body: Data) throws -> Data {
        let total = 1 + body.count
        guard total >= 2 else { throw WireError.invalidFrame }
        guard total <= maxFrame else { throw WireError.frameTooLarge }
        if kind == kindChunk && body.isEmpty { throw WireError.invalidChunk }
        let n = UInt32(total)
        var out = Data(capacity: 4 + total)
        out.append(UInt8((n >> 24) & 0xff))
        out.append(UInt8((n >> 16) & 0xff))
        out.append(UInt8((n >> 8) & 0xff))
        out.append(UInt8(n & 0xff))
        out.append(kind)
        out.append(body)
        return out
    }

    static func jsonFrame(_ object: [String: Any]) throws -> Data {
        guard JSONSerialization.isValidJSONObject(object) else { throw WireError.invalidJSON }
        let data: Data
        do { data = try JSONSerialization.data(withJSONObject: object, options: []) }
        catch { throw WireError.invalidJSON }
        guard data.count <= maxControl else { throw WireError.controlTooLarge }
        return try frame(kind: kindJSON, body: data)
    }

    static func decodeControl(_ body: Data) throws -> ControlMessage {
        guard let value = try? JSONDecoder().decode(ControlMessage.self, from: body),
              !value.type.isEmpty else { throw WireError.invalidJSON }
        return value
    }

    static func parseChunk(_ frame: WireFrame) throws -> ChunkData {
        guard frame.kind == kindChunk, frame.body.count >= 5,
              let rawHeaderLength = beUInt32(frame.body) else { throw WireError.invalidChunk }
        let headerLength = Int(rawHeaderLength)
        guard headerLength > 0, headerLength <= maxControl,
              headerLength <= frame.body.count - 4 else { throw WireError.invalidChunk }
        let start = frame.body.startIndex
        let headerData = frame.body[(start + 4)..<(start + 4 + headerLength)]
        guard let header = try? JSONDecoder().decode(ChunkHeader.self, from: Data(headerData)),
              header.type == "chunk", !header.id.isEmpty, header.index >= 0 else {
            throw WireError.invalidChunk
        }
        let payload = Data(frame.body[(start + 4 + headerLength)..<frame.body.endIndex])
        guard !payload.isEmpty, payload.count <= chunkSize, header.length == payload.count else {
            throw WireError.invalidChunk
        }
        return ChunkData(id: header.id, index: header.index, length: header.length, payload: payload)
    }
}

/// Incrementally reassembles 4-byte length-prefixed frames. A declared length
/// is rejected before the decoder waits for (or copies) that many body bytes.
final class WireFrameDecoder {
    private var buffer = Data()

    var bufferedByteCount: Int { buffer.count }

    /// Call at EOF. Any leftover length prefix/body means the stream ended in
    /// the middle of a frame; never treat such a frame as a completed file.
    func finish() throws {
        if !buffer.isEmpty { throw WireError.invalidFrame }
    }

    func append(_ bytes: Data) throws -> [WireFrame] {
        if bytes.isEmpty { return [] }
        buffer.append(bytes)
        var frames: [WireFrame] = []
        while buffer.count >= 4 {
            guard let n = Wire.beUInt32(buffer) else { break }
            guard n >= 2 else { throw WireError.invalidFrame }
            guard Int(n) <= Wire.maxFrame else { throw WireError.frameTooLarge }
            let total = 4 + Int(n)
            if buffer.count < total { break }
            let slice = Data(buffer.prefix(total))
            let bytesArray = [UInt8](slice.prefix(5))
            let body = slice.subdata(in: 5..<total)
            buffer.removeFirst(total)
            frames.append(WireFrame(kind: bytesArray[4], body: body))
        }
        return frames
    }
}
