package com.vapralan.receiver

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.ByteArrayInputStream
import java.io.ByteArrayOutputStream
import java.io.DataInputStream
import java.io.DataOutputStream
import java.nio.charset.StandardCharsets

class ProtocolTest {
    @Test fun pairingUriParity() {
        val raw = "vapralan://pair?v=1&host=192.168.1.20&port=18081&token=abc-_123&name=My+PC%20%E7%94%B5%E8%84%91"
        val p = Pairing.parse(raw)
        assertEquals("192.168.1.20", p.host)
        assertEquals(18081, p.port)
        assertEquals("abc-_123", p.token)
        assertEquals("My PC 电脑", p.pcName)
    }

    @Test fun pairingRejectsInternetOrWrongVersion() {
        assertFalse(Pairing.isPrivateIPv4("8.8.8.8"))
        assertFalse(Pairing.isPrivateIPv4("100.64.12.3"))
        assertFalse(Pairing.isPrivateIPv4("169.254.1.2"))
        assertFalse(Pairing.isPrivateIPv4("example.com"))
        assertTrue(Pairing.isPrivateIPv4("10.1.2.3"))
        assertTrue(Pairing.isPrivateIPv4("172.31.255.1"))
        assertTrue(Pairing.isPrivateIPv4("192.168.31.196"))
        assertThrows(IllegalArgumentException::class.java) { Pairing.parse("vapralan://pair?v=1&host=8.8.8.8&port=1&token=x&name=pc") }
        assertThrows(IllegalArgumentException::class.java) { Pairing.parse("vapralan://pair?v=2&host=192.168.1.2&port=1&token=x&name=pc") }
        assertThrows(IllegalArgumentException::class.java) { Pairing.parse("https://pair?v=1&host=192.168.1.2&port=1&token=x") }
        assertThrows(IllegalArgumentException::class.java) { Pairing.parse("vapralan://pair?v=1&host=192.168.1.2&port=0&token=x&name=pc") }
    }

    @Test fun filenameSanitizeMatchesPcRules() {
        assertEquals("report(1).pdf", Pairing.candidateName("report.pdf", 1))
        assertEquals("archive.tar(1).gz", Pairing.candidateName("archive.tar.gz", 1))
        assertEquals(".env(1)", Pairing.candidateName(".env", 1))
        assertEquals("普通 报告.bin", Pairing.sanitizeFileName("普通 报告.bin"))
        assertEquals("ab.txt", Pairing.sanitizeFileName("a\u0007b.txt"))
        assertNull(Pairing.sanitizeFileName(".."))
        assertNull(Pairing.sanitizeFileName("../x.txt"))
        assertNull(Pairing.sanitizeFileName("a/b.txt"))
        assertNull(Pairing.sanitizeFileName("a\\b.txt"))
        assertNull(Pairing.sanitizeFileName("C:\\x.txt"))
        assertNull(Pairing.sanitizeFileName("CON"))
        assertNull(Pairing.sanitizeFileName("con.txt"))
        assertNull(Pairing.sanitizeFileName("trailing."))
        assertNull(Pairing.sanitizeFileName("bad:name.txt"))
        assertEquals("x(2).txt", Pairing.uniqueName("x.txt", setOf("x.txt", "x(1).txt")))
    }

    @Test fun frameRoundTripAndLimits() {
        val out = ByteArrayOutputStream()
        val dos = DataOutputStream(out)
        Wire.writeJson(dos, "{\"type\":\"hello\",\"v\":1}")
        val reader = FrameReader(DataInputStream(ByteArrayInputStream(out.toByteArray())))
        val f = reader.next()
        assertEquals(Wire.KIND_JSON, f.kind)
        assertEquals("hello", f.json().optString("type"))
        assertThrows(ProtocolException::class.java) { Wire.formatFrame(Wire.KIND_CHUNK, ByteArray(Wire.MAX_FRAME)) }
    }

    @Test fun chunkMetadataAndPayloadAreBounded() {
        val payload = ByteArray(13) { it.toByte() }
        val header = "{\"type\":\"chunk\",\"id\":\"f1\",\"index\":0,\"length\":13}".toByteArray(StandardCharsets.UTF_8)
        val body = ByteArrayOutputStream()
        DataOutputStream(body).apply { writeInt(header.size); write(header); write(payload); flush() }
        val frameBytes = Wire.formatFrame(Wire.KIND_CHUNK, body.toByteArray())
        val reader = FrameReader(DataInputStream(ByteArrayInputStream(frameBytes)))
        val f = reader.next()
        val ci = parseChunkFrame(f)
        assertEquals("f1", ci.id)
        assertEquals(0, ci.index)
        assertEquals(13, ci.payloadLength)
        assertEquals(13, ci.payloadLength)
        assertEquals(payload.toList(), f.buffer.sliceArray(ci.payloadOffset until (ci.payloadOffset + ci.payloadLength)).toList())
    }

    @Test fun truncatedAndZeroFramesRejected() {
        assertThrows(Exception::class.java) { FrameReader(DataInputStream(ByteArrayInputStream(byteArrayOf(0, 0, 0, 0)))).next() }
        assertThrows(Exception::class.java) { FrameReader(DataInputStream(ByteArrayInputStream(byteArrayOf(0, 0, 0, 1)))).next() }
        assertThrows(Exception::class.java) { FrameReader(DataInputStream(ByteArrayInputStream(byteArrayOf(0, 0, 0, 3, 1)))).next() }
    }

    @Test fun hexUsesLowercase() {
        assertEquals("0001abff", toHex(byteArrayOf(0, 1, 0xab.toByte(), 0xff.toByte())))
    }
}
