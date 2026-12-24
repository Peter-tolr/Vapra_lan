import XCTest
@testable import VapraReceiver

final class WireTests: XCTestCase {
    private func rawFrame(kind: UInt8, body: Data) -> Data {
        let total = UInt32(body.count + 1)
        var out = Data([UInt8((total >> 24) & 0xff), UInt8((total >> 16) & 0xff),
                        UInt8((total >> 8) & 0xff), UInt8(total & 0xff), kind])
        out.append(body)
        return out
    }

    private func jsonBody(_ object: [String: Any]) throws -> Data {
        try JSONSerialization.data(withJSONObject: object, options: [])
    }

    private func chunkFrame(id: String, index: Int, length: Int, payload: Data) throws -> WireFrame {
        let header = try jsonBody(["type": "chunk", "id": id, "index": index, "length": length])
        let n = UInt32(header.count)
        var body = Data([UInt8((n >> 24) & 0xff), UInt8((n >> 16) & 0xff),
                         UInt8((n >> 8) & 0xff), UInt8(n & 0xff)])
        body.append(header)
        body.append(payload)
        return WireFrame(kind: Wire.kindChunk, body: body)
    }

    func testFrameRoundTripAndIncrementalDecode() throws {
        let one = try Wire.jsonFrame(["type": "heartbeat"])
        let two = try Wire.jsonFrame(["type": "heartbeat_ack"])
        let decoder = WireFrameDecoder()
        XCTAssertTrue(try decoder.append(Data(one.prefix(3))).isEmpty)
        let frames = try decoder.append(Data(one.dropFirst(3)) + two)
        XCTAssertEqual(frames.count, 2)
        XCTAssertEqual(try Wire.decodeControl(frames[0].body).type, "heartbeat")
        XCTAssertEqual(try Wire.decodeControl(frames[1].body).type, "heartbeat_ack")
        XCTAssertEqual(frames[0].kind, Wire.kindJSON)
        XCTAssertNoThrow(try decoder.finish())
    }

    func testTruncatedAndBadLengthFramesAreRejected() throws {
        let one = try Wire.jsonFrame(["type": "heartbeat"])
        let partial = WireFrameDecoder()
        XCTAssertTrue(try partial.append(Data(one.prefix(one.count - 1))).isEmpty)
        XCTAssertThrowsError(try partial.finish())
        let bad = WireFrameDecoder()
        XCTAssertThrowsError(try bad.append(Data([0, 0, 0, 1]))) { error in
            XCTAssertEqual(error as? WireError, .invalidFrame)
        }
        let huge = WireFrameDecoder()
        let n = UInt32(Wire.maxFrame + 1)
        XCTAssertThrowsError(try huge.append(Data([UInt8((n >> 24) & 0xff), UInt8((n >> 16) & 0xff),
                                                    UInt8((n >> 8) & 0xff), UInt8(n & 0xff)]))) { error in
            XCTAssertEqual(error as? WireError, .frameTooLarge)
        }
    }

    func testMaximumFrameAllowedAndOneMoreRejected() throws {
        let body = Data(repeating: 0x20, count: Wire.maxFrame - 1)
        let frame = try Wire.frame(kind: Wire.kindJSON, body: body)
        XCTAssertEqual(frame.count, 4 + Wire.maxFrame)
        let decoder = WireFrameDecoder()
        let got = try decoder.append(frame)
        XCTAssertEqual(got.count, 1)
        XCTAssertEqual(got[0].body.count, Wire.maxFrame - 1)
        XCTAssertNoThrow(try decoder.finish())
        XCTAssertThrowsError(try Wire.frame(kind: Wire.kindJSON, body: body + Data([0x20]))) { error in
            XCTAssertEqual(error as? WireError, .frameTooLarge)
        }
    }

    func testChunkMetadataPayloadAndStrictValidation() throws {
        let payload = Data([1, 2, 3, 4])
        let frame = try chunkFrame(id: "file-id", index: 0, length: payload.count, payload: payload)
        let chunk = try Wire.parseChunk(frame)
        XCTAssertEqual(chunk.id, "file-id")
        XCTAssertEqual(chunk.index, 0)
        XCTAssertEqual(chunk.length, 4)
        XCTAssertEqual(chunk.payload, payload)

        XCTAssertThrowsError(try Wire.parseChunk(try chunkFrame(id: "x", index: 0, length: 3, payload: payload)))
        XCTAssertThrowsError(try Wire.parseChunk(try chunkFrame(id: "x", index: -1, length: 4, payload: payload)))
        XCTAssertThrowsError(try Wire.parseChunk(try chunkFrame(id: "x", index: 0, length: 0, payload: Data())))
        XCTAssertThrowsError(try Wire.parseChunk(WireFrame(kind: Wire.kindJSON, body: frame.body)))
    }

    func testChunkHeaderCannotClaimMoreThanControlLimit() throws {
        let n = UInt32(Wire.maxControl + 1)
        var body = Data([UInt8((n >> 24) & 0xff), UInt8((n >> 16) & 0xff),
                         UInt8((n >> 8) & 0xff), UInt8(n & 0xff)])
        body.append(Data("{}".utf8))
        XCTAssertThrowsError(try Wire.parseChunk(WireFrame(kind: Wire.kindChunk, body: body))) { error in
            XCTAssertEqual(error as? WireError, .invalidChunk)
        }
    }

    func testOversizedControlJSONIsRejectedBeforeSending() {
        let huge = String(repeating: "a", count: Wire.maxControl + 10)
        XCTAssertThrowsError(try Wire.jsonFrame(["type": "error", "message": huge])) { error in
            XCTAssertEqual(error as? WireError, .controlTooLarge)
        }
    }
}
