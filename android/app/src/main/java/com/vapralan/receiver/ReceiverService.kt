package com.vapralan.receiver

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.SharedPreferences
import android.content.pm.ServiceInfo
import android.graphics.Color
import android.graphics.PixelFormat
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.net.Uri
import android.os.Build
import android.os.Handler
import android.os.IBinder
import android.os.Looper
import android.provider.Settings
import android.view.Gravity
import android.view.WindowManager
import android.widget.TextView
import org.json.JSONObject
import java.io.BufferedInputStream
import java.io.BufferedOutputStream
import java.io.DataInputStream
import java.io.DataOutputStream
import java.io.File
import java.io.FileOutputStream
import java.io.IOException
import java.net.InetSocketAddress
import java.net.Socket
import java.security.MessageDigest

class ReceiverService : Service() {
    companion object {
        const val ACTION_START = "com.vapralan.receiver.START"
        const val ACTION_STOP = "com.vapralan.receiver.STOP"
        const val ACTION_CANCEL = "com.vapralan.receiver.CANCEL"
        const val ACTION_RETRY = "com.vapralan.receiver.RETRY"
        const val EXTRA_HOST = "host"
        const val EXTRA_PORT = "port"
        const val EXTRA_TOKEN = "token"
        const val EXTRA_PC_NAME = "pcName"
        const val EXTRA_ID = "id"
        const val PREFS = "vapra_receiver"
        const val KEY_OVERLAY_WANTED = "overlay_wanted"
        private const val CHANNEL_ID = "vapra_receive_status"
        private const val NOTIFY_ID = 0x5641
        private const val TICK_MS = 250L

        fun start(context: Context, pair: PairInfo) {
            val i = Intent(context, ReceiverService::class.java).setAction(ACTION_START)
                .putExtra(EXTRA_HOST, pair.host).putExtra(EXTRA_PORT, pair.port)
                .putExtra(EXTRA_TOKEN, pair.token).putExtra(EXTRA_PC_NAME, pair.pcName)
            if (Build.VERSION.SDK_INT >= 26) context.startForegroundService(i) else context.startService(i)
        }

        fun action(context: Context, action: String, id: String? = null) {
            val i = Intent(context, ReceiverService::class.java).setAction(action)
            if (id != null) i.putExtra(EXTRA_ID, id)
            context.startService(i)
        }
    }

    private val handler = Handler(Looper.getMainLooper())
    @Volatile private var worker: ReceiverWorker? = null
    private lateinit var prefs: SharedPreferences
    private var overlayView: TextView? = null
    private var overlayManager: WindowManager? = null
    private var lastNotificationVersion = -1L

    private val ticker = object : Runnable {
        override fun run() {
            try {
                updateUi()
            } finally {
                handler.postDelayed(this, TICK_MS)
            }
        }
    }

