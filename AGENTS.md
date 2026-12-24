# AGENTS.md — Vapra LAN 开发约定

本仓库保留原有“手机 → 电脑”局域网网页上传；另提供**可选的远程加密中继模式**，并新增**局域网 PC → 手机 APP 发送**（`vapralan.exe send` + Android `Vapra Receiver` + `ios/` 原生 Swift `Vapra Receiver` 接收工程）。不做远程 PC → 手机、P2P/STUN/ICE/WebRTC、账号、云端存储、数据库或内容平台。

## 启动与构建

- 用户运行：双击 `dist/vapralan.exe`；开发启动：`go run ./cmd/vapralan`。
- 构建：`CGO_ENABLED=0 go build -trimpath -o dist/vapralan.exe ./cmd/vapralan`。
- 默认上传目录：`%USERPROFILE%/VapraLan`；`-dir <路径>` 可覆盖。运行中可只从本机回环本地页修改保存目录；新上传绑定新根，已有 uploadId 永远保持创建时的根。
- 默认端口策略：HTTP 监听 `0.0.0.0:18080`；`-port <端口>` 可显式指定，`-port 0` 才由系统分配。显式端口占用时启动失败并提示，不改选其他端口。
- 默认传输模式 `-mode lan`。`-mode remote` 必须同时配置 `-remote-relay https://<主机>[:端口]`；`-remote-ca` 可提供私有 CA PEM。不接受 `http://`/`ws://`，也不因中继不可达而回退到明文。
- 中继子命令：`vapralan.exe relay -listen 127.0.0.1:18443 -tls-cert cert.pem -tls-key key.pem`。本机模拟可用 `-dev-cert-out <目录>` 生成仅开发用的自签证书（输出 `RELAY_URL=`、`RELAY_CA_FILE=`、`RELAY_CERT_SHA256=`）。公网部署必须用受信任证书。
- 其他选项：`-lan-ip <地址>` 指定本机已配置的 RFC1918 IPv4 宣传地址；`-max-file-bytes` 默认 16 GiB；默认上传入口的 `-no-open` 仍不自动打开本地页；`start` 默认不启动浏览器，只有 `-open-page` 才显式自动打开本地页（旧脚本的 `-no-open` 被兼容接受）；`-allow-firewall` 仅在管理员运行时添加当前端口的 private/domain 入站规则（规则名含 Vapra LAN）。
- 每次启动重新生成 256 bit 随机 token，只存在于进程生命周期。上传页、本地页和远程链接包含 token；token 不得写入日志、错误输出或报告，验收输出必须脱敏为 `[REDACTED]`。远程链接把 token 只放浏览器 `#` 片段，不放进发给中继的 HTTP 查询。
- 终端启动输出（仅 stdout）有机器可读的 `MODE=`、`UPLOAD_URL=`（当前模式）、`LOCAL_URL=`、`UPLOAD_DIR=` 及二维码；远程模式另有 `REMOTE_URL=`。start 的 stdout 另有 `ROLES=upload,send`、`AUTO_OPEN_PAGE=false|true`、`SEND_PAIR_URI=`、`SEND_PORT=`、`SEND_HOST=`，不能输出 `MODE=all`。二维码必须等于当前模式 URL；带 token 的 stdout 是凭据输出，日志/stderr/报告仍必须脱敏。
- 脱敏访问日志写 stderr：`remote`、`method`、去 token 的 `route`、`status`、`duration_ms`。目录切换等设置事件可记录绝对目录路径，但不得记录 token。
- 本地页设置入口：保存目录、常用目录、手动绝对路径校验；传输模式 radio、中继地址、CA 路径与中继状态。设置只允许回环来源 + 有效 token + 同源 JSON POST；手机上传请求禁止携带 `path`/`dir`/`saveDir`/`root` 字段（400 `CLIENT_PATH_FORBIDDEN`）。不能把浏览器 `webkitdirectory` 当作 PC 保存路径。

## 测试与门禁

