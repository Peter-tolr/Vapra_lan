# PC → 手机 APP 局域网发送实施报告

> **历史阶段说明（2026-12-23）：** 本文记录仅 `send` 的上一轮结果，exe/APK 哈希和测试数量已被后续“一键 start + 性能优化”轮替代。当前入口、防火墙规则名、构建哈希与前后基准见 [performance-report.md](performance-report.md)；当前真机未验证项和验收数见 [acceptance-results.md](acceptance-results.md)。本文中的 `Vapra LAN TCP` 发送规则名和“独立子命令”描述为上一阶段历史，不再作为现行操作说明。

日期：2026-12-23（Asia/Shanghai）  
最终 Windows 二进制：`dist/vapralan.exe`，SHA-256 `edb47c2737a0fb7795164a58f8157e219228fbc2713a1bfffcd1d8ab68d2c14b`  
最终 Android debug APK：`dist/VapraReceiver-debug.apk`，SHA-256 `528f8652942968657911427cbe0edf98dc8f6d3b656e046ec1c5ef8ebe61894a`（3,596,132 字节）

## 范围、产品形态与根因

本轮只做**同一局域网、PC → Android 手机 APP**。不做远程 PC → 手机、P2P/STUN/ICE/WebRTC、账号、云端或数据库。

跨设备拖拽没有通用 API，Windows 文件不能直接拖到 Android 悬浮窗。因此实现为：PC 浮窗只接受从 Windows 资源管理器拖到 PC 窗口的文件；它通过局域网把文件发给已配对手机 APP，手机作为接收端**主动连接** PC 发送端口，不监听端口，从而避开手机入站防火墙/后台限制。Android 的通知和可选悬浮窗只显示连接/接收进度，不是拖拽目标。

原默认 `vapralan.exe` 的上传、目录切换与远程中继行为保持不变；发送是单独子命令 `vapralan.exe send`，使用独立 `-send-port`（默认 18081），不替换 HTTP 上传端口 18080。

## 已实现

### PC 发送服务与协议

