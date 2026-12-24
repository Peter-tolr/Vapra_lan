# Vapra LAN

自用的局域网文件传输工具：电脑运行一个纯 Go 可执行文件，保留原有“手机 → 电脑”网页上传和**可选的远程加密中继模式**，并新增**局域网 PC → 手机 APP 发送**（`vapralan.exe send` + 原生 Android Vapra Receiver + `ios/` 原生 Swift Vapra Receiver）。没有账号、云端存储、数据库；不做远程 PC → 手机或 P2P。


## 一键启动：上传 + 发送（推荐）

双击 [dist/VapraStart.cmd](dist/VapraStart.cmd)，或在终端运行 `vapralan.exe start`。它在**同一进程**中同时启动 HTTP 上传（默认 tcp4 18080，`-port` 可改）和 TCP 发送（默认 tcp4 18081，`-send-port` 可改），**默认只显示一个原生 Windows 浮窗，不自动打开本地页、不拉起 Edge**。需要自动打开仅回环的本地管理页时显式使用 `vapralan.exe start -open-page`；旧脚本的 `-no-open` 继续被接受（仍是“不打开”）。任一端口被占用会明确失败并提示用哪个参数修改，**不会只启动一半**。

- **先看标签再扫**：浮窗和本地页都有两个独立的中文标签二维码。**「手机 → 电脑（浏览器扫码上传）」** 的码只能由手机浏览器扫；**「电脑 → 手机（在 Vapra Receiver APP 里扫码）」** 的码只能在 Android 或 iOS 的 Vapra Receiver APP 内扫。每个码下都有对应的 URL 或 host/port/token 文本；码采用整数像素模块、四模块静区和高 DPI 布局，默认二维码区 300 逻辑像素，可点“放大二维码”或“复制链接／复制配对文本”。不要混扫。
- **两个独立 token**：上传与发送分别在启动时生成 256 bit 随机 token，互不复用，交叉使用会被拒绝，重启均失效。只有一个手机能连接发送服务。token 可出现在 stdout 的带凭据 URL、浮窗和回环本地页；绝不写入日志、stderr、错误或验收/基准报告。
- 启动机器行保持 **`MODE=lan`**，并新增 **`ROLES=upload,send`**、**`AUTO_OPEN_PAGE=false|true`**。仍有 `UPLOAD_URL=...`、`LOCAL_URL=...`、`UPLOAD_DIR=...`、`SEND_PAIR_URI=...`、`SEND_PORT=...`；没有 `MODE=all`。`AUTO_OPEN_PAGE` 只说明是否显式选择自动打开页面。
- 正常使用不要加 `-no-window`（它只用于自动验收/排障）。`start` 默认不打开本地页，只有 `-open-page` 才显式自动打开；`-open-page` 与旧 `-no-open` 同时使用会报参数冲突。整合模式只做局域网，本地页不提供切到 remote 的入口，服务端也会以 409 `MODE_LOCKED` 拒绝。保存目录切换仍可用且只影响新上传。默认上传入口的 `-no-open` 以及默认 `send` 行为保持原样。
- 本地页轮询仅回环+token 的状态（发送/上传就绪、当前手机、目录），状态响应无 token。浮窗/本地页保留发送队列、进度、取消/重试、连接状态、最小化到托盘和明确退出。

[VapraStart.cmd](dist/VapraStart.cmd) 用独立进程启动，**默认不加 `-allow-firewall`**；关闭原 cmd 窗口不会终止服务。启动失败会回滚全部监听并显示原生错误提示。需要管理员放行时显式用 `vapralan.exe start -allow-firewall`（同时为两个实际端口加 private/domain 规则），或运行相应防火墙脚本。若当前网络配置文件是 Public，这些 private/domain 入站规则不生效，手机无法上传；请到 Windows“设置 > 网络和 Internet > 当前 Wi-Fi 属性”中把网络类型改为“专用”。程序不会自动添加 Public 规则。

### 浮窗界面与性能（本轮重构）