常规开发环境需要 Go 1.25+。下载官方工具链后只对命令进程设置 PATH；不要把 Go 路径写入系统或用户环境变量。实现使用纯 Go 依赖（含 `github.com/coder/websocket`），产品构建和常规测试使用 `CGO_ENABLED=0`。

```text
CGO_ENABLED=0 go test ./...
CGO_ENABLED=0 go test -tags=browser ./...
CGO_ENABLED=0 go test -tags=testfaults ./...
CGO_ENABLED=0 go vet ./...
gofmt -l .
go test -race ./...
go run ./cmd/acceptance -binary dist/vapralan.exe -large 1GiB
go run ./cmd/perfbench -binary dist/vapralan.exe -phase after -bytes 1073741824 -out docs/perf-after.json
# Windows 跨平台 Xcode 工程只能由 macOS CI 编译；本机 Windows 不得伪造 iOS 构建成功
# GitHub pack: pwsh ./scripts/package-release.ps1 -Version <label>；校验：pwsh ./scripts/verify-release.ps1 -ReleaseDir .\release\<label>
# android/ 下：gradlew :app:testDebugUnitTest :app:assembleDebug；显式 JVM 基准 :app:receiveBenchmark
```

`-tags=browser` 的测试需要本机 Edge，普通测试不启动浏览器；`testfaults` 构建才读取仅测试用的磁盘故障环境变量，生产构建不包含它。`go test -race` 在 Windows 上需要获准的测试用 C 编译器，只为该命令临时启用 cgo。`gofmt -l .` 必须无输出（vendor 也要保持该工具的格式）。

完整报告见 `docs/pc-ui-release-report.md`（本轮 A/B/C）、`docs/performance-report.md`（上一轮传输基准）、`docs/acceptance.md` 和自动生成的 `docs/acceptance-results.md`/`.json`。脚本生成的 `RELEASE_NOTES.md` 描述当前本地 Release 候选。iOS 工程在 `ios/`，其编译/测试只能由 macOS 的 `.github/workflows/ios-ci.yml` 执行；Windows 本地标 BLOCKED，不伪造 IPA。

## 不可违反的约束

### 网络与模式

- LAN 直连：HTTP 仅允许 RFC1918 来源和本机回环，明确拒绝 `100.64.0.0/10`、公网、链路本地和 IPv6 来源；来源只读直接连接，不信转发头。
- 远程模式：仅 HTTPS/WSS 中继；使用 token 认证的端到端会话（临时 P-256 ECDH、HMAC-SHA256 认证、HKDF-SHA256、AES-256-GCM 记录）加外层 TLS。中继只转发密文和连接元数据，不持有 token、不解密、不解析、不落盘、不记文件内容；不得放宽为任意公网明文 HTTP。
- 远程模式启用时，HTTP listener 在解析 HTTP 前关闭非回环 TCP，HTTP 层另有 `MODE_UNAVAILABLE` 门禁与来源检查作为纵深防御；本地页仅回环。切回 LAN 后恢复原来的 RFC1918 HTTP 上传。中继不可达/未配置必须明确失败，不静默降级。
- 远程模式的 P2P 打洞、STUN/ICE/WebRTC 信令 **BLOCKED，未实现**，不能把本机回环 TLS 中继模拟称作公网穿透。远程中继 MVP 每条房间同一时刻只接一个手机连接，不做账号、云端存储、数据库。
- 不做远程 PC → 手机、mDNS、自动更新。发送模式的托盘仅用于本机发送浮窗；默认上传/中继行为不得被发送模式替代。


### 一键启动与显示/性能契约