- `vapralan.exe send` 默认打开纯 Go Win32 浮窗；支持 `-send-port`、`-lan-ip`、`-max-file-bytes`、`-allow-firewall`、`-no-window`、`-send-file`（可重复）及位置文件参数。`-no-window` 只用于自动验收/排障。
- 仅 `tcp4` 监听 0.0.0.0:发送端口；accept 后在任何协议解析前按 `netguard` 检查来源，只接受 RFC1918/回环，拒绝公网、`100.64/10`、链路本地和 IPv6。不是 HTTP 上传/远程中继路径。
- 每次启动生成 256 bit 随机 token、不持久化；二维码 URI 固定 `vapralan://pair?v=1&host=<RFC1918 IP>&port=<port>&token=<token>&name=<PC 名>`，字段 URL 编码。stdout 的 `SEND_PAIR_URI/SEND_HOST/SEND_PORT` 是配对数据，stderr 不输出 token。
- TCP 长度前缀帧协议 v1：4 字节大端长度（帧上限 4 MiB + 64 KiB），kind=1 JSON 控制帧（≤64 KiB），kind=2 分片（JSON 元数据 + 原始字节）。严格校验帧长、字段、版本、序号、分片长度、文件大小；手机先发 hello/v1/token/device，PC 返回 hello_ok 或 error。
- 串行文件队列完整帧：file_begin → 4 MiB chunk → file_end(SHA-256) → 手机 file_ack(savedName,savedPath,size,sha256)。PC 端流式读源文件并增量 SHA-256，手机端写自己的临时文件并增量 SHA-256；两边 SHA-256 一致才发布，错误摘要删除临时文件并返回 `CHECKSUM_MISMATCH`。
- 明确实现 cancel/cancel_ack、error、retry、heartbeat/heartbeat_ack。一个手机连接；空/错 token → `TOKEN_INVALID`，已有手机 → `PHONE_BUSY`。断开后释放当前手机；PC 当前 attempt 转 Waiting，同 token 重连后从文件开头重发当前件，单项失败不阻塞后面的队列。取消/重试同时有 PC 与手机发起的两条路径。
- PC 发送与手机端文件名安全规则一致：控制/双向格式符去掉；拒绝 `/\`、..、盘符、Windows 保留设备名、过长等；Unicode 保留；手机重名绝不覆盖，按 `name(1).ext` 实际命名并在 ack 里返回实际名/路径。
- `dist/allow-send-firewall.cmd` 与 `send -allow-firewall` 复用当前 `windiag.AddAllowRule`，仅为发送端口添加 `Vapra LAN TCP <port>` private/domain 入站规则；需要管理员，当前会话没有实际提权执行。

### PC 原生浮窗/通知区域

- `internal/sendui` 直接使用 Win32 API/GDI（`golang.org/x/sys/windows` + syscall，无 CGO，无 Electron/Node/WebView）：创建自绘窗口，绘制二维码矩阵、PC 名/host/port/token 手动输入说明、连接状态、发送队列、每文件进度和取消/重试；鼠标滚轮可看更多队列。
- 支持 `DragAcceptFiles` + `WM_DROPFILES` 多文件入口，另有原生 `GetOpenFileNameW` 多选对话框回退（本次自动发送了点击消息并确认“选择要发送的文件（可多选）”对话框出现）；`选择文件` 按钮和预装队列都能显示/使用同一发送服务。
- `Shell_NotifyIconW` 添加通知区域图标；窗口 `WM_CLOSE` 或最小化默认隐藏、发送服务继续运行；右键托盘菜单有“显示发送窗口”和明确的“退出 Vapra 发送”。实际 Windows 资源管理器鼠标拖拽没有在本轮自动验证（未把合成消息尝试算作成功）。
- 本机窗口/队列呈现和选择文件对话框做了桌面截图/窗口消息冒烟；这些不是正式自动门禁，也不冒充真机。

### Android 接收 APP（`android/`）

- 原生 Kotlin + 原生 Views，minSdk 26，compile/target 35，applicationId `com.vapralan.receiver`，versionCode 1/versionName 0.1.0；依赖仅 AppCompat、ZXing embedded/core（用于扫码），无 Flutter/React Native/Node/WebView。
- `MainActivity`：首次引导、扫码（ZXing embedded ScanContract）、手动输入 host/port/token 回退、连接/停止、权限状态与请求、可选悬浮窗按钮、连接状态与队列、每文件进度/取消/重试/实际保存名、路径和 SHA-256 展示。Activity 250ms 读取线程安全快照。
- `ReceiverService` 是 dataSync 前台服务：manifest 声明 `android:foregroundServiceType="dataSync"`、`FOREGROUND_SERVICE_DATA_SYNC`，startForeground 使用 dataSync 类型，创建通知渠道并请求 Android 13+ POST_NOTIFICATIONS；Android 8–9 请求 READ/WRITE_EXTERNAL_STORAGE（maxSdk 28）。
- 只主动 dial 经过严格 RFC1918 IPv4 校验的 PC host，只有 `INTERNET` 权限，不监听、不做 DNS/外部访问；重连每个连接重新 hello，TOKEN_INVALID 停止并提示重新扫码。5 秒心跳、90 秒读超时；断线自动重连，PC 侧重发当前件。
- 手机收到 file_begin 后在私有 cache 写临时文件；流式增量 SHA-256 并校验每片序号/长度。摘要一致才发布：Android 10+ 用 MediaStore Downloads `IS_PENDING` 插入 → 流式复制 → 清除 pending；API 26–28 在公开 Downloads/VapraLan 下 temp 文件 + rename，失败删除临时/MediaStore 条目。重名按当前目标目录/MediaStore display name 生成 `name(1).ext`，返回实际名和保存路径。
- 保存路径：API 26–28 是实际公开文件绝对路径；Android 10+ 是 `Download/VapraLan/<name>` 的逻辑公共绝对路径（通过 MediaStore 保存，不是普通 File API 直接路径）。
- 可选 `SYSTEM_ALERT_WINDOW` 悬浮窗（`TYPE_APPLICATION_OVERLAY`）只显示当前连接/进度，不接收文件、不做拖拽；未授权不影响基本接收。权限入口：设置 `ACTION_MANAGE_OVERLAY_PERMISSION`。

### 兼容性

- 未修改上传协议、目录绑定或远程中继；全部原 22 PASS 自动验收继续通过。新增 2 个真实 exe send 项后，最终自动验收为 **24 PASS / 0 FAIL / 0 SKIP / 9 UNVERIFIED**。
- 原浏览器 6 项、Go 上传/中继测试、testfaults、race 等门禁继续覆盖。

## 启动方式

```text
dist\vapralan.exe send
dist\vapralan.exe send -send-port 18081 -allow-firewall -send-file "D:\报告.pdf"
dist\vapralan.exe send -no-window     # 自动验收/排障，无浮窗
```

默认浮窗：拖文件/点“选择文件”；手机装 `dist\VapraReceiver-debug.apk`，打开后扫浮窗二维码或填 host/port/token 后点连接。关闭/最小化窗口仍在托盘服务；右键托盘图标选择“退出 Vapra 发送”。发送端口 18081 与上传 18080 分开。管理员可用 `vapralan.exe send -allow-firewall` 或 `dist\allow-send-firewall.cmd` 为发送端口加 private/domain 规则。

Android 重建（在 `android/`）：设置临时 JDK/SDK 的 `JAVA_HOME`/`ANDROID_HOME`，运行 `gradlew.bat :app:testDebugUnitTest :app:assembleDebug`。本次构建用解压的 Gradle 8.9 执行相同任务（wrapper 已提供、distribution SHA-256 固定在 properties 中）。

## 工具链、校验与构建结果

下载位置：仓库外 `%TEMP%\VapraAndroidToolchain`；所有命令只在其进程内设置 JAVA_HOME/ANDROID_HOME/PATH，没有修改系统/用户环境变量。本次修复编译后 Gradle 输出 `BUILD SUCCESSFUL`；JVM 单测 7 项、0 失败；debug APK 生成并复制到 dist。

| 工具/包 | 版本、URL 与校验 |
| --- | --- |
| Temurin JDK | 21.0.13.1+2；`https://github.com/adoptium/temurin21-binaries/releases/download/jdk-21.0.13.1%2B2/OpenJDK21U-jdk_x64_windows_hotspot_21.0.13.1_2.zip`；205,447,663 字节；SHA-256 `bbebea1469996b276683c9299c227b294f85c847039c82633218186a4ad4fbf2`（GitHub asset digest 与实测一致） |
| Android cmdline-tools | latest build 17093898；`https://dl.google.com/android/repository/commandlinetools-win-17093898_latest.zip`；148,405,829 字节；实测 SHA-256 `38b020bc7228564ced7ca5657410569f2528e1a64d4987d9a3eb5ca19c2fdf4a`；Google repository-2-3.xml 的 SHA-1 `967ec3b35648fec8bb5720e2745b04073767a1ce` 与实测一致 |
| Gradle | 8.9；`https://services.gradle.org/distributions/gradle-8.9-bin.zip`；136,114,148 字节；SHA-256 `d725d707bfabd4dfdc958c624003b3c80accc03f7037b5122c4b1d0ef15cecab`（官方 `.sha256` 与实测一致，并写入 wrapper properties） |
| platform-tools | 37.0.3；Google SDK 包 `platform-tools`；URL `https://dl.google.com/android/repository/platform-tools_r37.0.3-win.zip`；官方仓库 SHA-1 `7fea85bc18d0480bc81d3603952d666f49496e5a`；source.properties Pkg.Revision=37.0.3 |
| Android platform | platforms/android-35，revision 2；URL `https://dl.google.com/android/repository/platform-35_r02.zip`；官方仓库 SHA-1 `0bb560a90a7a2cbd0dd8348224d518b638fe7949` |
| build-tools | 35.0.0；URL `https://dl.google.com/android/repository/build-tools_r35_windows.zip`；官方仓库 SHA-1 `af059bb67cf7786f45ee0db85e2d24985df1b4b6` |
| build-tools（AGP 自动安装） | 34.0.0；URL `https://dl.google.com/android/repository/build-tools_r34-windows.zip`；官方仓库 SHA-1 `62cfde1b6fcc3ad12a4d2ba1b537e752768bfd47` |
| Gradle 插件 | Android Gradle Plugin 8.7.3；Kotlin Android 2.0.21；由 Gradle 从 Google/Maven Central 解析；JDK 21 编译，JVM target 17 |