- 顶部状态条显示上传/发送就绪、仅局域网、当前手机和上传目录摘要；上传区与发送区用独立卡片和绿色标题条分组，两个固定中文标签保持完整可读。
- 队列独立显示文件名、大小、进度条、状态颜色与状态文字；失败/取消可“重试”，成功显示“SHA-256 校验通过 · 已保存：<绝对路径>”并可“复制路径”，可滚轮滚动和“收起/展开”。
- 底部固定操作栏：**选择文件**、**选择文件夹**、**打开管理页**（用系统浏览器打开仅回环 `LOCAL_URL`）、**最小化到托盘**、**退出**。关闭或最小化只隐藏到托盘，托盘左键双击切换显示/隐藏，右键含显示、打开管理页和明确退出。
- 窗口可调整大小，宽度不足时两个二维码卡片改为上下堆叠并从卡片区滚轮查看；Per-Monitor-V2 DPI 和 `WM_DPICHANGED` 重建字体。位置/大小只保存 x/y/w/h，位置文件不含 token、URL 或队列内容。
- 顶部有独立“拖拽区”，用纯 Go Win32 COM `IDropTarget` 悬停高亮，松开后从 CF_HDROP 提取一个或多个文件/文件夹（可混合）；仍保留 `DragAcceptFiles`/`WM_DROPFILES`、原生多选文件对话框和新增“选择文件夹”按钮。真实 Explorer 拖拽/悬停和真实鼠标托盘点击仍为 UNVERIFIED（自动验收只确认窗口/位图/队列与平台消息路径）。
- 性能：隐藏到托盘后状态更新和 timer 均不请求重绘；可见时按状态签名与约 110ms 时间节流，打包状态/完成/失败/校验/断线/连接变化立即失效重绘；上传模板继续预渲染、二维码对象缓存复用。`start` 不再调用系统浏览器路径，因此默认没有 Edge 启动开销。详见 [pc-ui-release-report.md](docs/pc-ui-release-report.md)。

### 拖拽发送与文件夹 ZIP

- **普通文件不打包**：拖入或选择的普通文件直接加入现有发送队列，经 send v1 原样发送；不改变协议、配对 URI 和手机端实现。
- **文件夹打包为 ZIP**：PC 浮窗把文件夹加入发送队列后，队列显示“打包中 x%”/“正在压缩”、临时 ZIP 大小、原名和最终 ZIP 名。Go 用 `archive/zip` 流式读文件写成临时文件，不把整个文件夹或 ZIP 读入内存。最终名从 `文件夹名.zip` 开始；重名（不分大小写）生成 `文件夹名(1).zip`，手机端仍用原有 `name(1).ext` 规则，绝不覆盖已有文件。
- **ZIP 内容**：条目使用相对路径和正斜杠，保留子目录与空目录条目、保留 Unicode 名称；根文件夹本身也作为目录条目。默认不跟随符号链接、重解析点或目录联接（包括循环），遇到即明确报错而不是静默跳过；权限不足、文件被占用、读取失败、磁盘空间不足、未正常结束或压缩包超过 `-max-file-bytes` 均转为可见的失败队列项。发送成功后手机把 ZIP 当普通文件保存在 `Downloads/VapraLan`（iOS 为 Documents），不自动解压；可用解压工具看到目录结构和空目录。
- **暂存与清理**：发送专用暂存目录为 `%LOCALAPPDATA%\VapraLan\send-staging`（可用内部 `Config.StagingDir` 测试覆写）。临时 ZIP 使用随机内部名；进程启动清理该目录残留，发送成功、失败、取消或进程关闭时清理对应临时文件。取消“打包中”会取消读取上下文、关闭/删除未完成 ZIP 并标记 CANCELED；打包与发送各自串行且发送严格保持队列顺序，UI 线程不参与压缩。
- **本地管理页 `/local/<token>`（仅 `start` 模式）**：在现有状态面板下方有本地发送拖拽区与“选择文件/选择文件夹/取消导入”。普通文件通过仅回环、有效 token、同源校验的原始流 API 进入 PC→手机发送队列，不走上传递增接口，也不写上传目录；文件夹由 Edge/Chromium `webkitGetAsEntry()`/FileSystem API 递归读取各项，逐项流式 POST 给本地 Go 服务，服务端用 `archive/zip` 流式写出临时 ZIP 后再入发送队列。浏览器不在内存里生成整包 ZIP；失败的半成品会清理。
- **浏览器限制/回退**：拖入文件夹需要支持 FileSystem API 的浏览器和权限；不支持、权限拒绝、文件过大、上传中断或点“取消导入”时页面明确提示，并建议改用 PC 浮窗拖拽或“选择文件夹”。页面“选择文件夹”使用 `webkitdirectory`，能提供非空目录结构，但浏览器不会暴露完全空的目录，因此要保留空目录条目请用支持的文件系统拖拽或 PC 浮窗。“仅上传”独立模式的 `/local/<token>` 没有发送服务，不显示发送拖拽区。
- **页面状态轮询**：本地页显示当前发送队列、打包百分比、临时 ZIP 大小、错误和发送状态；`/api/status` 只返回安全字段（无 token、无绝对保存路径）。页面隐藏时停止定时轮询，回到可见才恢复。
- **UNVERIFIED**：真实 Windows Explorer 用鼠标拖入文件/文件夹并悬停、真实鼠标点击文件夹选择对话框和托盘，以及真实 iPhone/Android 保存 ZIP 未在本机自动验证；普通文件/文件夹拖拽的队列逻辑、压缩、清理和 API 由自动测试覆盖。