- 整合入口是 `vapralan.exe start`，不新增 `-mode upload/send/all`；`-mode` 仍是上传的 `lan|remote`。start 同时启动 HTTP 上传、TCP 发送和一个统一 Windows 浮窗，**默认只显示这个浮窗，不自动打开本地页/不拉起 Edge，也不出现第二个窗口**。只有显式 `-open-page` 才用系统浏览器打开仅回环 LOCAL_URL；旧 `-no-open` 继续兼容且含义为不打开。默认独立上传与 `send` 入口行为保持不变。start 失败原子回滚；机器行保持 `MODE=lan` 并加 `ROLES=upload,send`、`AUTO_OPEN_PAGE=false|true`，不能输出 MODE=all。
- start 的上传 token 与发送 token 各自生成、各自失效，不得复用；交叉认证必须拒绝。正本仅在 stdout 的 URL/pair URI、窗口和本地页/APP；日志、stderr、错误和报告都不能含 token。start 仅 LAN；本地页不可切 remote（409 MODE_LOCKED），目录切换仍只影响新上传。默认上传与 send 独立入口保持。VapraStart.cmd 默认不加 -allow-firewall，必须独立进程启动并在失败时显示明确 MessageBox；关闭 cmd 不能终止服务。
- 浮窗的两个二维码必须有固定中文标签：手机→电脑（浏览器扫码上传）对应 UPLOAD_URL；电脑→手机（在 Vapra Receiver APP 里扫码）对应 SEND_PAIR_URI。高 DPI、整数 module 像素、至少四 module 静区，提供放大/复制；验收用 gozxing 解码实际 GDI 绘制位图，不只 SVG。窗口必须可调整大小且窄宽度使用上下堆叠；默认二维码逻辑尺寸 ≥220；长 URL/token 只能截断显示不能撑破布局。真实 Explorer 拖拽/托盘鼠标点击仍不得冒充自动通过。
- 统一浮窗必须有顶部状态条（服务就绪、仅局域网、当前手机、上传目录摘要）、分组的上传/发送二维码区、可滚动/可折叠的独立发送队列（文件名、大小、进度条、状态文字/颜色；失败重试、完成显示保存路径并可复制）和底部固定操作栏（选择文件、打开管理页、最小化到托盘、退出）。管理页按钮只打开仅回环 LOCAL_URL；关闭/最小化只隐藏托盘，托盘左键双击切换显示/隐藏，右键含显示、打开管理页、退出。窗口位置/大小可记忆，但配置不得含 token 或队列/URL。用纯 Go Win32 COM `IDropTarget`（DragEnter/DragOver/DragLeave）配合 Drop 的路径提取高亮拖拽区，同时保留 DragAcceptFiles/WM_DROPFILES 兜底；不能用合成消息冒充真实拖拽/鼠标点击。
- 本地页两个码/两个服务和当前手机状态须独立明确；状态接口只回环+token 且不含凭据。访问日志加开始/结束时间但保留脱敏 route。性能上报端点有大小/频率/条数限制和内存环形缓冲，不落盘、不含 token/URL。
- 浮窗性能：隐藏到托盘后不得因 timer/状态更新无效重绘（refresh 在可见性检查处失败即返回）；可见时仅状态签名/上传摘要变更才重绘，进度重绘按约 110ms 时间节流、字节更新不得绕过，完成/失败/校验/断线/连接变化立即走失效重绘。上传页模板继续预渲染、二维码对象复用；不得为了 UI 优化改上传/发送协议或放宽校验。
- LAN 上传默认仍 4 MiB；如 A/B 后改大小，初始化响应 chunkSize 是唯一权威且客户端必须动态读取；remote 固定 4 MiB，发送 v1/Android 固定 4 MiB。TCPSendBuffer 默认 0=系统自动调优；只有实测支持才改，记录内核 accept 值。纯 JS SHA 吞吐/占比单列，Worker 只允许重叠同算法同校验，不放松；桌面数据不代表手机。
- 防火墙发送规则必须为 `Vapra LAN Send TCP <port>`（上传仍是 Vapra LAN TCP）。规则只添加，不删除用户旧规则；本轮中途失败只清本轮创建项。当前非管理员防火墙测试只能 SKIP。

### 局域网 PC → 手机 APP 发送（本轮新增）