APK 元数据（`aapt2 dump badging/xmltree`）：package `com.vapralan.receiver`，versionCode 1，versionName 0.1.0，minSdk 26，targetSdk 35，compileSdk 35；权限含 INTERNET、CAMERA、POST_NOTIFICATIONS、FOREGROUND_SERVICE、FOREGROUND_SERVICE_DATA_SYNC、SYSTEM_ALERT_WINDOW、READ/WRITE_EXTERNAL_STORAGE（maxSdk 28）；ReceiverService foregroundServiceType=0x1 (dataSync)。

APK 是 debug APK，未做 release 签名，也不代表已经安装/授权在真机。

## 测试结果

| 测试 | 结果 |
| --- | --- |
| `CGO_ENABLED=0 go test ./...` | PASS；新增 sendproto/sendpc 测试（见下）与全部既有上传/服务器/中继测试。 |
| sendpc 9 项集成测试 | PASS：错误/空 token；单手机 BUSY + 断开重连；多分片/零字节/Unicode/同名 `name(1).ext`；非法名/缺失文件可见失败；PC 取消不阻塞下一项；手机取消；当前文件断线重发；失败不阻塞队列且 PC/手机两侧 Retry 均成功；公网/100.64/链路本地/IPv6 来源在协议前拒绝。 |
| sendproto 2 项 | PASS：JSON/chunk 帧往返、最大帧/截断/零帧/超大 chunk 检查。 |
| 旧回归 Go | PASS：上传根绑定/目录切换、remote 中继、LAN HTTP/浏览器服务逻辑均未回归。 |
| `CGO_ENABLED=0 go test -tags=browser ./...` | PASS（6 项，旧上传/远程 UI 回归）。 |
| `CGO_ENABLED=0 go test -tags=testfaults ./...` | PASS（磁盘故障注入仍 507/无成品）。 |
| `go vet ./...` / `gofmt -l .` | PASS/无输出。 |
| `go test -race ./...` | PASS（使用临时 MinGW，仅此命令 CGO=1）。 |
| `go mod verify` | PASS。 |
| Android JVM `:app:testDebugUnitTest` | PASS：ProtocolTest 7 项，0 failures/errors/skips。 |
| Android `:app:assembleDebug` | PASS，生成 3,596,132 字节 APK；`aapt2` 校验包名/minSdk/权限/dataSync service。 |
| 真实 exe 自动验收 | **24 PASS / 0 FAIL / 0 SKIP / 9 UNVERIFIED**（原 22 项全保留；新 2 项）。 |
| 真实 exe `send_real_phone_sim_queue` | PASS：发送模式不加密本地回环模拟；空/错 token 拒绝，第二台手机 PHONE_BUSY，模拟手机收到 4 个文件（含 4 MiB+137、同名重名、零字节），字节/名字一致；stderr 不含 token。 |
| 真实 exe `send_1gib_memory_phone_sim` | PASS：1,073,741,824 字节；1 GiB 传输阶段 5,859 ms；源/回执/落盘 SHA-256 都是 `8864c2713ee452204a227a67a038e1177e93f4887947e08130ddf58458082914`；PC 峰值工作集 29 MiB，Go 模拟手机进程峰值 47 MiB（<128 MiB）。 |
| PC 浮窗人工/窗口消息冒烟 | 可见原生窗口、二维码/配对信息、队列行（等待连接）、失败重试、原生多选文件对话框出现；关闭到托盘逻辑存在。实际 Explorer 拖拽、托盘右键菜单点击未自动验证（标 UNVERIFIED），没有算正式 PASS。 |
| 真机 Android 安装/扫码/通知/悬浮窗/后台保活/真实 1 GiB | **UNVERIFIED**：没有可用设备/模拟器；Go 模拟手机与 JVM 单测不能代替。 |
| 管理员实际写入发送端口防火墙规则 | **未执行**：当前会话非管理员；命令参数复用已有 `AddAllowRule`，脚本/助手已提供。 |

