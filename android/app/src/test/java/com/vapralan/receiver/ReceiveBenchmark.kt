package com.vapralan.receiver

import java.io.BufferedInputStream
import java.io.BufferedOutputStream
import java.io.ByteArrayOutputStream
import java.io.DataInputStream
import java.io.File
import java.io.FileInputStream
import java.io.FileOutputStream
import java.io.InputStream
import java.security.MessageDigest
import java.util.Locale

/** Explicit JVM-only receive-path probe; not a phone/MediaStore benchmark. */
object ReceiveBenchmark {
    private class RepeatInputStream(private val one: ByteArray, private var remaining: Long) : InputStream() {
        private var pos = 0
        override fun read(): Int {
            if (remaining <= 0L) return -1
            val v = one[pos].toInt() and 0xff
            pos = (pos + 1) % one.size; remaining--
            return v
        }
        override fun read(b: ByteArray, off: Int, len: Int): Int {
            if (remaining <= 0L) return -1
            var total = 0
            while (total < len && remaining > 0L) {
                val take = minOf(len - total, one.size - pos, remaining.toInt()).toInt()
                System.arraycopy(one, pos, b, off + total, take)
                total += take; pos = (pos + take) % one.size; remaining -= take
            }
            return if (total == 0) -1 else total
        }
    }

    private fun chunkFrame(payload: ByteArray, index: Int): ByteArray {
        val meta = ("{\"type\":\"chunk\",\"id\":\"bench\",\"index\":$index,\"length\":${payload.size}}").toByteArray(Charsets.UTF_8)
        val body = ByteArrayOutputStream(4 + meta.size + payload.size)
        body.write((meta.size ushr 24) and 0xff); body.write((meta.size ushr 16) and 0xff)
        body.write((meta.size ushr 8) and 0xff); body.write(meta.size and 0xff)
        body.write(meta); body.write(payload)
        return Wire.formatFrame(Wire.KIND_CHUNK, body.toByteArray())
    }

    @JvmStatic
    fun main(args: Array<String>) {
        val outPath = if (args.isNotEmpty()) args[0] else "perf-android.json"
        val total = 1L shl 30
        val chunk = Wire.CHUNK_SIZE
        val count = (total / chunk).toInt()
        val payload = ByteArray(chunk) { i -> ((i * 31 + 7) and 0xff).toByte() }
        val frame = chunkFrame(payload, 0)
        val tempDir = File(System.getProperty("java.io.tmpdir"), "vapra-jvm-bench")
        tempDir.mkdirs()
        val staged = File(tempDir, "recv-bench.part")
        val finalFile = File(tempDir, "recv-bench.final")
        staged.delete(); finalFile.delete()
        val digest = MessageDigest.getInstance("SHA-256")
        val start = System.nanoTime()
        var written = 0L
        BufferedOutputStream(FileOutputStream(staged), 1 shl 20).use { out ->
            val reader = FrameReader(DataInputStream(BufferedInputStream(RepeatInputStream(frame, frame.size.toLong() * count), 1 shl 20)))
            for (i in 0 until count) {
                val f = reader.next()
                val info = parseChunkFrame(f)
                if (info.payloadLength != chunk) throw AssertionError("length")
                digest.update(f.buffer, info.payloadOffset, info.payloadLength)
                out.write(f.buffer, info.payloadOffset, info.payloadLength)
                written += info.payloadLength
            }
        }
        val writeMs = (System.nanoTime() - start) / 1_000_000.0
        if (written != total) throw AssertionError("size")
        val copyStart = System.nanoTime()
        BufferedOutputStream(FileOutputStream(finalFile), 1 shl 20).use { out ->
            BufferedInputStream(FileInputStream(staged), 1 shl 20).use { input ->
                val buf = ByteArray(1 shl 20)
                while (true) { val n = input.read(buf); if (n < 0) break; out.write(buf, 0, n) }
            }
        }
        val copyMs = (System.nanoTime() - copyStart) / 1_000_000.0
        val completeMs = writeMs + copyMs
        val text = String.format(Locale.ROOT,
            "{\n  \"phase\": \"%s\",\n  \"bytes\": %d,\n  \"chunkSize\": %d,\n  \"chunks\": %d,\n  \"writeMs\": %.3f,\n  \"writeMBps\": %.3f,\n  \"publishCopyMs\": %.3f,\n  \"publishCopyMBps\": %.3f,\n  \"totalMs\": %.3f,\n  \"totalMBps\": %.3f,\n  \"sha256\": \"%s\",\n  \"environment\": \"desktop JVM; not MediaStore or a phone\"\n}\n",
            System.getenv("VAPRA_BENCH_PHASE") ?: "baseline", total, chunk, count, writeMs, total * 1000.0 / writeMs / 1_000_000.0,
            copyMs, total * 1000.0 / copyMs / 1_000_000.0, completeMs, total * 1000.0 / completeMs / 1_000_000.0,
            digest.digest().joinToString("") { "%02x".format(Locale.ROOT, it.toInt() and 0xff) })
        File(outPath).writeText(text, Charsets.UTF_8)
        println("wrote $outPath (JVM simulation only)")
        staged.delete(); finalFile.delete(); tempDir.delete()
    }
}
