# Vapra Receiver（Android 接收端）

原生 Kotlin/Android APP：PC 上运行 `vapralan.exe send` 后，手机扫码或手动输入 host/port/token，主动连接电脑的局域网发送端口（默认 18081），把文件流式接收并保存到公共 `Downloads/VapraLan`。不做远程、P2P、账号或云端；不监听手机端口。

- 包名：`com.vapralan.receiver`；minSdk **26**；compile/target SDK **35**；versionCode 1，versionName 0.1.0。
- 已构建 debug APK：`../dist/VapraReceiver-debug.apk`（3,600,932 字节，SHA-256 `1e4e256bda5b051e13785dc85a9dba9ecf98c90272807568ecbeb26d2718c061`；本轮含实时速率/耗时/阶段、可操作错误和 ACCESS_NETWORK_STATE 权限更新）。debug 签名，不是发布签名。
- 工程、manifest、Gradle wrapper（8.9）已包含，无 Flutter/React Native/Node/WebView；没有 `local.properties` 或机器专用绝对路径。

## 构建要求与命令

需要 JDK 17/21 和 Android SDK platform 35。实际构建使用 JDK 21、Android SDK 临时目录（见 `docs/send-report.md` 的 URL/版本/校验）。不要修改系统/用户环境变量，在当前 shell 进程设置即可：

```powershell
$env:JAVA_HOME = 'C:\path\to\jdk-21'
$env:ANDROID_HOME = 'C:\path\to\android-sdk'
$env:Path = "$env:JAVA_HOME\bin;$env:Path"
# 在 android/ 目录：
.\gradlew.bat :app:testDebugUnitTest :app:assembleDebug --no-daemon --console=plain
Copy-Item .\app\build\outputs\apk\debug\app-debug.apk ..\dist\VapraReceiver-debug.apk
```

离线/受限时可以显式使用已解压的 Gradle 8.9（本次实际使用该 distribution 执行相同 task；wrapper 的 distribution URL 和 SHA-256 也已固定）：

```text
gradle.bat :app:testDebugUnitTest :app:assembleDebug --no-daemon --console=plain
```

SDK 包：`platform-tools`、`platforms/android-35`、`build-tools/35.0.0`（AGP 8.7.3 还会装 `build-tools/34.0.0`）。用 Android CLI / sdkmanager 安装并接受所需许可。实际本次版本/下载地址/校验：`docs/send-report.md`。

依赖：AppCompat 1.7.0、ZXing embedded 4.3.0 + ZXing core 3.5.3；JVM 单测用 JUnit 4.13.2 和 org.json（测试作用域）。

## 使用

1. Windows 运行 `vapralan.exe send`，保持浮窗/托盘进程运行（关闭浮窗默认只是到托盘，不是退出）。
2. 安装 `dist\VapraReceiver-debug.apk` 并打开。
3. 点“扫码配对”扫发送浮窗二维码；也可填写 host（仅 RFC1918 IPv4）、发送端口、token 后点“连接这个电脑”。
4. 允许相机；Android 13+ 允许通知，Android 8–9 允许存储；可选允许“显示在其他应用上层”开启只读进度悬浮窗。
5. 在电脑浮窗拖文件或点“选择文件”，按队列发送；手机显示每文件进度，可取消，失败可重试。完成后显示实际保存名、路径与 SHA-256。

## 实现要点

- `ReceiverService` 是 `dataSync` 前台服务（manifest 的 `foregroundServiceType` 和 `FOREGROUND_SERVICE_DATA_SYNC` 明确声明），有通知渠道/进度通知、`POST_NOTIFICATIONS` 请求与停止动作。服务只主动连接经过校验的 RFC1918 IPv4 PC，不监听端口。
- 连接是 PC 发送协议 v1：长度前缀帧、4 MiB 分片、hello token/v1、heartbeat、文件 SHA-256 校验、file_ack。断线按 1→5 秒退避自动重连；当前临时文件清理，PC 重发当前件。TOKEN_INVALID 显示需要重新扫码。
- 进度行显示实时 MB/s、总耗时和阶段（接收/校验 SHA-256/发布/完成/失败）；速率和耗时用 System.nanoTime，完成/取消后冻结。失败消息包含目标 host:port、当前网络类型（Wi‑Fi/以太网/VPN/移动网络/无活动网络）和下一步操作。ACCESS_NETWORK_STATE 只是普通权限，用于显示网络类型；不读取 SSID/位置。
- 接收临时文件在应用 cache；完整校验后才发布。Android 10+：MediaStore Downloads（`RELATIVE_PATH=Download/VapraLan/`、`IS_PENDING=1`→复制→`IS_PENDING=0`，异常删除条目）。API 26–28：公共 Downloads/VapraLan 目录的临时文件 + rename，请求 READ/WRITE_EXTERNAL_STORAGE（manifest `maxSdkVersion=28`）。
- 重名不覆盖：以目标目录/MediaStore 的当前 display name 为集合，生成 `name(1).ext` 等；实际保存名/路径回传 PC。Android 10+ 的 `savedPath` 是公共逻辑路径（`.../Download/VapraLan/name`），不是可用于普通 File API 的 sandbox 路径。
- 文件名清洗 `Pairing.sanitizeFileName` 与 PC `filename.Sanitize` 同规则；不检查 MIME、不解析、不执行、不转码。
- `SYSTEM_ALERT_WINDOW` 可选：悬浮窗只是 TextView 显示连接/进度，不是拖拽目标；未授权不影响接收。
- Android 10+ 不需要存储权限；Android 13+ 通知权限在连接时通过系统对话框请求；悬浮窗权限通过 `Settings.ACTION_MANAGE_OVERLAY_PERMISSION`。
- Android 15/16 对前台服务的后台限制/电池优化没有真机验证；厂商省电策略可能要求用户手动允许后台运行。

## 测试与未验证

- `:app:testDebugUnitTest`：`ProtocolTest` 7 项 + `TransferMetricsTest` 3 项全部通过（后者验证实时速率/总耗时/阶段、完成冻结、失败里 host:port/网络类型/下一步）。
- 可显式运行的 JVM 接收基准：`gradlew :app:receiveBenchmark -PbenchOut=..\docs\perf-after-android.json -PbenchPhase=after`。它测真实 Wire.FrameReader + BufferedOutputStream + SHA-256 临时写，以及另行发布复制；**不是 Android MediaStore/真实闪存/真机**。前后表见 [docs/performance-report.md](../docs/performance-report.md)。
- `:app:assembleDebug`：成功，aapt2 检查 package/minSdk/permissions/foregroundServiceType。
- **未验证**：真机安装 APK、扫码、相机、通知/悬浮窗权限、同 Wi-Fi 接收、锁屏/切后台/Doze 保活、真实 1 GiB、厂商后台策略。Go 模拟手机和 JVM 单测不能代替真机。
- 真机未验证前，不能把 APK 已构建/单测通过当作 Android 实机功能验收通过。

更完整说明见仓库根目录 `README.md` 和 `docs/send-report.md`。