- 独立子命令 `vapralan.exe send` 与 Android APP / iOS APP 只做同一 IPv4 局域网的 PC → 手机发送；`vapralan.exe start` 另见上节统一入口；`-send-port` 默认 18081，tcp4、0.0.0.0 监听，来源只允许 RFC1918/回环（拒绝 `100.64/10`、公网、链路本地、IPv6）。不做远程 PC → 手机、P2P。
- 发送模式每次启动生成 256 bit 临时 token，不持久化。二维码/配对 URI 固定为 `vapralan://pair?v=1&host=<RFC1918 IP>&port=<port>&token=<token>&name=<PC 名>`（URL 编码），token 只用于二维码、手动配对和 hello 握手；不得写日志、stderr、错误或报告正文，验收输出要脱敏。stdout 的 `SEND_PAIR_URI=` 是配对数据。
- 协议 v1：TCP 长连接、4 字节大端长度前缀（最大帧 = 4 MiB + 64 KiB，控制 JSON / 二进制分片 kind 区分），hello 校验 token/版本后才 hello_ok；长度、序号、文件大小、可选最大文件大小必须严格校验。一个已连接手机，第二个 `PHONE_BUSY`，错误/空 token `TOKEN_INVALID`；断开后允许重新扫码或同 token 自动重连。
- 发送队列串行；file_begin → 4 MiB 分片（index/length）→ file_end(SHA-256) → 手机 file_ack(savedName,savedPath,size,sha256)。手机先在私有临时文件流式写入并增量 SHA-256；校验一致后才原子发布，失败必须删临时文件并回 error（如 `CHECKSUM_MISMATCH`），不得发布半文件。PC 发送时流式读文件并增量 SHA-256，不把整个文件读入内存。
- 取消/失败/心跳显式处理。断线后 PC 将当前文件置为等待重连并重发当前文件，后续队列不被单个失败阻塞；PC 的取消/重试与手机重试/取消消息都要有测试覆盖。手机文件名安全规则与现有 `filename.Sanitize` 一致，重名绝不覆盖，按 `name(1).ext` 生成并让回执返回实际名/路径。
- PC 端默认是纯 Go Win32 浮窗/托盘：浮窗和独立 send 窗口都有明显拖拽区（拖动悬停高亮），`DragAcceptFiles`/`WM_DROPFILES` + COM `IDropTarget` 接收一个或多个文件/文件夹及混合内容；另有“选择文件”原生多选和“选择文件夹”原生目录对话框。显示二维码、host/port/token、已连接设备、队列进度、取消/重试。关闭或最小化到托盘不退出发送服务，托盘右键有明确退出。不得引入 Electron/Node/WebView/CGO；无法真实自动验证的拖拽交互要标 UNVERIFIED。`-no-window` 仅自动化/排障，不替代默认浮窗。
- 拖入普通文件必须保持原流程直接入发送队列，不改协议、不打包。文件夹由 Go `archive/zip` 流式写入发送专用暂存目录中的唯一临时 ZIP（默认 `%LOCALAPPDATA%\VapraLan\send-staging`，启动清残留），不得把整个文件夹或 ZIP 读入内存；打包与发送串行/显式排队且保持队列顺序，UI 线程不阻塞。
- 文件夹 ZIP 规则：条目用相对路径与正斜杠，禁止绝对路径和 `..`，保留子目录、空目录条目和 Unicode 名称；默认不跟随符号链接/重解析点/目录联接，遇到应明确失败或提示而不能静默丢内容；权限不足、文件占用、读取失败、磁盘不足或 ZIP 超过 `-max-file-bytes` 必须成可见失败项；不得截断/发布半包。ZIP 名 `文件夹名.zip`，同名按现有 `name(1).ext` 规则生成 `(1)`，手机已有文件仍绝不覆盖；完成后走普通文件 send v1。UI 要显示“打包中 x%”/“正在压缩”、临时 ZIP 大小、原名和最终 ZIP 名。
- ZIP 临时文件须在发送成功、取消、失败和进程关闭时清理；取消“打包中”必须停止遍历/关闭 ZIP/清理半包，取消“发送中”沿用原取消帧与清理；PC 文件夹失败重试可从原目录重打包，浏览器临时 ZIP 清理后不可重发。进程启动清理发送暂存残留。手机端不改协议，只把 ZIP 当普通文件保存到 Downloads/VapraLan（iOS Documents），不自动解压。
- 本地管理页 `/local/<token>`（有发送服务的 `start` 模式）也必须有拖拽区和“选择文件/选择文件夹/取消导入”：仅回环 + 有效 token + 同源校验；普通文件经同源原始流 API 直接入 PC→手机发送队列，不得误用上传递增接口或上传目录；文件夹由 Edge/Chromium `webkitGetAsEntry()`/FileSystem API 递归读取相对路径并逐项流式上传，由 Go 服务端流式打包后入队，禁止浏览器整包读入内存。严格拒绝绝对路径、`..`、反斜杠、控制字符、空段等；失败/取消/超限清理临时 ZIP。浏览器不支持文件夹读取、权限拒绝、过大或用户取消必须明确提示并可回退 PC 浮窗拖拽或“选择文件夹”；`webkitdirectory` 选不到完全空目录的限制需在文档说明。本地状态区显示发送队列/打包进度，只有页面可见时轮询，隐藏停止。
- Android 工程在 `android/`：原生 Kotlin，minSdk 26，独立 Gradle wrapper；扫码用 ZXing embedded，也可手动输入 host/port/token。前台服务必须声明 `dataSync` 类型与 `FOREGROUND_SERVICE_DATA_SYNC`，Android 13+ 请求 `POST_NOTIFICATIONS`；只主动连 RFC1918 PC，不用 VPN/互联网，不监听。Android 10+ 用 MediaStore Downloads + `IS_PENDING` 发布到 `Download/VapraLan`，API 26–28 用公开 Downloads 并请求存储权限；可选 `SYSTEM_ALERT_WINDOW` 悬浮窗只显示状态/进度。不得用模拟客户端结果冒充真机。
- Android 构建输出 `dist/VapraReceiver-debug.apk`（包名 `com.vapralan.receiver`，minSdk 26）。必须记录 JDK/SDK/Android SDK/Gradle 工具的版本、URL、校验和与构建时间；工具放仓库外临时目录，不改系统/用户环境变量。若无法构建就保留完整工程并明确 BLOCKED，不伪造 APK。本轮保留 Android 工程、APK、协议与配对 URI 不变。