本轮自动验收和报告仍做 token 脱敏检查；`docs/acceptance-results.json/.md` 与当前 exe 的 SHA-256 一致。

## BLOCKED / 已知限制

- 本轮所选范围没有 BLOCKED 构建项：Windows exe 和 Android debug APK 都已构建。远程 PC → 手机、P2P/STUN/ICE/WebRTC 按本轮要求不做，不是假称已完成。
- 真机 Android 安装/运行/权限/通知与悬浮窗/后台保活/1 GiB 未验证；实际 Windows Explorer 鼠标拖拽与真实托盘右键菜单点击未验证；Windows 管理员防火墙写入未执行。
- 发送仅 IPv4 RFC1918/回环明文 TCP，不加密传输；不要映射到公网。只允许一个手机连接。断线重连从当前文件开头重发，不做字节级断点续传；手机发布成功后若 ack 丢失，内存内 completed ack 缓存可避免重复发布，但进程被杀后不保证。
- Android 10+ MediaStore 的 savedPath 是逻辑公共路径；不能当作普通 File 直接访问路径。Android 15 对 dataSync 前台服务的系统限时/后台策略未真机验证。
- `-no-window` 只用于自动化，不是默认产品形态；默认 `send` 使用纯 Go Win32 浮窗。
- 原真机上传/远程中继的未验证项仍保留在自动验收报告的 9 条 UNVERIFIED 中。

相关文档：`README.md`、`AGENTS.md`、`docs/architecture.md`、`android/README.md`、`docs/acceptance.md`、`docs/acceptance-results.md`/`.json`。