    override fun onCreate() {
        super.onCreate()
        prefs = getSharedPreferences(PREFS, MODE_PRIVATE)
        val nm = getSystemService(NotificationManager::class.java)
        nm.createNotificationChannel(NotificationChannel(CHANNEL_ID, "Vapra 文件接收", NotificationManager.IMPORTANCE_LOW).apply {
            description = "PC → 手机局域网接收连接和进度"
            setShowBadge(false)
        })
        handler.post(ticker)
        cleanupStaleTempsAsync()
    }

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        when (intent?.action) {
            ACTION_STOP -> {
                worker?.shutdown()
                worker = null
                ReceiverState.setConnection(ConnectionState.STOPPED, "已断开")
                stopForeground(STOP_FOREGROUND_REMOVE)
                stopSelf()
                return START_NOT_STICKY
            }
            ACTION_CANCEL -> { worker?.cancelCurrent(intent.getStringExtra(EXTRA_ID) ?: ""); return START_NOT_STICKY }
            ACTION_RETRY -> { worker?.retry(intent.getStringExtra(EXTRA_ID) ?: ""); return START_NOT_STICKY }
            ACTION_START -> {
                val host = intent.getStringExtra(EXTRA_HOST) ?: ""
                val port = intent.getIntExtra(EXTRA_PORT, 0)
                val token = intent.getStringExtra(EXTRA_TOKEN) ?: ""
                val pcName = intent.getStringExtra(EXTRA_PC_NAME) ?: "PC"
                if (!Pairing.isPrivateIPv4(host) || port !in 1..65535 || token.isEmpty()) {
                    ReceiverState.setConnection(ConnectionState.AUTH_FAILED, "配对参数无效，请重新扫码")
                    stopSelf()
                    return START_NOT_STICKY
                }
                val cfg = Config(host, port, token, pcName.take(80))
                ensureForeground(buildNotification(ReceiverState.snapshot()))
                val old = worker
                old?.shutdown()
                Thread({
                    try { old?.join(1200) } catch (_: InterruptedException) {}
                    ReceiverState.reset(cfg.pcName, cfg.host, cfg.port, networkLabel())
                    val w = ReceiverWorker(this, cfg)
                    worker = w
                    w.start()
                }, "VapraReceiverSwitch").start()
                return START_STICKY
            }
            else -> return START_NOT_STICKY
        }
    }

    private fun ensureForeground(n: Notification) {
        if (Build.VERSION.SDK_INT >= 29) {
            startForeground(NOTIFY_ID, n, ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC)
        } else {
            startForeground(NOTIFY_ID, n)
        }
    }

    override fun onDestroy() {
        handler.removeCallbacks(ticker)
        worker?.shutdown()
        worker = null
        removeOverlay()
        super.onDestroy()
    }

    private fun networkLabel(): String {
        return try {
            val cm = getSystemService(ConnectivityManager::class.java)
            val caps = cm.getNetworkCapabilities(cm.activeNetwork) ?: return "无活动网络"
            when {
                caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN) -> "VPN（可能阻断局域网）"
                caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) -> "Wi‑Fi"
                caps.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET) -> "以太网"
                caps.hasTransport(NetworkCapabilities.TRANSPORT_CELLULAR) -> "移动网络（不是局域网 Wi‑Fi）"
                else -> "其他网络"
            }
        } catch (_: Exception) { "局域网（无法读取网络类型）" }
    }

    private fun notificationText(s: ReceiverUiSnapshot): String {
        val active = s.items.lastOrNull { it.status == ReceiveStatus.RECEIVING }
        if (s.connection == ConnectionState.CONNECTED) {
            if (active != null) return "接收中：${active.name}  ${percent(active.sent, active.size)}% · ${TransferText.line(active, System.nanoTime())}"
            val done = s.items.lastOrNull { it.status == ReceiveStatus.DONE }
            if (done != null) return "已保存：${done.savedName}"
            return "已连接 ${s.pcName} · 等待电脑发送"
        }
        return s.detail.ifBlank { s.connection.name }
    }

    private fun buildNotification(s: ReceiverUiSnapshot): Notification {
        val launch = Intent(this, MainActivity::class.java).addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP)
        val contentPi = PendingIntent.getActivity(this, 0, launch, PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE)
        val stopPi = PendingIntent.getService(this, 1, Intent(this, ReceiverService::class.java).setAction(ACTION_STOP), PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE)
        return Notification.Builder(this, CHANNEL_ID)
            .setSmallIcon(android.R.drawable.stat_sys_download)
            .setContentTitle("Vapra 接收 · " + connectionTitle(s.connection))
            .setContentText(notificationText(s))
            .setSubText(s.pcName)
            .setOngoing(true)
            .setOnlyAlertOnce(true)
            .setContentIntent(contentPi)
            .addAction(0, "停止接收", stopPi)
            .build()
    }

    private fun percent(sent: Long, size: Long): Int = if (size <= 0) 0 else ((sent * 100) / size).toInt().coerceIn(0, 100)

    private fun connectionTitle(c: ConnectionState): String = when (c) {
        ConnectionState.CONNECTED -> "已连接"
        ConnectionState.CONNECTING -> "连接中"
        ConnectionState.RECONNECTING -> "重连中"
        ConnectionState.AUTH_FAILED -> "需重新扫码"
        ConnectionState.STOPPED -> "已停止"
        else -> "等待配对"
    }

    private fun updateUi() {
        val snap = ReceiverState.snapshot()
        if (snap.version != lastNotificationVersion) {
            lastNotificationVersion = snap.version
            if (worker != null) {
                getSystemService(NotificationManager::class.java).notify(NOTIFY_ID, buildNotification(snap))
            }
        }
        refreshOverlay(snap)
    }

    private fun refreshOverlay(snap: ReceiverUiSnapshot) {
        val wanted = prefs.getBoolean(KEY_OVERLAY_WANTED, false)
        val allowed = Settings.canDrawOverlays(this)
        if (!wanted || !allowed) {
            removeOverlay()
            return
        }
        var tv = overlayView
        if (tv == null) {
            tv = TextView(this).apply {
                setTextColor(Color.WHITE)
                textSize = 13f
                setPadding(28, 18, 28, 18)
                setBackgroundColor(Color.argb(215, 18, 45, 32))
                maxLines = 5
            }
            val wm = getSystemService(WindowManager::class.java)
            val p = WindowManager.LayoutParams(
                WindowManager.LayoutParams.WRAP_CONTENT, WindowManager.LayoutParams.WRAP_CONTENT,
                WindowManager.LayoutParams.TYPE_APPLICATION_OVERLAY,
                WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE or WindowManager.LayoutParams.FLAG_NOT_TOUCHABLE or WindowManager.LayoutParams.FLAG_LAYOUT_IN_SCREEN,
                PixelFormat.TRANSLUCENT
            )
            p.gravity = Gravity.TOP or Gravity.END
            p.x = dp(12)
            p.y = dp(90)
            try { wm.addView(tv, p); overlayManager = wm; overlayView = tv } catch (_: Exception) { overlayView = null }
        }
        val active = snap.items.lastOrNull { it.status == ReceiveStatus.RECEIVING || it.status == ReceiveStatus.VERIFYING }
        val line = if (active != null) "${active.name}  ${percent(active.sent, active.size)}%\n${TransferText.line(active, System.nanoTime())}" else snap.detail.ifBlank { connectionTitle(snap.connection) }
        tv?.text = "Vapra 接收 · ${connectionTitle(snap.connection)}\n$line"
    }

    private fun removeOverlay() {
        val v = overlayView ?: return
        overlayView = null
        try { overlayManager?.removeView(v) } catch (_: Exception) {}
        overlayManager = null
    }

    private fun dp(n: Int): Int = (n * resources.displayMetrics.density).toInt()

    private fun cleanupStaleTempsAsync() {
        Thread({
            try {
                val dir = File(cacheDir, "vapra-receive")
                dir.listFiles()?.filter { it.name.endsWith(".part") }?.forEach { it.delete() }
            } catch (_: Exception) {}
        }, "VapraReceiverCleanup").start()
    }

    private data class Config(val host: String, val port: Int, val token: String, val pcName: String)

    private class TerminalPairingException(message: String) : Exception(message)

    private class CachedAck(val savedName: String, val savedPath: String, val size: Long, val sha256: String, val uri: Uri?)

    private class Incoming(val id: String, val name: String, val size: Long, val temp: File, val out: BufferedOutputStream, val digest: MessageDigest) {
        var received: Long = 0
        var nextIndex: Int = 0
        var verifying: Boolean = false
    }

    private class ReceiverWorker(private val service: ReceiverService, private val cfg: Config) : Thread("VapraReceiverWorker") {
        @Volatile private var stopped = false
        @Volatile private var socket: Socket? = null
        @Volatile private var output: DataOutputStream? = null
        @Volatile private var heartbeat: Thread? = null
        @Volatile private var maxFileBytes = 16L shl 30
        private val writeLock = Any()
        private val stateLock = Any()
        private var current: Incoming? = null
        private val ignored = HashSet<String>()
        private val completed = HashMap<String, CachedAck>()

        fun shutdown() {
            stopped = true
            try { socket?.close() } catch (_: Exception) {}
            interrupt()
        }

        private fun closeSocket() { try { socket?.close() } catch (_: Exception) {} }

        private fun send(obj: JSONObject) {
            synchronized(writeLock) {
                val out = output ?: throw IOException("not connected")
                Wire.writeJson(out, obj.toString())
            }
        }

        private fun sendError(id: String, code: String, message: String) {
            try {
                send(JSONObject().put("type", "error").put("id", id).put("code", code).put("message", message))
            } catch (_: Exception) {}
        }

        override fun run() {
            var backoff = 1000L
            while (!stopped) {
                val net = service.networkLabel()
                ReceiverState.setConnection(ConnectionState.CONNECTING, "正在连接 ${cfg.host}:${cfg.port}（$net）…请确认同一 Wi-Fi、电脑窗口仍运行。")
                try {
                    val s = Socket()
                    socket = s
                    s.tcpNoDelay = true
                    s.keepAlive = true
                    s.connect(InetSocketAddress(cfg.host, cfg.port), 7000)
                    s.soTimeout = 10000
                    val reader = FrameReader(DataInputStream(BufferedInputStream(s.getInputStream())))
                    val writer = DataOutputStream(BufferedOutputStream(s.getOutputStream()))
                    synchronized(writeLock) { output = writer }
                    send(JSONObject().put("type", "hello").put("v", Wire.VERSION).put("token", cfg.token)
                        .put("device", (Build.MANUFACTURER + " " + Build.MODEL).take(120)))
                    val first = reader.next()
                    if (first.kind != Wire.KIND_JSON) throw ProtocolException("handshake frame is not JSON")
                    val ho = first.json()
                    val firstType = ho.optString("type")
                    if (firstType == "error") {
                        val code = ho.optString("code")
                        val msg = ho.optString("message").ifBlank { "配对失败：$code" }
                        if (code == "TOKEN_INVALID" || code == "VERSION_UNSUPPORTED") throw TerminalPairingException(msg)
                        throw IOException("PC 拒绝连接：$code")
                    }
                    if (firstType != "hello_ok" || ho.optInt("v", 0) != Wire.VERSION) throw ProtocolException("hello_ok 版本或类型不匹配")
                    if (ho.optInt("chunkSize", 0) != Wire.CHUNK_SIZE) throw ProtocolException("PC 分片大小不兼容")
                    maxFileBytes = ho.optLong("maxFileBytes", 16L shl 30)
                    s.soTimeout = 90000
                    synchronized(stateLock) { ignored.clear() }
                    backoff = 1000L
                    ReceiverState.setConnection(ConnectionState.CONNECTED, "已连接 ${cfg.pcName} · ${cfg.host}:${cfg.port} · $net")
                    startHeartbeat(writer)
                    receiveLoop(reader)
                } catch (e: TerminalPairingException) {
                    if (!stopped) ReceiverState.setConnection(ConnectionState.AUTH_FAILED, "配对失败（${cfg.host}:${cfg.port} · $net）：${e.message ?: "TOKEN_INVALID"}。下一步：请重新扫描电脑浮窗中的发送二维码，检查电脑仍运行同一会话。")
                    return
                } catch (e: Exception) {
                    if (stopped) return
                    abortCurrent()
                    ReceiverState.waitingAfterDrop()
                    ReceiverState.setConnection(ConnectionState.RECONNECTING, "连接中断：${cfg.host}:${cfg.port}（$net）不可达。下一步：确认同一 Wi-Fi/非访客网络、电脑窗口仍在、Windows 防火墙已允许专用网络；将自动重连。")
                } finally {
                    stopHeartbeat()
                    closeSocket()
                    socket = null
                    synchronized(writeLock) { output = null }
                    abortCurrent()
                }
                if (stopped) break
                try { Thread.sleep(backoff) } catch (_: InterruptedException) { if (stopped) break }
                backoff = minOf(backoff * 2, 5000L)
            }
        }

        private fun startHeartbeat(out: DataOutputStream) {
            stopHeartbeat()
            val t = Thread({
                while (!stopped) {
                    try { Thread.sleep(5000) } catch (_: InterruptedException) { return@Thread }
                    try { send(JSONObject().put("type", "heartbeat")) } catch (_: Exception) { closeSocket(); return@Thread }
                }
            }, "VapraReceiverHeartbeat")
            t.isDaemon = true
            heartbeat = t
            t.start()
        }

        private fun stopHeartbeat() { heartbeat?.interrupt(); heartbeat = null }

        private fun receiveLoop(reader: FrameReader) {
            while (!stopped) {
                val f = reader.next()
                if (f.kind == Wire.KIND_CHUNK) { handleChunk(f); continue }
                if (f.kind != Wire.KIND_JSON) throw ProtocolException("unexpected frame kind")
                val o = f.json()
                when (o.optString("type")) {
                    "file_begin" -> beginFile(o)
                    "file_end" -> finishFile(o)
                    "heartbeat" -> send(JSONObject().put("type", "heartbeat_ack"))
                    "heartbeat_ack", "cancel_ack" -> {}
                    "cancel" -> remoteCancel(o)
                    "error" -> remoteError(o)
                    else -> throw ProtocolException("unknown PC control")
                }
            }
        }

        private fun beginFile(o: JSONObject) {
            val id = o.optString("id")
            val rawName = o.optString("name")
            val size = o.optLong("size", -1)
            if (id.isEmpty() || id.length > 128 || id.any { it <= ' ' || it == '/' || it == '\\' }) {
                sendError("", "PROTOCOL_ERROR", "invalid file id")
                return
            }
            val clean = Pairing.sanitizeFileName(rawName)
            if (clean == null) {
                ReceiverState.beginFile(id, "无效文件名", size)
                ReceiverState.failed(id, "INVALID_NAME", "文件名不安全，已拒绝")
                sendError(id, "INVALID_NAME", "文件名不安全")
                synchronized(stateLock) { ignored.add(id) }
                return
            }
            if (size < 0 || size > maxFileBytes) {
                ReceiverState.beginFile(id, clean, size.coerceAtLeast(0))
                ReceiverState.failed(id, if (size < 0) "INVALID_SIZE" else "FILE_TOO_LARGE", "文件大小无效或超过电脑端上限")
                sendError(id, if (size < 0) "INVALID_SIZE" else "FILE_TOO_LARGE", "文件大小无效或超过上限")
                synchronized(stateLock) { ignored.add(id) }
                return
            }
            synchronized(stateLock) {
                if (current != null) throw ProtocolException("file_begin before previous file_end")
            }
            val dir = File(service.cacheDir, "vapra-receive").apply { mkdirs() }
            val temp = try { File.createTempFile("recv-", ".part", dir) } catch (_: Exception) {
                ReceiverState.beginFile(id, clean, size)
                ReceiverState.failed(id, "STORAGE_FAILED", "无法创建临时接收文件")
                sendError(id, "STORAGE_FAILED", "无法创建临时接收文件")
                synchronized(stateLock) { ignored.add(id) }
                return
            }
            val stream = try { BufferedOutputStream(FileOutputStream(temp), 1 shl 20) } catch (_: Exception) {
                temp.delete()
                ReceiverState.beginFile(id, clean, size)
                ReceiverState.failed(id, "STORAGE_FAILED", "无法打开临时接收文件")
                sendError(id, "STORAGE_FAILED", "无法打开临时接收文件")
                synchronized(stateLock) { ignored.add(id) }
                return
            }
            val digest = MessageDigest.getInstance("SHA-256")
            synchronized(stateLock) {
                current = Incoming(id, clean, size, temp, stream, digest)
                ignored.remove(id)
            }
            ReceiverState.beginFile(id, clean, size)
        }

        private fun handleChunk(f: Frame) {
            val info = parseChunkFrame(f)
            var errCode = ""
            var errMsg = ""
            synchronized(stateLock) {
                val cur = current
                if (cur == null || cur.id != info.id) {
                    if (ignored.contains(info.id)) return
                    throw ProtocolException("chunk for unexpected file")
                }
                val expect = minOf(Wire.CHUNK_SIZE.toLong(), cur.size - cur.received)
                if (info.index != cur.nextIndex || info.payloadLength.toLong() != expect || cur.received + info.payloadLength > cur.size) {
                    errCode = "CHUNK_INVALID"
                    errMsg = "分片序号或长度不符合预期"
                } else {
                    try {
                        cur.digest.update(f.buffer, info.payloadOffset, info.payloadLength)
                        cur.out.write(f.buffer, info.payloadOffset, info.payloadLength)
                        cur.received += info.payloadLength
                        cur.nextIndex++
                        ReceiverState.progress(cur.id, cur.received)
                    } catch (e: Exception) {
                        errCode = if (cur.received + info.payloadLength > service.cacheDir.usableSpace) "DISK_FULL" else "WRITE_FAILED"
                        errMsg = "手机写入临时文件失败"
                    }
                }
            }
            if (errCode.isNotEmpty()) failCurrent(info.id, errCode, errMsg)
        }

        private fun failCurrent(id: String, code: String, message: String) {
            synchronized(stateLock) {
                val cur = current
                if (cur != null && cur.id == id) {
                    current = null
                    try { cur.out.close() } catch (_: Exception) {}
                    cur.temp.delete()
                    ignored.add(id)
                } else if (cur == null) {
                    ignored.add(id)
                }
            }
            ReceiverState.failed(id, code, message)
            sendError(id, code, message)
            if (code == "CHUNK_INVALID" || code == "WRITE_FAILED") {
                // Keep the connection alive: PC will read the error and move on.
            }
        }

        private fun finishFile(o: JSONObject) {
            val id = o.optString("id")
            val expected = o.optString("sha256").lowercase()
            val cur: Incoming
            synchronized(stateLock) {
                val c = current
                if (c == null || c.id != id) {
                    if (ignored.contains(id)) return
                    throw ProtocolException("file_end for unexpected file")
                }
                cur = c
                cur.verifying = true
            }
            ReceiverState.verifying(id)
            var flushError: Exception? = null
            try { cur.out.flush(); cur.out.close() } catch (e: Exception) { flushError = e }
            val actual = toHex(cur.digest.digest())
            if (flushError != null) {
                synchronized(stateLock) { current = null; ignored.add(id) }
                cur.temp.delete()
                ReceiverState.failed(id, "WRITE_FAILED", "手机写入临时文件失败，未发布")
                sendError(id, "WRITE_FAILED", "手机写入临时文件失败，未发布")
                return
            }
            if (cur.received != cur.size || expected.length != 64 || !actual.equals(expected, true)) {
                val code = if (cur.received != cur.size) "CHUNK_MISSING" else "CHECKSUM_MISMATCH"
                synchronized(stateLock) { current = null; ignored.add(id) }
                cur.temp.delete()
                ReceiverState.failed(id, code, if (code == "CHECKSUM_MISMATCH") "SHA-256 不一致，临时文件已删除，未发布" else "分片未到齐，未发布")
                sendError(id, code, "手机端校验失败，未发布文件")
                return
            }

            val cached = synchronized(stateLock) { completed[id] }
            if (cached != null && cached.size == cur.size && cached.sha256 == actual) {
                cur.temp.delete()
                synchronized(stateLock) { current = null }
                ReceiverState.done(id, cached.savedName, cached.savedPath, cached.sha256)
                sendAck(id, cached.savedName, cached.savedPath, cur.size, actual)
                return
            }

            val result = try {
                DownloadStore(service).publish(cur.temp, cur.name)
            } catch (e: PublishFailure) {
                synchronized(stateLock) { current = null; ignored.add(id) }
                cur.temp.delete()
                ReceiverState.failed(id, e.code, e.message ?: "手机保存失败")
                sendError(id, e.code, e.message ?: "手机保存失败")
                return
            } catch (e: Exception) {
                synchronized(stateLock) { current = null; ignored.add(id) }
                cur.temp.delete()
                ReceiverState.failed(id, "STORAGE_FAILED", "手机保存失败：" + (e.message ?: "存储错误"))
                sendError(id, "STORAGE_FAILED", "手机保存失败")
                return
            }
            cur.temp.delete()
            val cachedAck = CachedAck(result.savedName, result.savedPath, cur.size, actual, result.uri)
            synchronized(stateLock) {
                completed[id] = cachedAck
                current = null
                ignored.remove(id)
            }
            ReceiverState.done(id, result.savedName, result.savedPath, actual)
            sendAck(id, result.savedName, result.savedPath, cur.size, actual)
        }

        private fun sendAck(id: String, savedName: String, savedPath: String, size: Long, sha: String) {
            send(JSONObject().put("type", "file_ack").put("id", id).put("savedName", savedName)
                .put("savedPath", savedPath).put("size", size).put("sha256", sha))
        }

        private fun remoteCancel(o: JSONObject) {
            val id = o.optString("id")
            val cur = synchronized(stateLock) {
                val c = current
                if (c != null && c.id == id && !c.verifying) { current = null; ignored.add(id); c } else null
            }
            if (cur != null) {
                try { cur.out.close() } catch (_: Exception) {}
                cur.temp.delete()
                ReceiverState.canceled(id)
                try { send(JSONObject().put("type", "cancel_ack").put("id", id)) } catch (_: Exception) {}
            }
        }

        private fun remoteError(o: JSONObject) {
            val id = o.optString("id")
            val code = o.optString("code").ifBlank { "REMOTE_ERROR" }
            val msg = o.optString("message").ifBlank { "电脑端发送失败" }
            val cur = synchronized(stateLock) {
                val c = current
                if (c != null && c.id == id) { current = null; c } else null
            }
            if (cur != null) {
                try { cur.out.close() } catch (_: Exception) {}
                cur.temp.delete()
                ReceiverState.failed(id, code, msg)
            } else {
                synchronized(stateLock) { ignored.add(id) }
            }
        }

        private fun abortCurrent() {
            val cur = synchronized(stateLock) { val c = current; current = null; c }
            if (cur != null) {
                try { cur.out.close() } catch (_: Exception) {}
                cur.temp.delete()
            }
        }

        fun cancelCurrent(id: String) {
            val cur = synchronized(stateLock) {
                val c = current
                if (c != null && c.id == id && !c.verifying) { current = null; ignored.add(id); c } else null
            }
            if (cur == null) return
            try { cur.out.close() } catch (_: Exception) {}
            cur.temp.delete()
            ReceiverState.canceled(id)
            try { send(JSONObject().put("type", "cancel").put("id", id).put("reason", "user_cancelled")) } catch (_: Exception) {}
        }

        fun retry(id: String) {
            try { send(JSONObject().put("type", "retry").put("id", id)) } catch (_: Exception) {}
        }
    }
}