### iOS 原生接收端与 GitHub 发布（本轮新增）

- `ios/VapraReceiver.xcodeproj` 是原生 SwiftUI/UIKit + Network.framework（NWConnection）+ AVFoundation（QR）+ CryptoKit（增量 SHA-256）的 `Vapra Receiver` 接收工程，Bundle ID `com.vapralan.receiver.ios`，最低 iOS 15，最小仅 iPhone。它只做 PC → iPhone 接收（主动连 RFC1918 IPv4 的发送端口，不监听、不访问互联网、不做远程/P2P）；iPhone → PC 网页上传继续由现有手机浏览器页面负责，不改该页面。
- iOS 必须完全兼容现有 send v1：4 字节大端前缀、最大帧 4 MiB+64 KiB、hello v1/token、file_begin → 4 MiB 分片 → file_end SHA-256 → file_ack、error/cancel/retry/heartbeat；配对 URI 字段/语义不变。文件名规则同 `filename.Sanitize`，先写 App 私有临时文件并增量摘要，一致后才用 App Documents/VapraLan 的同卷原子 move 发布；重名 `name(1).ext` 绝不覆盖，失败删临时。Info.plist 仅有必要的相机/本地网络说明和 vapralan URL scheme，设置 UIFileSharingEnabled/LSSupportsOpeningDocumentsInPlace；iOS 不能写公共 Downloads。
- iOS 必须明确：后台 TCP 会被挂起，接收需保持前台；断线有限退避次数封顶（当前 5 次，1→2→4→8 秒），TOKEN_INVALID 停止并提示重新扫码。Windows 无法编译/签名 IPA，必须标 BLOCKED；提供 `.github/workflows/ios-ci.yml` 在 macOS runner 上以 CODE_SIGNING_ALLOWED=NO 做模拟器构建/XCTest，但未实际运行前不得写 PASS。真机安装、权限、前后台、真实 1 GiB 仍 UNVERIFIED。
- 发布准备：根 `.gitignore` 必须排除 exe/APK/IPA、Go/JDK/Android SDK/Gradle 临时工具链、Devrelay 自签证书、缓存、本地配置、日志、token/私钥/证书；源码、文档、vendor、Android/iOS 工程、脚本保留。不得把大二进制 exe/APK 提交进 Git，只作 GitHub Release 附件。`scripts/package-release.ps1` 以 CGO_ENABLED=0 构建 exe、收集 APK（若存在）、iOS 源码 zip、README/文档、`RELEASE_NOTES.md`、`SHA256SUMS.txt` 到 `release/<label>/`，不得生成/IPA 伪造。无 remote/凭据时只做本地 commit 与 release 包并报告下一步 push 命令，不 force push；未获授权不添加 LICENSE。

