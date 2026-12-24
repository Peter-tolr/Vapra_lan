package com.vapralan.receiver

import org.json.JSONObject
import java.io.ByteArrayOutputStream
import java.io.DataInputStream
import java.io.DataOutputStream
import java.io.IOException
import java.nio.charset.StandardCharsets

/** Version-1 LAN PC → phone wire helpers. All integers are big-endian. */
object Wire {
    const val VERSION = 1
    const val CHUNK_SIZE = 4 * 1024 * 1024
    const val MAX_CONTROL = 64 * 1024
    const val MAX_FRAME = CHUNK_SIZE + 64 * 1024
    const val KIND_JSON: Int = 1
    const val KIND_CHUNK: Int = 2

    fun formatFrame(kind: Int, body: ByteArray): ByteArray {
        if (body.isEmpty() && kind == KIND_CHUNK) throw ProtocolException("empty chunk frame")
        val total = 1 + body.size
        if (total < 2 || total > MAX_FRAME) throw ProtocolException("frame exceeds protocol limit")
        val out = ByteArrayOutputStream(total + 4)
        val d = DataOutputStream(out)
        d.writeInt(total)
        d.writeByte(kind)
        d.write(body)
        d.flush()
        return out.toByteArray()
    }

    fun writeJson(out: DataOutputStream, json: String) {
        val b = json.toByteArray(StandardCharsets.UTF_8)
        if (b.size > MAX_CONTROL) throw ProtocolException("control frame too large")
        out.write(formatFrame(KIND_JSON, b))
        out.flush()
    }
}

class ProtocolException(message: String) : IOException(message)

class Frame(
    val kind: Int,
    val buffer: ByteArray,
    val bodyOffset: Int,
    val bodyLength: Int
) {
    fun json(): JSONObject = JSONObject(String(buffer, bodyOffset, bodyLength, StandardCharsets.UTF_8))
}

/** Reuses one bounded buffer; callers must finish reading each frame before next(). */
class FrameReader(private val input: DataInputStream) {
    private val buffer = ByteArray(Wire.MAX_FRAME)

    fun next(): Frame {
        val n = input.readInt()
        if (n < 2 || n > Wire.MAX_FRAME) throw ProtocolException("invalid frame length $n")
        input.readFully(buffer, 0, n)
        val kind = buffer[0].toInt() and 0xff
        return Frame(kind, buffer, 1, n - 1)
    }
}

data class ChunkInfo(val id: String, val index: Int, val payloadLength: Int, val payloadOffset: Int)

fun parseChunkFrame(frame: Frame): ChunkInfo {
    if (frame.kind != Wire.KIND_CHUNK) throw ProtocolException("not a chunk frame")
    val buf = frame.buffer
    val off = frame.bodyOffset
    val len = frame.bodyLength
    if (len < 5) throw ProtocolException("chunk metadata missing")
    val headerLen = ((buf[off].toInt() and 0xff) shl 24) or
        ((buf[off + 1].toInt() and 0xff) shl 16) or
        ((buf[off + 2].toInt() and 0xff) shl 8) or (buf[off + 3].toInt() and 0xff)
    if (headerLen <= 0 || headerLen > Wire.MAX_CONTROL || headerLen > len - 4) throw ProtocolException("invalid chunk metadata length")
    val obj = JSONObject(String(buf, off + 4, headerLen, StandardCharsets.UTF_8))
    if (obj.optString("type") != "chunk") throw ProtocolException("not a chunk control")
    val id = obj.optString("id")
    if (id.isEmpty()) throw ProtocolException("chunk id missing")
    val index = obj.optInt("index", -1)
    if (index < 0) throw ProtocolException("chunk index invalid")
    val payloadOffset = off + 4 + headerLen
    val payloadLength = len - 4 - headerLen
    if (payloadLength <= 0 || payloadLength > Wire.CHUNK_SIZE) throw ProtocolException("chunk payload length invalid")
    if (obj.optInt("length", -1) != payloadLength) throw ProtocolException("chunk length mismatch")
    return ChunkInfo(id, index, payloadLength, payloadOffset)
}

fun controlType(obj: JSONObject): String = obj.optString("type")

fun toHex(bytes: ByteArray): String {
    val out = StringBuilder(bytes.size * 2)
    for (b in bytes) {
        val n = b.toInt() and 0xff
        out.append("0123456789abcdef"[n ushr 4])
        out.append("0123456789abcdef"[n and 15])
    }
    return out.toString()
}
