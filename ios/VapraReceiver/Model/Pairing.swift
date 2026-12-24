import Foundation

struct PairInfo: Equatable {
    let host: String
    let port: Int
    let token: String
    let pcName: String
}

enum PairingError: LocalizedError, Equatable {
    case notVapra
    case unsupportedVersion
    case privateIPv4Required
    case invalidPort
    case invalidToken

    var errorDescription: String? {
        switch self {
        case .notVapra: return "不是 Vapra 配对二维码"
        case .unsupportedVersion: return "不支持的配对版本"
        case .privateIPv4Required: return "配对地址必须是 PC 的 RFC1918 IPv4 地址"
        case .invalidPort: return "配对端口无效"
        case .invalidToken: return "配对 token 无效"
        }
    }
}

/// Pairing URI, private-address, filename and collision rules mirrored from the
/// Go PC sender / Android receiver. This file has no networking side effects.
enum Pairing {
    static let scheme = "vapralan"
    static let version = 1

    static func parse(_ raw: String) throws -> PairInfo {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard let components = URLComponents(string: trimmed),
              components.scheme == scheme,
              components.host == "pair" else {
            throw PairingError.notVapra
        }
        var values: [String: String] = [:]
        for item in components.queryItems ?? [] where values[item.name] == nil {
            values[item.name] = item.value ?? ""
        }
        guard values["v"] == String(version) else { throw PairingError.unsupportedVersion }
        let host = values["host"] ?? ""
        guard isPrivateIPv4(host) else { throw PairingError.privateIPv4Required }
        guard let port = Int(values["port"] ?? ""), (1...65535).contains(port) else {
            throw PairingError.invalidPort
        }
        guard let token = values["token"], !token.isEmpty, token.count <= 512,
              token.unicodeScalars.allSatisfy({ $0.value >= 0x20 && $0.value != 0x7f }) else {
            throw PairingError.invalidToken
        }
        let name = String((values["name"] ?? "").prefix(120))
        return PairInfo(host: host, port: port, token: token, pcName: name)
    }

    static func manual(host rawHost: String, port rawPort: String, token rawToken: String,
                       pcName: String = "") throws -> PairInfo {
        let host = rawHost.trimmingCharacters(in: .whitespacesAndNewlines)
        let token = rawToken.trimmingCharacters(in: .whitespacesAndNewlines)
        guard isPrivateIPv4(host) else { throw PairingError.privateIPv4Required }
        guard let port = Int(rawPort.trimmingCharacters(in: .whitespacesAndNewlines)),
              (1...65535).contains(port) else { throw PairingError.invalidPort }
        guard !token.isEmpty, token.count <= 512,
              token.unicodeScalars.allSatisfy({ $0.value >= 0x20 && $0.value != 0x7f }) else {
            throw PairingError.invalidToken
        }
        let name = pcName.trimmingCharacters(in: .whitespacesAndNewlines)
        return PairInfo(host: host, port: port, token: token,
                        pcName: String((name.isEmpty ? "PC" : name).prefix(120)))
    }

    /// Strict RFC1918 IPv4 literals only. No DNS lookup is ever performed, and
    /// loopback, 100.64/10, public, link-local, IPv6 and hostnames are rejected.
    static func isPrivateIPv4(_ host: String) -> Bool {
        let parts = host.split(separator: ".", omittingEmptySubsequences: false)
        guard parts.count == 4 else { return false }
        var numbers: [Int] = []
        for part in parts {
            guard !part.isEmpty, part.count <= 3,
                  part.utf8.allSatisfy({ $0 >= 48 && $0 <= 57 }),
                  !(part.count > 1 && part.first == "0"),
                  let n = Int(part), (0...255).contains(n) else { return false }
            numbers.append(n)
        }
        return numbers[0] == 10
            || (numbers[0] == 172 && (16...31).contains(numbers[1]))
            || (numbers[0] == 192 && numbers[1] == 168)
    }

    private static let reservedNames: Set<String> = [
        "CON", "PRN", "AUX", "NUL",
        "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
        "LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9"
    ]

    private static func isRemovedScalar(_ scalar: Unicode.Scalar) -> Bool {
        if scalar.properties.generalCategory == .control { return true }
        let n = scalar.value
        return n == 0x200e || n == 0x200f
            || (n >= 0x202a && n <= 0x202e)
            || (n >= 0x2066 && n <= 0x2069)
    }

    /// Same acceptance rules as internal/filename.Sanitize. Control and bidi
    /// characters are removed; path syntax and Windows reserved names are
    /// rejected instead of repaired. Non-ASCII ordinary Unicode is preserved.
    static func sanitizeFileName(_ raw: String) -> String? {
        guard !raw.isEmpty else { return nil }
        if raw == ".." || raw.contains("/") || raw.contains("\\") { return nil }
        let units = Array(raw.utf16)
        if units.count >= 2 && units[1] == 58,
           (units[0] >= 65 && units[0] <= 90) || (units[0] >= 97 && units[0] <= 122) {
            return nil
        }
        var cleaned = String.UnicodeScalarView()
        for scalar in raw.unicodeScalars where !isRemovedScalar(scalar) {
            cleaned.append(scalar)
        }
        let clean = String(cleaned)
        if clean.isEmpty || clean.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
            || clean == "." || clean.hasSuffix(".") || clean.hasSuffix(" ") { return nil }
        if clean == ".." { return nil }
        let forbidden = CharacterSet(charactersIn: "<>:\"|?*")
        if clean.unicodeScalars.contains(where: { forbidden.contains($0) }) { return nil }
        var stem = clean
        if let dot = clean.firstIndex(of: ".") {
            stem = String(clean[..<dot])
        }
        let stemKey = stem.trimmingCharacters(in: CharacterSet(charactersIn: " ")).uppercased()
        if reservedNames.contains(stemKey) { return nil }
        if clean.utf16.count > 255 { return nil }
        return clean
    }

    static func candidateName(_ name: String, _ n: Int) -> String {
        guard n > 0 else { return name }
        guard let dot = name.lastIndex(of: "."), dot != name.startIndex else {
            return "\(name)(\(n))"
        }
        return String(name[..<dot]) + "(\(n))" + String(name[dot...])
    }

    static func uniqueName(_ name: String, existing: Set<String>) -> String {
        var n = 0
        while true {
            let candidate = candidateName(name, n)
            if !existing.contains(candidate) { return candidate }
            n += 1
        }
    }
}
