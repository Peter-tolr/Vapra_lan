package com.vapralan.receiver

import java.util.Locale

/** Pure formatting helpers shared by the activity, notification and overlay. */
object TransferText {
    fun stage(status: ReceiveStatus): String = when (status) {
        ReceiveStatus.RECEIVING -> "接收中"
        ReceiveStatus.VERIFYING -> "校验 SHA-256 / 准备发布"
        ReceiveStatus.DONE -> "完成"
        ReceiveStatus.FAILED -> "失败"
        ReceiveStatus.CANCELED -> "已取消"
        ReceiveStatus.WAITING -> "等待重连"
    }

    fun elapsedSeconds(startedAtNanos: Long, finishedAtNanos: Long, nowNanos: Long): Double {
        if (startedAtNanos <= 0L) return 0.0
        val end = if (finishedAtNanos > 0L) finishedAtNanos else nowNanos
        return ((end - startedAtNanos).coerceAtLeast(0L)).toDouble() / 1_000_000_000.0
    }

    fun line(item: ReceivedItem, nowNanos: Long): String {
        if (item.startedAtNanos <= 0L) return ""
        val secs = elapsedSeconds(item.startedAtNanos, item.finishedAtNanos, nowNanos)
        val rate = if (item.status == ReceiveStatus.DONE && secs > 0.0 && item.size > 0) item.size.toDouble() / secs else item.rateBytesPerSec
        return String.format(Locale.ROOT, "%s · %.1f MB/s · 总耗时 %.2f 秒", stage(item.status), rate / 1_000_000.0, secs)
    }
}
