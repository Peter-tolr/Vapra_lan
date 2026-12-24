import XCTest
@testable import VapraReceiver

final class SHA256AccumulatorTests: XCTestCase {
    func testKnownVectorAndSplitUpdates() {
        let abc = Array("abc".utf8)
        var first = SHA256Accumulator()
        first.update(Data(abc[0..<1]))
        XCTAssertEqual(first.finalHex(), "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad")
        var second = SHA256Accumulator()
        second.update(Data(abc[0..<2]))
        second.update(Data(abc[2..<3]))
        XCTAssertEqual(second.finalHex(), "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad")
        XCTAssertEqual(SHA256Accumulator.hex(Data("abc".utf8)),
                       "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad")
    }

    func testEmptyInputVector() {
        var value = SHA256Accumulator()
        XCTAssertEqual(value.finalHex(), "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855")
    }
}
