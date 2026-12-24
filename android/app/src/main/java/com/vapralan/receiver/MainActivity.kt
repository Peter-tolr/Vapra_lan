package com.vapralan.receiver

import android.Manifest
import android.content.Context
import android.content.Intent
import android.content.SharedPreferences
import android.content.pm.PackageManager
import android.content.res.ColorStateList
import android.graphics.Color
import android.graphics.drawable.GradientDrawable
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.provider.Settings
import android.text.InputType
import android.view.Gravity
import android.view.View
import android.view.ViewGroup
import android.widget.Button
import android.widget.EditText
import android.widget.LinearLayout
import android.widget.ProgressBar
import android.widget.ScrollView
import android.widget.TextView
import android.widget.Toast
import androidx.appcompat.app.AppCompatActivity
import com.journeyapps.barcodescanner.ScanContract
import com.journeyapps.barcodescanner.ScanOptions

class MainActivity : AppCompatActivity() {
    companion object {
        private const val REQ_NOTIFICATION = 3001
        private const val REQ_STORAGE = 3002
    }

    private lateinit var prefs: SharedPreferences
    private lateinit var statusView: TextView
    private lateinit var detailView: TextView
    private lateinit var queueTitle: TextView
    private lateinit var queueContainer: LinearLayout
    private lateinit var hostInput: EditText
    private lateinit var portInput: EditText
    private lateinit var tokenInput: EditText
    private lateinit var overlayButton: Button
    private lateinit var permissionView: TextView
    private var pendingPair: PairInfo? = null
    private var scannedPcName: String = "PC"
    private var lastVersion = -1L
    private val handler = Handler(Looper.getMainLooper())

    private val scanLauncher = registerForActivityResult(ScanContract()) { result ->
        if (result?.contents != null) acceptPairingText(result.contents) else setTransient("已取消扫码")
    }

    private val refreshTicker = object : Runnable {
        override fun run() {
            refreshUi()
            handler.postDelayed(this, 250)
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        prefs = getSharedPreferences(ReceiverService.PREFS, Context.MODE_PRIVATE)
        setContentView(buildUi())
        hostInput.setText(prefs.getString("last_host", ""))
        portInput.setText(prefs.getInt("last_port", 18081).toString())
        scannedPcName = prefs.getString("last_pc_name", "") ?: ""
        refreshUi()
    }

    override fun onResume() { super.onResume(); handler.post(refreshTicker) }
    override fun onPause() { handler.removeCallbacks(refreshTicker); super.onPause() }

    private fun dp(n: Int): Int = (n * resources.displayMetrics.density).toInt()

    private fun card(color: Int, radius: Int = 18): GradientDrawable = GradientDrawable().apply {
        setColor(color)
        cornerRadius = dp(radius).toFloat()
    }

    private fun text(s: String, size: Float, color: Int = Color.rgb(23, 35, 28), bold: Boolean = false): TextView = TextView(this).apply {
        text = s
        textSize = size
        setTextColor(color)
        if (bold) setTypeface(typeface, android.graphics.Typeface.BOLD)
        setLineSpacing(0f, 1.15f)
    }

    private fun button(label: String, onClick: () -> Unit): Button = Button(this).apply {
        text = label
        isAllCaps = false
        setOnClickListener { onClick() }
    }

    private fun edit(hint: String, inputType: Int = InputType.TYPE_CLASS_TEXT): EditText = EditText(this).apply {
        this.hint = hint
        this.inputType = inputType
        setSingleLine(true)
        textSize = 15f
    }

    private fun buildUi(): View {
        val root = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(dp(18), dp(18), dp(18), dp(24))
            setBackgroundColor(Color.rgb(238, 244, 239))
        }
        root.addView(text("Vapra 接收", 30f, Color.rgb(20, 107, 70), true))
        root.addView(text("PC → 手机 · 同一局域网 · 仅接收电脑发送的文件", 14f, Color.rgb(82, 100, 90)))
        val guide = text(
            "首次使用：① 电脑运行 vapralan.exe send 并保持浮窗运行；② 点“扫码配对”扫描电脑二维码（或手输 host/port/token）；③ 允许相机、通知；Android 8 及以下还需要存储权限；④ 可选开启仅显示进度的悬浮窗。\n手机只主动连接 PC 的发送端口，不监听端口，不访问互联网。",
            13f,
        ).apply { setBackground(card(Color.WHITE)); setPadding(dp(14), dp(12), dp(14), dp(12)) }
        root.addView(guide, LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT).apply { topMargin = dp(12) })

