package com.vapralan.receiver

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class TransferMetricsTest {
    @Test fun liveRateElapsedAndStagesUseMonotonicSamples() {
        ReceiverState.reset("Test PC", "192.168.1.20", 18081, "Wi‑Fi")
        ReceiverState.beginFile("f1", "report.bin", 4L shl 20)
        val start = ReceiverState.snapshot().items[0].startedAtNanos
        ReceiverState.progress("f1", 1L shl 20, start + 1_000_000_000L)
        ReceiverState.progress("f1", 2L shl 20, start + 2_000_000_000L)
        val item = ReceiverState.snapshot().items[0]
        val line = TransferText.line(item, start + 2_500_000_000L)
        assertTrue(line.contains("接收中"))
        assertTrue(line.contains("1.0 MB/s"))
        assertTrue(line.contains("2.50 秒"))
        ReceiverState.verifying("f1")
        assertTrue(TransferText.line(ReceiverState.snapshot().items[0], start + 2_600_000_000L).contains("校验 SHA-256"))
    }

    @Test fun failureIncludesTargetNetworkTypeAndNextStep() {
        ReceiverState.reset("Test PC", "10.0.0.8", 18081, "Wi‑Fi")
        ReceiverState.beginFile("f1", "report.bin", 8)
        ReceiverState.failed("f1", "DISK_FULL", "手机写入临时文件失败")
        val msg = ReceiverState.snapshot().items[0].errorMessage
        assertTrue(msg.contains("10.0.0.8:18081"))
        assertTrue(msg.contains("Wi‑Fi"))
        assertTrue(msg.contains("下一步"))
        assertTrue(msg.contains("点重试"))
        assertEquals("DISK_FULL", ReceiverState.snapshot().items[0].errorCode)
    }

    @Test fun doneFreezesElapsedAndReportsAverageRate() {
        ReceiverState.reset("Test PC", "10.0.0.8", 18081, "Wi‑Fi")
        ReceiverState.beginFile("f1", "report.bin", 4L shl 20)
        val start = ReceiverState.snapshot().items[0].startedAtNanos
        ReceiverState.progress("f1", 4L shl 20, start + 1_000_000_000L)
        ReceiverState.done("f1", "report.bin", "Download/VapraLan/report.bin", "abc")
        val item = ReceiverState.snapshot().items[0]
        assertTrue(item.finishedAtNanos > 0L)
        val finishedLine = TransferText.line(item, item.finishedAtNanos + 9_000_000_000L)
        assertTrue(finishedLine.contains("MB/s"))
        assertTrue(finishedLine.contains("总耗时"))
        assertTrue(item.rateBytesPerSec > 0.0)
        assertTrue(TransferText.line(item, item.finishedAtNanos + 19_000_000_000L) == finishedLine)
        ReceiverState.setConnection(ConnectionState.STOPPED, "stopped")
    }
}