## 独立模式（保留回退）

```text
vapralan.exe          # 仅上传（默认，等价于 -mode lan；-mode remote 仍走可选加密中继）
vapralan.exe send     # 仅 PC → 手机发送
vapralan.exe start    # 一键上传 + 发送（文档用 start，不再新增 -mode upload）
```

没有新增 `-mode upload|send|all`：`-mode` 一直表示上传的 LAN/remote 传输方式，保持旧脚本/契约兼容。整合只能由 `start` 进入；独立模式仍是上述旧入口，可分别使用其原有参数与安全边界。

## 仅上传启动（默认入口：局域网直连）

1. 双击 `dist\vapralan.exe`。
2. 浏览器自动打开仅回环可访问的本地页，手机连接同一局域网 Wi-Fi 后扫描二维码。
3. 页面显示每个文件的进度；完成后显示实际保存的绝对路径和 SHA-256 校验结果。

默认监听 **18080** 且传输模式为 **LAN 直连**。启动诊断显示网络配置、防火墙、本端口规则、默认路由和候选/忽略地址。默认上传目录仍是 `%USERPROFILE%/VapraLan`，`-dir` 可覆盖。

启动输出（仅 stdout）包含当前模式的 `UPLOAD_URL=`（远程模式为远程链接）、`LOCAL_URL=`、`UPLOAD_DIR=`、`MODE=`，远程模式另有 `REMOTE_URL=`。每次启动重新生成 256 bit 随机 token；不要把它或带 token 的 URL 写进报告或发给不可信的人。旧二维码/旧 token 在重启后失效。

## PC → 手机 APP 局域网发送（新增）

发送是独立子命令，不替换默认 HTTP 上传/本地设置/远程中继。`vapralan.exe send` 默认打开原生 Windows 发送浮窗，使用 **tcp4 发送端口 18081**（`-send-port` 可改）；只接受 RFC1918/回环来源，拒绝 `100.64/10`、公网、链路本地、IPv6。发送是**局域网明文 TCP**；不要把它映射到公网，也不做远程发送或 P2P。

```text
dist\vapralan.exe send
dist\vapralan.exe send -send-port 18081 -allow-firewall -send-file "D:\报告.pdf"
```

- 浮窗是纯 Go Win32（无 Electron/Node/WebView/CGO）：显示二维码、PC 名、host、port、token 和手机连接状态；把 Windows 文件拖到窗口，或点“选择文件”（原生多选对话框）加入串行队列。每行显示进度，可取消/失败重试；关闭或最小化窗口会隐藏到通知区域但**不退出**发送服务，**右键托盘图标 →“退出 Vapra 发送”**才明确退出。`-no-window` 只用于自动验收/排障。
- 每次启动生成 256 bit 临时 token，重启即换，不持久化。二维码内容固定为：

```text
vapralan://pair?v=1&host=<PC RFC1918 IP>&port=<发送端口>&token=<token>&name=<PC 名>
```

  参数已 URL 编码；手机扫码或手动输入 host/port/token。token 只在二维码/配对/hello 握手里使用，不写日志/stderr/验收报告正文。终端 stdout 的 `SEND_PAIR_URI=` 就是二维码配对数据（不是日志）。
