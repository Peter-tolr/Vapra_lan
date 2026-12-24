import Foundation
import CryptoKit

/// Incremental SHA-256 used by the receive path. Kept separate so the exact
/// implementation is covered by unit tests with known vectors and split input.
struct SHA256Accumulator {
    private var hasher = SHA256()

    mutating func update(_ data: Data) {
        hasher.update(data: data)
    }

    mutating func finalHex() -> String {
        hasher.finalize().map { String(format: "%02x", $0) }.joined()
    }

    static func hex(_ data: Data) -> String {
        var value = SHA256Accumulator()
        value.update(data)
        return value.finalHex()
    }
}
