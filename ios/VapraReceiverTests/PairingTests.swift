import XCTest
@testable import VapraReceiver

final class PairingTests: XCTestCase {
    func testParsesTheFixedV1PairingURI() throws {
        let raw = "vapralan://pair?v=1&host=192.168.1.23&port=18081&token=abc_DEF-123&name=Vapra%26PC%20%E5%AE%A2%E5%8E%85"
        let p = try Pairing.parse(raw)
        XCTAssertEqual(p.host, "192.168.1.23")
        XCTAssertEqual(p.port, 18081)
        XCTAssertEqual(p.token, "abc_DEF-123")
        XCTAssertEqual(p.pcName, "Vapra&PC 客厅")
    }

    func testRejectsNonVapraAndWrongVersion() {
        XCTAssertThrowsError(try Pairing.parse("https://pair?v=1&host=192.168.1.2&port=18081&token=x")) { e in
            XCTAssertEqual(e as? PairingError, .notVapra)
        }
        XCTAssertThrowsError(try Pairing.parse("vapralan://other?v=1&host=192.168.1.2&port=18081&token=x")) { e in
            XCTAssertEqual(e as? PairingError, .notVapra)
        }
        XCTAssertThrowsError(try Pairing.parse("vapralan://pair?v=2&host=192.168.1.2&port=18081&token=x")) { e in
            XCTAssertEqual(e as? PairingError, .unsupportedVersion)
        }
    }

    func testStrictRFC1918IPv4Only() {
        let ok = ["10.0.0.0", "10.255.255.255", "172.16.0.1", "172.31.255.255", "192.168.0.1", "192.168.255.254"]
        for host in ok { XCTAssertTrue(Pairing.isPrivateIPv4(host), host) }
        let bad = ["8.8.8.8", "172.15.0.1", "172.32.0.1", "192.169.255.255", "127.0.0.1", "169.254.1.2",
                   "100.64.0.1", "0.0.0.0", "192.168.1.256", "192.168.01.1", "192.168.1",
                   "192.168.1.1.1", "localhost", "::1", "fe80::1", "192.168.1.-1", "192.168.1.a"]
        for host in bad { XCTAssertFalse(Pairing.isPrivateIPv4(host), host) }
    }

    func testRejectsPublicHostInvalidPortAndToken() {
        XCTAssertThrowsError(try Pairing.parse("vapralan://pair?v=1&host=8.8.8.8&port=18081&token=x")) { e in
            XCTAssertEqual(e as? PairingError, .privateIPv4Required)
        }
        for port in ["0", "65536", "abc", ""] {
            let raw = "vapralan://pair?v=1&host=192.168.1.2&port=\(port)&token=x"
            XCTAssertThrowsError(try Pairing.parse(raw), port) { e in
                XCTAssertEqual(e as? PairingError, .invalidPort)
            }
        }
        XCTAssertThrowsError(try Pairing.parse("vapralan://pair?v=1&host=192.168.1.2&port=18081&token=")) { e in
            XCTAssertEqual(e as? PairingError, .invalidToken)
        }
        let tooLong = String(repeating: "a", count: 513)
        XCTAssertThrowsError(try Pairing.parse("vapralan://pair?v=1&host=192.168.1.2&port=18081&token=\(tooLong)")) { e in
            XCTAssertEqual(e as? PairingError, .invalidToken)
        }
    }

    func testManualInputUsesTheSameValidation() throws {
        let p = try Pairing.manual(host: " 192.168.1.8 ", port: "18081", token: "token_manual", pcName: "  我的PC  ")
        XCTAssertEqual(p.host, "192.168.1.8")
        XCTAssertEqual(p.port, 18081)
        XCTAssertEqual(p.pcName, "我的PC")
        XCTAssertThrowsError(try Pairing.manual(host: "8.8.4.4", port: "18081", token: "x"))
        XCTAssertThrowsError(try Pairing.manual(host: "192.168.1.8", port: "70000", token: "x"))
        XCTAssertThrowsError(try Pairing.manual(host: "192.168.1.8", port: "18081", token: " "))
    }

    func testFilenameSanitizeMatchesGoRules() {
        let cleaned: [String: String] = [
            "report.pdf": "report.pdf",
            "report..final.txt": "report..final.txt",
            "archive.tar.gz": "archive.tar.gz",
            ".env": ".env",
            "报告 2026.docx": "报告 2026.docx",
            "photo😀.jpg": "photo😀.jpg",
            "a\u{0}b\n.txt": "ab.txt",
            "a\u{202e}txt.exe": "atxt.exe"
        ]
        for (input, expected) in cleaned { XCTAssertEqual(Pairing.sanitizeFileName(input), expected, input) }
        let bad = ["", "   ", ".", "CON", "con.txt", "NUL.dat", "COM1", "LPT9.log",
                   "name:stream", "x.", "x ", "a<b", "a|b", String(repeating: "a", count: 256)]
        for name in bad { XCTAssertNil(Pairing.sanitizeFileName(name), name) }
    }

    func testFilenameSanitizeRejectsTraversal() {
        let bad = ["../evil.txt", "..", "a/b.txt", "a\\b.txt", "/etc/passwd", "C:\\temp\\x",
                   "C:relative", "a:b", "\\\\server\\share\\x", "..\\x"]
        for name in bad { XCTAssertNil(Pairing.sanitizeFileName(name), name) }
    }

    func testFilenameLengthIsMeasuredInUTF16CodeUnits() {
        XCTAssertEqual(Pairing.sanitizeFileName(String(repeating: "a", count: 255))?.utf16.count, 255)
        XCTAssertNil(Pairing.sanitizeFileName(String(repeating: "a", count: 256)))
        XCTAssertEqual(Pairing.sanitizeFileName(String(repeating: "😀", count: 127))?.utf16.count, 254)
        XCTAssertNil(Pairing.sanitizeFileName(String(repeating: "😀", count: 128)))
    }

    func testCollisionNamesFollowNameNumberExtensionOrder() {
        XCTAssertEqual(Pairing.candidateName("report.pdf", 0), "report.pdf")
        XCTAssertEqual(Pairing.candidateName("report.pdf", 1), "report(1).pdf")
        XCTAssertEqual(Pairing.candidateName("archive.tar.gz", 2), "archive.tar(2).gz")
        XCTAssertEqual(Pairing.candidateName("README", 1), "README(1)")
        XCTAssertEqual(Pairing.candidateName(".env", 1), ".env(1)")
        XCTAssertEqual(Pairing.uniqueName("report.pdf", existing: ["report.pdf", "report(1).pdf"]), "report(2).pdf")
        XCTAssertEqual(Pairing.uniqueName("report.pdf", existing: ["report(1).pdf"]), "report.pdf")
    }
}