- 同一时刻只接受一台手机连接；错误/空 token 返回 `TOKEN_INVALID`，第二台为 `PHONE_BUSY`。断开后可重连/重新扫码；同一 token 下的自动重连会从当前文件开头重发。
- 发送使用带版本的 TCP 帧协议（4 字节大端长度前缀，最大帧 4 MiB+64 KiB；kind 区分 JSON 控制/原始分片，hello v1）。`file_begin → 4 MiB chunk(index/length) → file_end(SHA-256) → file_ack(savedName,savedPath,size,sha256)`；另有明确的 error、cancel/cancel_ack、retry、heartbeat/heartbeat_ack。手机先把字节流式写入私有临时文件并增量算 SHA-256；两边摘要一致才发布，否则删除临时文件并返回 `CHECKSUM_MISMATCH`；重名按 `name(1).ext` 顺序绝不覆盖。文件名规则与 `filename.Sanitize` 相同，Unicode 保留。
- PC 端发送时流式读文件并计算 SHA-256，不把整个文件读入内存；实测 1 GiB 发送时 PC 峰值工作集约 29 MiB、Go 模拟手机进程约 47 MiB（门限 128 MiB）。
- `-allow-firewall`（管理员）只为**当前发送端口**添加 `Vapra LAN Send TCP <port>` 的 private/domain 入站规则（与上传的 `Vapra LAN TCP <port>` 区分）；也可右键 [allow-send-firewall.cmd](dist/allow-send-firewall.cmd) 以管理员运行（默认 18081）。已有同名规则会被检查，不会被自动删除；旧版本规则只提示，不自动清理。提醒用户确认手机/电脑同一 Wi-Fi、非访客网络、手机无 VPN/代理；如果当前网络配置文件是 Public，private/domain 规则不生效，手机无法连接，请到 Windows“设置 > 网络和 Internet > 当前 Wi-Fi 属性”中把网络类型改为“专用”。程序不会自动添加 Public 规则。

### Android 接收端

构建产物是 [VapraReceiver-debug.apk](dist/VapraReceiver-debug.apk)（包名 `com.vapralan.receiver`，minSdk 26，versionName 0.1.0，debug 签名）。工程在 `android/`，原生 Kotlin、Gradle wrapper、无 Flutter/React Native/Node。安装后可扫码或手动输入；请求相机、通知（Android 13+）、Android 8–9 的存储权限；悬浮窗为可选授权，未授权不影响接收。

- 前台服务类型 `dataSync`，声明 `FOREGROUND_SERVICE_DATA_SYNC`；手机只主动连 RFC1918 的 PC 发送端口，不监听、不访问互联网。断线自动重连，TOKEN_INVALID 显示需重新扫码。
- Android 10+ 用 MediaStore Downloads + `IS_PENDING` 发布到 `Downloads/VapraLan/name`；API 26–28 使用公开 Downloads 目录并申请 READ/WRITE_EXTERNAL_STORAGE（maxSdk 28）。完成显示保存名、保存路径与 SHA-256，并发送 file_ack。
- 可选悬浮窗只显示连接/接收进度，不是 PC 鼠标拖拽目标；跨设备拖拽不存在通用 API。
- 真机安装 APK、扫码、通知/悬浮窗权限、后台保活、真实同 Wi-Fi 接收/1 GiB 尚未验证；桌面 Edge/Go 模拟手机不能冒充真机。实际 Windows 资源管理器拖拽也未自动验证；浮窗创建、选择文件对话框、队列绘制与协议/模拟手机上传已做集成验证。

### iOS 接收端（Vapra Receiver，原生 Swift）

工程在 [ios/](ios/README.md)：[VapraReceiver.xcodeproj](ios/VapraReceiver.xcodeproj) 是 SwiftUI/UIKit + Network.framework（`NWConnection`）+ AVFoundation 扫码 + CryptoKit 增量 SHA-256 的原生 `Vapra Receiver`，Bundle ID `com.vapralan.receiver.ios`，最低 iOS 15，仅 iPhone。功能与 Android 接收端对等并完全兼容既有 send v1、4 MiB 分片和 `vapralan://pair?...` 配对 URI；只主动连接严格 RFC1918 IPv4 的 PC 发送端口，不监听、不访问互联网，不做远程或 P2P。