        statusView = text("等待配对", 19f, Color.rgb(23, 35, 28), true).apply {
            setBackground(card(Color.rgb(247, 250, 248)))
            setPadding(dp(14), dp(12), dp(14), dp(4))
        }
        root.addView(statusView, LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT).apply { topMargin = dp(12) })
        detailView = text("", 13f, Color.rgb(82, 100, 90)).apply {
            setBackground(card(Color.rgb(247, 250, 248)))
            setPadding(dp(14), dp(0), dp(14), dp(10))
        }
        root.addView(detailView)

        val actionRow = LinearLayout(this).apply { orientation = LinearLayout.HORIZONTAL }
        actionRow.addView(button("扫码配对") { launchScan() }, LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f).apply { marginEnd = dp(5) })
        actionRow.addView(button("停止接收") { ReceiverService.action(this@MainActivity, ReceiverService.ACTION_STOP); setTransient("已请求停止") }, LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f).apply { marginStart = dp(5) })
        root.addView(actionRow, LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT).apply { topMargin = dp(10) })

        val manual = LinearLayout(this).apply { orientation = LinearLayout.VERTICAL; setPadding(dp(14), dp(12), dp(14), dp(12)); setBackground(card(Color.WHITE)) }
        manual.addView(text("手动输入（扫码回退）", 16f, Color.rgb(23, 35, 28), true))
        hostInput = edit("PC IPv4 地址，例如 192.168.1.20", InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_URI)
        portInput = edit("发送端口，例如 18081", InputType.TYPE_CLASS_NUMBER)
        tokenInput = edit("配对 token（二维码中自动获得）", InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_VISIBLE_PASSWORD)
        manual.addView(hostInput)
        manual.addView(portInput)
        manual.addView(tokenInput)
        manual.addView(button("连接这个电脑") { connectManual() })
        root.addView(manual, LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT).apply { topMargin = dp(10) })

        overlayButton = button("悬浮窗：关（可选，只显示进度）") { toggleOverlay() }
        root.addView(overlayButton, LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT).apply { topMargin = dp(6) })
        permissionView = text("", 12f, Color.rgb(82, 100, 90))
        root.addView(permissionView)

        queueTitle = text("接收队列", 18f, Color.rgb(23, 35, 28), true)
        root.addView(queueTitle, LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT).apply { topMargin = dp(12) })
        queueContainer = LinearLayout(this).apply { orientation = LinearLayout.VERTICAL }
        root.addView(queueContainer)
        root.addView(text("文件由电脑端流式发送；手机校验 SHA-256 一致后才在 Downloads/VapraLan 发布。失败会显示原因，可点重试。", 12f, Color.rgb(82, 100, 90)), LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT).apply { topMargin = dp(14) })

        val scroll = ScrollView(this).apply { setBackgroundColor(Color.rgb(238, 244, 239)); addView(root) }
        return scroll
    }

    private fun setTransient(s: String) { detailView.text = s }

    private fun launchScan() {
        val options = ScanOptions().apply {
            setDesiredBarcodeFormats(ScanOptions.QR_CODE)
            setPrompt("对准电脑发送窗口的二维码")
            setBeepEnabled(false)
            setOrientationLocked(false)
        }
        scanLauncher.launch(options)
    }

    private fun acceptPairingText(raw: String) {
        try {
            val pair = Pairing.parse(raw)
            hostInput.setText(pair.host)
            portInput.setText(pair.port.toString())
            tokenInput.setText(pair.token)
            scannedPcName = pair.pcName.ifBlank { "PC" }
            connect(pair)
        } catch (e: Exception) {
            Toast.makeText(this, e.message ?: "二维码无效", Toast.LENGTH_LONG).show()
            setTransient("二维码无效：${e.message ?: "请重新扫码或手动输入"}")
        }
    }

    private fun connectManual() {
        val host = hostInput.text.trim().toString()
        val port = portInput.text.trim().toString().toIntOrNull() ?: 0
        val token = tokenInput.text.trim().toString()
        if (!Pairing.isPrivateIPv4(host)) { Toast.makeText(this, "host 必须是 PC 的 RFC1918 IPv4 地址", Toast.LENGTH_LONG).show(); return }
        if (port !in 1..65535) { Toast.makeText(this, "端口无效", Toast.LENGTH_LONG).show(); return }
        if (token.isEmpty()) { Toast.makeText(this, "请先扫码或输入 token", Toast.LENGTH_LONG).show(); return }
        connect(PairInfo(host, port, token, scannedPcName.ifBlank { "PC" }))
    }

    private fun hasStoragePermission(): Boolean {
        if (Build.VERSION.SDK_INT > 28) return true
        return checkSelfPermission(Manifest.permission.WRITE_EXTERNAL_STORAGE) == PackageManager.PERMISSION_GRANTED &&
            checkSelfPermission(Manifest.permission.READ_EXTERNAL_STORAGE) == PackageManager.PERMISSION_GRANTED
    }

    private fun connect(pair: PairInfo) {
        if (!hasStoragePermission()) {
            pendingPair = pair
            requestPermissions(arrayOf(Manifest.permission.READ_EXTERNAL_STORAGE, Manifest.permission.WRITE_EXTERNAL_STORAGE), REQ_STORAGE)
            return
        }
        startPairing(pair)
    }

    private fun startPairing(pair: PairInfo) {
        if (Build.VERSION.SDK_INT >= 33 && checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) {
            requestPermissions(arrayOf(Manifest.permission.POST_NOTIFICATIONS), REQ_NOTIFICATION)
        }
        prefs.edit().putString("last_host", pair.host).putInt("last_port", pair.port).putString("last_pc_name", pair.pcName).apply()
        ReceiverService.start(this, pair)
        setTransient("正在连接 ${pair.host}:${pair.port}…")
    }

    override fun onRequestPermissionsResult(requestCode: Int, permissions: Array<out String>, grantResults: IntArray) {
        super.onRequestPermissionsResult(requestCode, permissions, grantResults)
        if (requestCode == REQ_STORAGE) {
            val p = pendingPair
            pendingPair = null
            if (p != null) {
                if (hasStoragePermission()) startPairing(p)
                else {
                    Toast.makeText(this, "Android 8 及以下需要存储权限才能保存到 Download", Toast.LENGTH_LONG).show()
                    setTransient("未授予存储权限，无法保存文件。")
                }
            }
        }
    }

    private fun toggleOverlay() {
        val wanted = !prefs.getBoolean(ReceiverService.KEY_OVERLAY_WANTED, false)
        prefs.edit().putBoolean(ReceiverService.KEY_OVERLAY_WANTED, wanted).apply()
        if (wanted && Build.VERSION.SDK_INT >= 23 && !Settings.canDrawOverlays(this)) {
            Toast.makeText(this, "请允许“显示在其他应用上层”；返回后悬浮窗才会显示", Toast.LENGTH_LONG).show()
            try { startActivity(Intent(Settings.ACTION_MANAGE_OVERLAY_PERMISSION, Uri.parse("package:$packageName"))) } catch (_: Exception) {}
        }
        refreshUi()
    }

    private fun statusLabel(c: ConnectionState): String = when (c) {
        ConnectionState.IDLE -> "等待配对"
        ConnectionState.CONNECTING -> "正在连接"
        ConnectionState.CONNECTED -> "已连接"
        ConnectionState.RECONNECTING -> "正在重连"
        ConnectionState.AUTH_FAILED -> "需要重新扫码"
        ConnectionState.STOPPED -> "已停止"
        ConnectionState.UNAVAILABLE -> "不可用"
    }

    private fun refreshUi() {
        val snap = ReceiverState.snapshot()
        statusView.text = statusLabel(snap.connection) + (if (snap.pcName.isNotBlank()) " · ${snap.pcName}" else "")
        detailView.text = snap.detail.ifBlank { "等待扫码或上面的手动输入" }
        val notification = if (Build.VERSION.SDK_INT >= 33) {
            if (checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) == PackageManager.PERMISSION_GRANTED) "通知已允许" else "通知未允许（Android 13+ 会在连接时请求）"
        } else "通知状态正常"
        val storage = if (Build.VERSION.SDK_INT <= 28) {
            if (hasStoragePermission()) "存储权限已允许" else "Android 8 及以下需存储权限"
        } else "Downloads 通过 MediaStore 保存，无需存储权限"
        val overlay = if (Settings.canDrawOverlays(this)) "悬浮窗权限已允许" else "悬浮窗权限未允许（不影响接收）"
        permissionView.text = "$notification · $storage · $overlay\n摄像头权限由扫码界面首次使用时请求。"
        val wanted = prefs.getBoolean(ReceiverService.KEY_OVERLAY_WANTED, false)
        overlayButton.text = if (wanted) "悬浮窗：开（可选，只显示进度）" else "悬浮窗：关（可选，只显示进度）"
        val live = snap.items.any { it.status == ReceiveStatus.RECEIVING || it.status == ReceiveStatus.VERIFYING }
        if (snap.version != lastVersion || live) {
            lastVersion = snap.version
            rebuildQueue(snap)
        }
    }

    private fun rebuildQueue(snap: ReceiverUiSnapshot) {
        queueContainer.removeAllViews()
        queueTitle.text = "接收队列 · ${snap.items.size} 个"
        if (snap.items.isEmpty()) {
            queueContainer.addView(text("还没有接收记录。等待电脑端把文件加入发送队列。", 14f, Color.rgb(82, 100, 90)).apply { setPadding(dp(4), dp(12), dp(4), dp(12)) })
            return
        }
        for (item in snap.items) {
            val cardView = LinearLayout(this).apply { orientation = LinearLayout.VERTICAL; setPadding(dp(12), dp(10), dp(12), dp(10)); setBackground(card(Color.WHITE, 14)) }
            cardView.addView(text(item.name, 16f, Color.rgb(23, 35, 28), true))
            val status = when (item.status) {
                ReceiveStatus.RECEIVING -> "接收中 ${percent(item.sent, item.size)}% · ${human(item.sent)} / ${human(item.size)}"
                ReceiveStatus.VERIFYING -> "已收完，校验 SHA-256 并保存到 Downloads/VapraLan…"
                ReceiveStatus.DONE -> "已保存：${item.savedName}\n${item.savedPath}\nSHA-256：${item.sha256}"
                ReceiveStatus.FAILED -> "失败：${item.errorCode} · ${item.errorMessage}"
                ReceiveStatus.CANCELED -> "已取消"
                ReceiveStatus.WAITING -> "连接中断，等待自动重连后由电脑重发当前文件"
            }
            val statusColor = when (item.status) { ReceiveStatus.DONE -> Color.rgb(20,107,70); ReceiveStatus.FAILED -> Color.rgb(165,42,42); ReceiveStatus.CANCELED -> Color.rgb(82,100,90); else -> Color.rgb(52,72,60) }
            cardView.addView(text(status, 13f, statusColor))
            val metrics = TransferText.line(item, System.nanoTime())
            if (metrics.isNotEmpty()) cardView.addView(text(metrics, 12f, Color.rgb(52, 72, 60)))
            if (item.status == ReceiveStatus.RECEIVING || item.status == ReceiveStatus.VERIFYING) {
                val progress = ProgressBar(this, null, android.R.attr.progressBarStyleHorizontal).apply {
                    max = 1000
                    this.progress = if (item.size > 0) ((item.sent * 1000) / item.size).toInt() else 0
                    progressTintList = ColorStateList.valueOf(Color.rgb(20, 107, 70))
                }
                cardView.addView(progress, LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT, dp(10)).apply { topMargin = dp(6) })
            }
            val row = LinearLayout(this).apply { orientation = LinearLayout.HORIZONTAL; gravity = Gravity.END }
            if (item.status == ReceiveStatus.RECEIVING) {
                row.addView(button("取消") { ReceiverService.action(this@MainActivity, ReceiverService.ACTION_CANCEL, item.id) })
            }
            if (item.status == ReceiveStatus.FAILED) {
                row.addView(button("重试") {
                    ReceiverService.action(this@MainActivity, ReceiverService.ACTION_RETRY, item.id)
                    setTransient("已请求电脑重发；等待连接…")
                })
            }
            if (row.childCount > 0) cardView.addView(row)
            queueContainer.addView(cardView, LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT).apply { topMargin = dp(8) })
        }
    }

    private fun percent(sent: Long, size: Long): Int = if (size <= 0) 0 else ((sent * 100) / size).toInt().coerceIn(0, 100)

    private fun human(n: Long): String = when {
        n < 1024 -> "$n B"
        n < 1L shl 20 -> "${n / 1024} KiB"
        n < 1L shl 30 -> "${n / (1L shl 20)} MiB"
        else -> String.format("%.2f GiB", n.toDouble() / (1L shl 30))
    }
}