### 保存根与文件

- `-dir` 与本地页目录切换都只影响新上传。每个 uploadId 初始化时绑定 storage/root，不能中途换目录；旧根保持到进程结束以支持进行中的会话。
- 切换前必须验证绝对路径可创建（或已存在目录）、root-scoped 写探测（暂存就在该上传根内，同卷发布）。失败返回明确错误且不修改活动根。旧根不能被新目录探测/关闭过程清空。
- 上传根内文件操作只通过 root-scoped 句柄；不可信名称只能是单段名称，禁止路径拼接、绝对路径、`..` 和写到根外；不提供目录浏览、任意路径下载、文件执行或内容解析；不检查 MIME、不转码、不压缩。
- 不把整个文件读入内存（远程入口每个分片至多 4 MiB 密文记录）；LAN 默认 4 MiB（初始化响应协商的 chunkSize 是唯一权威，当前 A/B 后仍保持 4 MiB），服务端顺序流式合并并同时计算 SHA-256；远程模式复用同一 Manager/存储/名称与重名规则。
- 分片写入必须以截断方式覆盖，禁止追加；只有最终大小等于预期的分片才算到齐。重名绝不覆盖，仍用 root-scoped Link / O_EXCL 占位 + Rename。
- 错误 JSON 统一为 `{"error":"CODE","message":"...","details":{}}`；要求的 403 `TOKEN_INVALID`、413 `FILE_TOO_LARGE`、400 `PATH_TRAVERSAL`、507 `DISK_FULL`、409 `CHUNK_MISSING` 等不能静默成功；目录切换错误优先 `INVALID_DIRECTORY`/`DIRECTORY_UNAVAILABLE`，远程配置错误用 `REMOTE_CONFIG_INVALID`/`REMOTE_UNAVAILABLE`/`REMOTE_CONFIG_LOCKED`。
- 所有展示、日志和完成回执中的保存路径必须是绝对路径；远程回执仍由原 session 的根计算。

### 页面与诊断

- 所有响应带固定安全头；页面不得使用内联脚本、内联 `<style>` 或 `style=`；前端资源全部由 `go:embed` 提供。LAN 页使用同源 CSS + 普通 defer JS；本地页另加 `local.js`；远程页先 `remote-client.js` 后 `app.js`。远程页只用同源 WSS，不能引入外部 CDN/字体/分析。
- `/healthz` 是无 token 的纯文本源健康检查：LAN 模式对 RFC1918/回环，remote 模式非回环连接在 listener 层关闭、仅回环仍可访问。`GET` 页面允许 `HEAD`（无 body），其余未列方法仍 405 + Allow。favicon 必须 data URI；禁用 JS 时不得白屏。
- `-allow-firewall` 只添加当前端口 private/domain 入站规则，不修改网络配置、不放行 Public；不得伪造已实际提权执行。
- Public 网络：当前 private/domain 入站规则不生效，手机无法上传；启动诊断和防火墙错误/确认提示必须明确说明，并指引用户到 Windows“设置 > 网络和 Internet > 当前 Wi-Fi 属性”把网络类型改为“专用”。程序不得自动添加 Public 规则；若未来支持 Public 规则，必须同时对 RemoteAddress 限定为 RFC1918 网段并在文档中说明风险，不能只把 profile 扩为 Public。
- 真机/公网项未做就写未验证或 BLOCKED，SKIP 不得算 PASS；不能用桌面浏览器或本机回环结果冒充真手机、公网、P2P。