- 支持 App 内相机扫码、手动 host/port/token、连接状态、队列/进度、取消、失败重试、完成保存名/绝对路径/SHA-256 校验结果；临时文件增量校验后才 `moveItem` 原子发布到 `Documents/VapraLan`，重名 `name(1).ext` 不覆盖。Files App 可见并可导出；iOS 不能直接写公共 Downloads。
- `Info.plist` 仅含相机与本地网络使用说明、vapralan URL scheme、`UIFileSharingEnabled` 和 `LSSupportsOpeningDocumentsInPlace`；不申请无关权限。断线自动重连最多 5 次（1→2→4→8 秒封顶），`TOKEN_INVALID` 停止并提示重新扫码。**iOS 后台 TCP 会被挂起，接收需保持前台并点亮屏幕；锁屏/切 App 不保证继续**。
- 当前 Windows 没有 Xcode/iOS SDK，**本机 iOS 模拟器编译、XCTest 和真机 IPA 均为 BLOCKED**，没有伪造 IPA 或成功声明。17 个 Swift XCTest 方法与 [.github/workflows/ios-ci.yml](.github/workflows/ios-ci.yml) 已准备好；workflow 需要在 GitHub 的 `macos-latest` 上实际运行才能算构建/测试 PASS。真机安装/扫码/权限/前后台/1 GiB 仍 UNVERIFIED。
- GitHub 发布：`pwsh scripts/package-release.ps1 -Version v0.2.0-preview.1` 构建 exe、收集 APK（存在时）、iOS 源码 zip、README/文档和 `RELEASE_NOTES.md`，生成 `SHA256SUMS.txt` 到 `release/<label>/`；`scripts/verify-release.ps1` 可离线复核所有条目。大二进制不进 Git；没有 remote/凭据时只有本地 commit 和 release 包，不 force push。见 [SECURITY.md](SECURITY.md)。
## 保存目录（只在电脑端设置）

本地页 `/local/<token>` 有“保存目录”设置区：显示当前绝对路径，提供常用目录快捷按钮，可手动输入绝对路径并应用。旧 `-dir` 仍有效。手机上**不能**选择或提交保存路径；上传初始化若带 `path`、`dir`、`saveDir` 或 `root` 字段，返回 400 `CLIENT_PATH_FORBIDDEN`。

- 切换前校验目录：绝对路径、若不存在则创建、文件夹而不是文件、在该根内做 root-scoped 写探测。暂存目录、合并文件和成品都在该上传根内（同一卷），不需要跨卷发布。
- 成功后新上传使用新目录；已创建的 uploadId 永远使用初始化时的根，继续上传/合并/完成不会中途换目录。旧根保持打开，直到进程结束。
- 校验/切换失败返回明确错误（`INVALID_DIRECTORY`/`DIRECTORY_UNAVAILABLE`），活动根不变。一个进行中的 HTTP 会话和另一个新目录的会话可以并存。
- 页面、日志、完成回执中的目录/保存路径都是绝对路径。

## 传输模式

### LAN 直连（默认，`-mode lan`）

现有局域网 HTTP/TCP 上传原样保留：仅 RFC1918 来源和回环；明确拒绝 `100.64.0.0/10`、公网、链路本地和 IPv6 来源。明文 HTTP **只在受支持的私有局域网/回环**使用，不能映射到公网。`/healthz` 仍是无 token 的纯文本健康检查。

### 远程模式（`-mode remote`，经 TLS 中继）

- **定义**：跨网传输，本版使用中继；**优先 P2P 打洞当前为 BLOCKED**（没有 WebRTC/STUN/ICE 信令，不能宣称直连穿透成功）。远程可用路径是加密中继。
- 中继地址必须为 `https://` origin（可带端口、不能有路径/查询/账号）；没有配置或中继不可达会明确失败，**不会回退到明文**。
- 外层是 WSS/TLS；端点之间另有 token 认证的端到端加密：临时 P-256 ECDH、HMAC-SHA256 握手认证、HKDF-SHA256、AES-256-GCM 有序记录。PC/浏览器都持有本次 token 才能建立会话。
- 浏览器上传页和静态资源由中继的固定路由提供；token 只在链接的 `#token=...` 片段，浏览器不会把它发给中继。中继看到的房间 ID 是 token 的哈希派生物。中继只转发端到端加密的二进制 WebSocket 记录和连接元数据，不持有 token、不解密、不解析、不命名、不落盘、不记录文件字节。
- 远程上传复用同一 upload Manager：不检查 MIME、不转码、文件名清洗、4 MiB 分片、SHA-256、重名 `name(1).ext` 与 LAN 相同。固定一个房间同一时刻只允许一个手机连接（MVP），不提供账号/云存储/数据库。
- 远程模式启用后，HTTP listener 在解析 HTTP 前关闭非回环 TCP；HTTP 层另有 `MODE_UNAVAILABLE` 门禁和原有来源/认证检查。只保留回环本地页用于管理。切回 LAN 后原有 RFC1918 入口恢复。

