package com.vapralan.receiver

import java.util.Collections

enum class ConnectionState { IDLE, CONNECTING, CONNECTED, RECONNECTING, AUTH_FAILED, STOPPED, UNAVAILABLE }

enum class ReceiveStatus { RECEIVING, VERIFYING, DONE, FAILED, CANCELED, WAITING }

data class ReceivedItem(
    val id: String,
    val name: String,
    val size: Long,
    val sent: Long,
    val status: ReceiveStatus,
    val savedName: String = "",
    val savedPath: String = "",
    val sha256: String = "",
    val errorCode: String = "",
    val errorMessage: String = "",
    val startedAtNanos: Long = 0L,
    val finishedAtNanos: Long = 0L,
    val lastProgressAtNanos: Long = 0L,
    val lastProgressBytes: Long = 0L,
    val rateBytesPerSec: Double = 0.0
)

data class ReceiverUiSnapshot(
    val version: Long,
    val connection: ConnectionState,
    val detail: String,
    val pcName: String,
    val items: List<ReceivedItem>
)

/** In-process state shared by MainActivity, ReceiverService and the optional overlay. */
object ReceiverState {
    private val lock = Any()
    private var version = 0L
    private var connection = ConnectionState.IDLE
    private var detail = ""
    private var pcName = ""
    private val items = ArrayList<ReceivedItem>()
    private var targetHost = ""
    private var targetPort = 0
    private var networkType = "局域网"

    fun snapshot(): ReceiverUiSnapshot = synchronized(lock) {
        ReceiverUiSnapshot(version, connection, detail, pcName, Collections.unmodifiableList(ArrayList(items)))
    }

    fun reset(pcName: String, host: String = "", port: Int = 0, network: String = "局域网") = synchronized(lock) {
        items.clear()
        this.pcName = pcName
        targetHost = host
        targetPort = port
        networkType = network
        connection = ConnectionState.CONNECTING
        detail = "正在连接 $host:$port（$network）…请确认同一 Wi-Fi、电脑窗口仍运行。"
        version++
    }

    fun setConnection(state: ConnectionState, detail: String) = synchronized(lock) {
        connection = state
        this.detail = detail
        version++
    }

    fun beginFile(id: String, rawName: String, size: Long) = synchronized(lock) {
        val clean = Pairing.sanitizeFileName(rawName) ?: rawName
        val old = items.indexOfFirst { it.id == id }
        val started = System.nanoTime()
        val fresh = ReceivedItem(id, clean, size, 0, ReceiveStatus.RECEIVING, startedAtNanos = started, lastProgressAtNanos = started)
        if (old >= 0) items[old] = fresh else items.add(fresh)
        version++
    }

    fun progress(id: String, sent: Long, nowNanos: Long = System.nanoTime()) = synchronized(lock) {
        val i = items.indexOfFirst { it.id == id }
        if (i >= 0) {
            val old = items[i]
            var rate = old.rateBytesPerSec
            var sampleAt = old.lastProgressAtNanos
            var sampleBytes = old.lastProgressBytes
            val dt = nowNanos - old.lastProgressAtNanos
            if (dt >= 100_000_000L && sent > old.lastProgressBytes) {
                rate = (sent - old.lastProgressBytes).toDouble() * 1_000_000_000.0 / dt.toDouble()
                sampleAt = nowNanos
                sampleBytes = sent
            }
            items[i] = old.copy(sent = sent, status = ReceiveStatus.RECEIVING, rateBytesPerSec = rate, lastProgressAtNanos = sampleAt, lastProgressBytes = sampleBytes)
            version++
        }
    }

    fun verifying(id: String) = synchronized(lock) {
        val i = items.indexOfFirst { it.id == id }
        if (i >= 0) { items[i] = items[i].copy(status = ReceiveStatus.VERIFYING); version++ }
    }

    fun done(id: String, savedName: String, savedPath: String, sha256: String) = synchronized(lock) {
        val i = items.indexOfFirst { it.id == id }
        if (i >= 0) {
            val old = items[i]
            val end = System.nanoTime()
            val elapsed = (end - old.startedAtNanos).coerceAtLeast(1L).toDouble()
            val rate = if (old.size > 0) old.size.toDouble() * 1_000_000_000.0 / elapsed else old.rateBytesPerSec
            items[i] = old.copy(status = ReceiveStatus.DONE, sent = old.size, savedName = savedName, savedPath = savedPath, sha256 = sha256, errorCode = "", errorMessage = "", finishedAtNanos = end, rateBytesPerSec = rate)
        }
        version++
    }

    fun failed(id: String, code: String, message: String) = synchronized(lock) {
        val i = items.indexOfFirst { it.id == id }
        if (i >= 0) {
            val old = items[i]
            val end = if (old.finishedAtNanos > 0) old.finishedAtNanos else System.nanoTime()
            val next = when (code) {
                "DISK_FULL" -> "请释放手机存储后点重试"
                "TOKEN_INVALID", "VERSION_UNSUPPORTED" -> "请重新扫描电脑发送二维码"
                "WRITE_FAILED", "STORAGE_FAILED" -> "请检查下载空间和存储权限后点重试"
                "CHECKSUM_MISMATCH", "CHUNK_MISSING" -> "请检查 Wi-Fi 稳定性后点重试"
                else -> "请确认同一 Wi-Fi、电脑窗口仍在并检查 Windows 防火墙后点重试"
            }
            val where = if (targetHost.isNotBlank()) "（$targetHost:$targetPort · $networkType）" else "（局域网）"
            items[i] = old.copy(status = ReceiveStatus.FAILED, errorCode = code, errorMessage = "$message$where；下一步：$next", finishedAtNanos = end, rateBytesPerSec = 0.0)
            version++
        }
    }

    fun canceled(id: String) = synchronized(lock) {
        val i = items.indexOfFirst { it.id == id }
        if (i >= 0) {
            val old = items[i]
            val end = if (old.finishedAtNanos > 0) old.finishedAtNanos else System.nanoTime()
            items[i] = old.copy(status = ReceiveStatus.CANCELED, errorCode = "CANCELED", errorMessage = "已取消", finishedAtNanos = end, rateBytesPerSec = 0.0)
            version++
        }
    }

    fun waitingAfterDrop() = synchronized(lock) {
        for (i in items.indices) {
            val it = items[i]
            if (it.status == ReceiveStatus.RECEIVING || it.status == ReceiveStatus.VERIFYING) {
                items[i] = it.copy(status = ReceiveStatus.WAITING, errorCode = "", errorMessage = "连接中断；请确认同一 Wi-Fi（当前 $networkType）、电脑端口 $targetPort 仍开放、Windows 防火墙已允许。等待重连后由电脑重发。", finishedAtNanos = System.nanoTime(), rateBytesPerSec = 0.0)
            }
        }
        version++
    }
}