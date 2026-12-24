package com.vapralan.receiver

import java.net.URI
import java.net.URLDecoder
import java.nio.charset.StandardCharsets
import java.util.Locale

data class PairInfo(val host: String, val port: Int, val token: String, val pcName: String)

object Pairing {
    const val SCHEME = "vapralan"
    const val VERSION = 1

    /** Parse the fixed vapralan://pair?v=1&host=... URI. No DNS lookup is done. */
    fun parse(raw: String): PairInfo {
        val uri = try { URI(raw.trim()) } catch (e: Exception) { throw IllegalArgumentException("不是 Vapra 配对二维码") }
        if (uri.scheme != SCHEME || uri.host != "pair") throw IllegalArgumentException("不是 Vapra 配对二维码")
        val q = LinkedHashMap<String, String>()
        uri.rawQuery?.split('&')?.forEach { part ->
            if (part.isEmpty()) return@forEach
            val at = part.indexOf('=')
            if (at <= 0) return@forEach
            val key = decode(part.substring(0, at))
            val value = decode(part.substring(at + 1))
            if (!q.containsKey(key)) q[key] = value
        }
        if (q["v"] != VERSION.toString()) throw IllegalArgumentException("不支持的配对版本")
        val host = q["host"] ?: ""
        if (!isPrivateIPv4(host)) throw IllegalArgumentException("配对地址必须是 PC 的 RFC1918 IPv4 地址")
        val port = q["port"]?.toIntOrNull() ?: 0
        if (port !in 1..65535) throw IllegalArgumentException("配对端口无效")
        val token = q["token"] ?: ""
        if (token.isEmpty() || token.length > 512) throw IllegalArgumentException("配对 token 无效")
        val name = (q["name"] ?: "").take(120)
        return PairInfo(host, port, token, name)
    }

    private fun decode(s: String): String = URLDecoder.decode(s, StandardCharsets.UTF_8.name())

    /** Strict RFC1918 IPv4 literal only. Never resolves a hostname (no internet). */
    fun isPrivateIPv4(host: String): Boolean {
        val parts = host.split('.')
        if (parts.size != 4) return false
        val v = IntArray(4)
        for (i in parts.indices) {
            val p = parts[i]
            if (p.isEmpty() || p.length > 3 || !p.all { it in '0'..'9' }) return false
            val n = p.toIntOrNull() ?: return false
            if (n !in 0..255) return false
            v[i] = n
        }
        return v[0] == 10 || (v[0] == 172 && v[1] in 16..31) || (v[0] == 192 && v[1] == 168)
    }

    private val reserved = setOf(
        "CON", "PRN", "AUX", "NUL",
        "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
        "LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9"
    )

    private fun isBidiControl(c: Char): Boolean {
        val n = c.code
        return c == '\u200e' || c == '\u200f' || n in 0x202a..0x202e || n in 0x2066..0x2069
    }

    /** Mirrors internal/filename.Sanitize from the PC uploader/sender. */
    fun sanitizeFileName(raw: String): String? {
        if (raw.isEmpty()) return null
        if (raw == ".." || raw.contains('/') || raw.contains('\\')) return null
        if (raw.length >= 2 && raw[1] == ':' && ((raw[0] in 'a'..'z') || (raw[0] in 'A'..'Z'))) return null
        val b = StringBuilder()
        for (c in raw) {
            if (Character.isISOControl(c) || isBidiControl(c)) continue
            b.append(c)
        }
        val clean = b.toString()
        if (clean.isEmpty() || clean.isBlank() || clean == "." || clean.endsWith(".") || clean.endsWith(" ")) return null
        if (clean == "..") return null
        if (clean.any { it in "<>:\"|?*" }) return null
        var stem = clean
        val dot = clean.indexOf('.')
        if (dot >= 0) stem = clean.substring(0, dot)
        if (reserved.contains(stem.trimEnd(' ').uppercase(Locale.ROOT))) return null
        if (clean.length > 255) return null
        return clean
    }

    fun candidateName(name: String, n: Int): String {
        if (n == 0) return name
        val i = name.lastIndexOf('.')
        return if (i <= 0) "$name($n)" else name.substring(0, i) + "($n)" + name.substring(i)
    }

    fun uniqueName(name: String, existing: Set<String>): String {
        var n = 0
        while (true) {
            val candidate = candidateName(name, n++)
            if (candidate !in existing) return candidate
        }
    }
}