#### 本机模拟（不是公网穿透）

用仓库的 exe 同时启动中继和 PC 端（需要两个终端）：

```text
dist\vapralan.exe relay -listen 127.0.0.1:18443 -dev-cert-out devrelay
dist\vapralan.exe -mode remote -remote-relay https://127.0.0.1:18443 -remote-ca devrelay\relay-cert.pem -dir D:\Incoming
```

第一条会生成本机开发用自签证书，并打印 `RELAY_URL=`、`RELAY_CA_FILE=`、`RELAY_CERT_SHA256=`。第二条的 `UPLOAD_URL=` 是远程二维码/链接。这个测试只证明本机 TLS 中继、加密协议和浏览器 WebCrypto 路径，不证明公网服务器、路由器/NAT、运营商或真实跨网可达。

公网部署时，用 `relay -listen <可被两端访问的地址> -tls-cert <受信任证书 PEM> -tls-key <私钥 PEM>` 配置真实证书（或放在正确转发的 TLS 反代后，保留主机名/HTTPS），不要用开发自签证书面向公网。本版没有公网服务器，真实异地传输仍是**未验证**项。

本地页也可切换传输模式：填写中继地址和可选 CA 路径，选择远程并应用。程序会先实际连接中继再切换；失败不修改当前模式，LAN 仍可用。修改中继地址/CA 前先切回 LAN。中继断开后 PC 端自动重连但不会退到明文；远程浏览器会用同源 WSS 重试。

## 选项

```text
vapralan.exe
  -dir <路径>             默认上传目录，默认 %USERPROFILE%/VapraLan
  -port <端口>            监听端口，默认 18080；0 表示由系统选端口
  -lan-ip <IPv4>          指定本机已配置的 RFC1918 地址作为局域网二维码地址
  -max-file-bytes <字节>  单文件上限，默认 16 GiB
  -no-open                默认上传入口不自动打开本地页；start 与 -open-page 互斥（兼容旧脚本）
  -allow-firewall         管理员运行时添加当前端口的 private/domain 入站规则
  -mode lan|remote        传输模式，默认 lan
  -remote-relay <URL>     远程模式必填的 https:// 中继 origin
  -remote-ca <PEM>        可选：远程中继私有 CA 证书文件

vapralan.exe relay [选项]
  -listen <地址>          默认 127.0.0.1:18443
  -tls-cert <PEM>         中继 TLS 证书（公网部署）
  -tls-key <PEM>          中继 TLS 私钥
  -dev-cert-out <目录>    生成本机模拟开发用自签证书（与 tls-cert/tls-key 二选一）
```


`vapralan.exe start` 另接受 `-port`、`-send-port`、`-dir`、`-lan-ip`、`-max-file-bytes`、`-allow-firewall`、`-open-page`（显式自动打开本地页）、`-no-open`（兼容旧脚本）、`-no-window`、`-pc-name`、`-send-file` 和位置文件参数；与独立上传一样可加 `-upload-chunk-size`（默认 4 MiB；初始化响应是客户端唯一权威），发送可加 `-send-sndbuf-bytes`（默认 **0=系统自动调优**；4 MiB 是实测对照项，不默认强设）。整合模式不会接受 remote 参数；需要加密中继时用仅上传的独立入口。

防火墙规则：
- 上传端口：`Vapra LAN TCP <port>`（默认 18080）。
- 发送端口：`Vapra LAN Send TCP <port>`（默认 18081）；`send -allow-firewall` 和 `start -allow-firewall` 使用该名称。
- `vapralan.exe start -allow-firewall` 仅在管理员会话中同时为两个实际端口添加 private/domain 入站规则。规则只添加；同名但不符合的旧规则会报错而不删除，本轮中途失败只清理本轮新增项。
- [allow-firewall.cmd](dist/allow-firewall.cmd) 只加/确认上传规则，[allow-send-firewall.cmd](dist/allow-send-firewall.cmd) 只加/确认发送规则，[allow-all-firewall.cmd](dist/allow-all-firewall.cmd) 加两条（可传两个端口）；这些脚本不自动提权，也不删除旧规则，右键以管理员运行。`VapraStart.cmd` 不会自动放行防火墙。
- 本程序始终只写 private/domain 规则，不会自动添加 Public 规则。若未来要支持 Public 入站规则，必须同时对 `RemoteAddress` 限定为 RFC1918 网段（并继续由应用检查来源），并在文档中说明风险；不能只把 profile 扩为 Public。风险：Windows 把 Public 当作较不可信的网络，同一 Wi-Fi/局域网内其他设备可能探测或访问明文 HTTP/TCP 服务；RFC1918 来源限制不等于身份认证，仍不得把端口映射到公网。

每次启动重新生成 token，旧 token/旧上传会话失效。`-allow-firewall` 只添加当前端口 private/domain 规则、不修改网络配置。如果当前网络配置文件是 Public，private/domain 入站规则不生效，手机无法上传：请到 Windows“设置 > 网络和 Internet > 当前 Wi-Fi 属性”中把网络类型改为“专用”（不能只靠再跑一次 `-allow-firewall`）；程序不会自动添加 Public 规则，也不能把 profile 改成 Public 而不限制 RemoteAddress。`-port 0` 仅用于测试/验收。

## 手机打不开时（LAN 模式）

1. 手机访问 `http://<电脑局域网IP>:18080/healthz`，应显示 `ok`。能打开说明网络和防火墙已通；打不开先查 Windows 防火墙、当前网络配置文件和 AP 隔离。
2. 看本地页“启动诊断”。如果当前网络配置文件是 Public，private/domain 入站规则不生效，手机无法上传：请到 Windows“设置 > 网络和 Internet > 当前 Wi-Fi 属性”中把网络类型改为“专用”，并在管理员添加仅本端口规则后启用专用网络防火墙。程序不会自动添加 Public 规则。
3. 以管理员运行 `dist\allow-firewall.cmd`，或 `vapralan.exe -allow-firewall`；它只添加端口规则，不放行 Public。
4. 确认手机和电脑同一 Wi-Fi、不是访客网络，手机无 VPN/代理；必要时暂时关闭 AP 隔离。
5. 仍不加载时看脱敏访问日志有无手机来源请求；无请求说明没到服务端。不要用旧二维码，也不要手输不带 token 的地址。

访问日志写 stderr：来源 IP、方法、去 token 路由模板、状态、耗时、UTC 开始/结束时间；目录切换事件可记录绝对路径。页面 load 后可由同源脚本把 TTFB/DOMContentLoaded/load 毫秒数上报到带 token 的性能端点；仅内存环形缓冲和有界频率/大小限制，不落盘、不含 token/URL，日志脱敏。`/healthz` 不需要 token。

## 保存与安全边界

- 服务端按 4 MiB 分片处理，暂存在各自上传根内，校验 SHA-256 后才发布；不检查 MIME、不转码、不压缩、不提供目录浏览/任意下载/执行。
- 重名绝不覆盖：`name(1).ext` 等；零字节文件可上传；单文件默认 16 GiB，预留 `2 * size + 64 MiB` 空间。
- LAN HTTP 不加密，token 在 URL 路径；拿到有效链接的 RFC1918 来源可上传。不要把 LAN 端口映射到公网。
- 远程模式只通过 WSS 中继传输端到端密文；中继页面使用同源 CSS/JS 和 `connect-src 'self'`，无外部 CDN/字体/图片。远程浏览器需要 WebCrypto（P-256 ECDH、HKDF、AES-GCM）和安全上下文（HTTPS）。
- 所有页面无内联脚本/样式；favicon 为 data URI；禁用 JavaScript 时仍有提示和文件选择标签。错误结构统一为 `{"error":"CODE","message":"...","details":{}}`。
- 上传页面不访问外部服务。远程上传模式只请求所配置的 HTTPS 中继；发送模式是 IPv4 局域网明文 TCP（默认 18081）；`send` 与 `start` 都会显示发送面板，`start` 的同一浮窗还包含上传二维码与状态。不实现 P2P、STUN/ICE、远程 PC → 手机、账号、云端、数据库、mDNS、自动更新。发送/整合浮窗的托盘可最小化隐藏并提供明确退出，默认仅上传不带托盘。`start` 默认只显示浮窗，管理页按钮才打开回环 LOCAL_URL，不自动启动系统浏览器。
- 重启、页面重载或浏览器被回收不承诺续传；启动会清理初始上传根的应用暂存。运行中切到一个已有旧暂存目录时，不清理其它活动根/旧会话的暂存。
- 真机验证尚未完成：真实手机扫码/同 Wi-Fi 打开、切后台、1 GiB 手机上传，真实公网异地中继/手机远程模式，以及真实 Android 手机安装 APK、扫码、权限/悬浮窗、后台保活和接收 1 GiB。桌面 Edge 自动化、本机 TLS 中继、Go 模拟手机和 APK 构建不能冒充这些真机项。实际 Windows 资源管理器拖拽/悬停高亮和真实鼠标托盘点击未自动验证；真实 iPhone 安装/签名/相机与本地网络权限/扫码/前后台/1 GiB 也未验证；iOS 工程编译和测试本机 BLOCKED，见 [ios/README.md](ios/README.md)。

## 开发

需要 Go 1.25+。产品构建和常规测试不启用 CGO：

```text
CGO_ENABLED=0 go test ./...
CGO_ENABLED=0 go test -tags=browser ./...      # 需要系统 Edge
CGO_ENABLED=0 go test -tags=testfaults ./...
CGO_ENABLED=0 go vet ./...
gofmt -l .
go test -race ./...                           # Windows 仅此命令临时用 C 编译器
CGO_ENABLED=0 go build -trimpath -o dist/vapralan.exe ./cmd/vapralan
go run ./cmd/acceptance -binary dist/vapralan.exe -large 1GiB
# Android（在 android/，使用临时 JDK/SDK 的 PATH，不写入用户环境）：
# gradlew.bat :app:testDebugUnitTest :app:assembleDebug
```


```text
# 优化前后基准（需要 Edge；写入 docs/perf-after.json 或自行指定 -out）
go run ./cmd/perfbench -binary dist/vapralan.exe -phase after -bytes 1073741824 -page-samples 5 -out docs/perf-after.json
# 比较分片/发送缓冲（示例：-upload-chunk-size 8388608、-send-sndbuf-bytes 4194304）
# Android 接收只做 JVM 仿真（需要原临时 JDK/SDK）：
# gradlew.bat :app:receiveBenchmark -PbenchOut=..\docs\perf-after-android.json -PbenchPhase=after
```

[performance-report.md](docs/performance-report.md) 给出上一轮一键启动/性能前后数字、采用的优化与未采用原因；本轮默认只弹浮窗、重绘节流、iOS 工程与发布准备见 [pc-ui-release-report.md](docs/pc-ui-release-report.md)。基准的 JVM/桌面/回环数据都不代表真实手机；真机项仍为 UNVERIFIED。

开发约定见 [AGENTS.md](AGENTS.md)，结构和安全边界见 [docs/architecture.md](docs/architecture.md)，逐项验收证据/未验证项见 [docs/acceptance.md](docs/acceptance.md)。本轮 PC UI、iOS 工程、GitHub 发布准备与最终验收见 [docs/pc-ui-release-report.md](docs/pc-ui-release-report.md)；上一轮传输整合/性能报告见 [docs/performance-report.md](docs/performance-report.md)。前次保存目录与远程模式报告在 [docs/optimization-report.md](docs/optimization-report.md)，上一阶段仅发送报告在 [docs/send-report.md](docs/send-report.md)，自动结果见 [docs/acceptance-results.md](docs/acceptance-results.md) / [.json](docs/acceptance-results.json)。Android 工程说明见 [android/README.md](android/README.md)，iOS 工程说明见 [ios/README.md](ios/README.md)。发布安全见 [SECURITY.md](SECURITY.md)。

最终 exe（本轮）：`33bf3e7702013951b8b6dea8b409d05a4ebdbabc7299ac9b3aa522dcf0ff879d`（16,961,024 字节，CGO_ENABLED=0）。APK 未改动：`1e4e256bda5b051e13785dc85a9dba9ecf98c90272807568ecbeb26d2718c061`（3,600,932 字节）。最终真实 exe 验收 **29 PASS / 0 FAIL / 1 SKIP / 11 UNVERIFIED**；SKIP 是非管理员防火墙未执行，真机/真实鼠标项保持未验证。iOS 本机编译/签名 BLOCKED；发布包见 `release/v0.2.0-preview.1/`（本地，未 push）。
