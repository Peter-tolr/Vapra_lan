# Vapra LAN 架构（含可选远程加密中继）

## 产品与网络边界

Vapra LAN 是电脑上运行的单文件 Go 服务。默认仍在同一 IPv4 局域网内：电脑在 `0.0.0.0:18080`（可由 `-port` 覆盖）提供页面，手机扫 `http://<电脑局域网 IPv4>:<端口>/u/<token>`，用浏览器原生能力把文件按 4 MiB 分片 PUT 给电脑，电脑原样保存，不解析内容。

另有一个显式选择的远程模式：PC 端和远程浏览器经 TLS/WSS 连接中继，端点之间使用 token 认证的端到端加密。它不依赖局域网来源；中继只转发端到端密文和连接元数据，不持有 token、不解密、不解析文件、不落盘。远程模式没有实现 P2P 打洞，STUN/ICE/WebRTC 也没有实现，报告里标为 BLOCKED；不能把本机回环中继叫做公网打洞。

独立发送入口是 `vapralan.exe send`：仅同一 IPv4 局域网的 PC → Android/iOS APP 发送；另有整合入口 `vapralan.exe start`（见下节）同时运行上传与发送。都不做远程发送、P2P 或账号；默认仅上传/中继不带托盘，托盘/浮窗属于 `send` 与 `start`。没有账号、云端存储、数据库、mDNS 或自动更新。

### 来源边界与模式

- LAN 模式：HTTP 只允许 RFC1918 来源和回环；明确拒绝 `100.64.0.0/10`、公网、链路本地和 IPv6 来源。来源只读直接连接，不信转发头。
- 远程模式：只允许配置成 `https://` 的中继 origin；没有配置、未验证 TLS 证书或中继不可达时明确失败，不回退到明文。PC 仍监听原来的 HTTP 地址用于本地管理，但 `modeFilteringListener` 在 HTTP 解析前关闭非回环 TCP；HTTP 层另有 `MODE_UNAVAILABLE` 门禁和来源检查。本地管理页只允许回环 + 本进程 token。
- 从远程切回 LAN 时，同一个 listener 动态恢复接受 RFC1918 连接。mode 只在成功连接中继后才变成 remote；失败不改状态。
- 本地页设置接口（保存目录、传输模式）只接受回环 + 有效 token + `Content-Type: application/json`，并在提供时校验 `Origin` 指向同一个本地 Host、`Sec-Fetch-Site: same-origin`。任何上传 API 都不接受路径字段；手机请求带 `path`/`dir`/`saveDir`/`root` 会被拒绝为 400 `CLIENT_PATH_FORBIDDEN`。
- 私有来源限制不是用户身份认证；LAN HTTP 不加密。远程模式不靠放宽 HTTP 来源来接入公网：跨网只走单独的 WSS 端到端加密协议。

## 进程、启动与路由

启动顺序：解析选项（含 mode/relay/CA 校验）、打开/创建初始上传根并清理它的应用暂存、生成 token、监听 `0.0.0.0:<port>`、按需添加防火墙规则、只读诊断、生成 LAN 二维码、启动 HTTP 服务。若 `-mode remote`，在打印启动行前同步连接/注册中继：连接失败则退出并返回 `退出码 1`；成功才把活动模式设为远程并生成远程二维码。

本地页路由（除特别说明只允许回环且要 token）：

- `GET`/`HEAD /local/<token>`：保存目录、传输模式设置及当前 QR/诊断。
- `POST /local/<token>/api/directory`：`{saveDir:<绝对路径>}`。校验并在成功后切换新上传根；失败不动配置。
- `POST /local/<token>/api/mode`：`{mode:lan|remote, relayUrl?, caFile?}`。远程模式先实际连接中继再切换；已是 remote 时改不同 relay/CA 会明确要求先切回 LAN。

原有上传路由未变：`/u/<token>` 页面、`POST .../api/uploads`、状态 GET、分片 PUT、完成 POST；`/assets/app.css`、`/assets/app.js`、`local.js`；`/healthz`。`GET` 页面支持 HEAD 无 body 和正确 Content-Length；其他未列方法 405 + Allow。所有响应带安全头，错误 JSON 统一 `{"error":"CODE","message":"...","details":{}}`。页面无内联脚本/样式、favicon 是 data URI。远程浏览器通过 WSS 使用同一套 API 语义，不通过这个 HTTP 端口。

所有响应带 `Content-Security-Policy`、`Cache-Control: no-store`、`Referrer-Policy: no-referrer`、`X-Content-Type-Options: nosniff`。CSP 为 `default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'`。LAN 上传页引用 CSS 和 defer 的 `app.js`；本地页加 defer 的 `local.js`；远程页先 `remote-client.js` 后 `app.js`，只允许同源 WSS。没有外部 CDN/字体/图片/分析。禁用 JS 时仍显示提示和选择文件标签。

## 上传根与目录切换

`upload.Manager` 在 Initialize 时取当前 active `Storage` 并写入 session；之后无论怎样切目录，该 uploadId 的 chunk、merge、publish、状态检查、回执路径都只用该 session 的 storage。新 upload 使用新 active。每个 `upload.Disk` 有 root-scoped `*os.Root`，临时目录 `.vapralan-tmp` 在该上传根内。Manager 保留所有已打开的根直到进程结束，不能因为切目录关闭旧根。

`-dir` 和本地页切换都走目录校验：绝对路径、空/控制字符拒绝、已存在必须是目录、不存在就 `MkdirAll`、`os.OpenRoot`、在根内 `.vapralan-tmp` 创建/sync/关闭/删除一个 O_EXCL 写探针。暂存、合并文件、成品全在同一 root/卷内；不需要跨界发布。失败时只关闭新根句柄（`Abandon`，不清暂存），不修改 active，也不触碰旧根可能拥有的暂存。

文件操作仍只通过 root-scoped 句柄，名称先清洗为单段名；`..`/绝对路径/分隔符/设备名等明确拒绝。4 MiB 分片用 O_TRUNC 覆盖写；只有大小完全符合的 chunk 才算到齐；完成时按序流式合并并计算 SHA-256，校验一致后以无覆盖 link / O_EXCL 占位 + Root.Rename 发布。重名不覆盖，零字节可传，磁盘满映射 507。


## 一键启动整合（start，本轮新增）

`vapralan.exe start`（或 [VapraStart.cmd](../dist/VapraStart.cmd)）在同一进程创建 LAN HTTP 上传和 TCP 发送服务。默认端口仍为 18080（`-port`）与 18081（`-send-port`），`-port 0` 的实际值用于机器行/二维码。两个 listener 都成功才输出并显示同一个 Win32 浮窗；**默认不自动打开本地页或 Edge，不出现第二个窗口**。只有显式 `-open-page` 才用系统浏览器打开仅回环 `LOCAL_URL`；旧 `-no-open` 继续接受，语义仍是不打开；二者同用会报参数冲突。stdout 机器行保持 `MODE=lan`/`ROLES=upload,send`，另输出不含凭据的 `AUTO_OPEN_PAGE=false|true`。绑定、QR、防火墙、窗口任一启动失败回滚全部对象和本轮新建的防火墙规则。start 不接受 remote；只有可用 RFC1918 地址才启动。单入口仍是默认上传/远程和独立 `send`，不新增 `-mode upload|send|all`；start 的 stdout 有 `ROLES=upload,send` 和完整 URL/pair URI 行，无 `MODE=all`。默认 `vapralan.exe` 上传和 `vapralan.exe send` 独立入口的命令行/浏览器/窗口行为保持原样。

启动时分别生成独立 256-bit 上传 token 和发送 token（相同则重生成），认证路径各自校验、互不通用。start 的服务器对本地页的 mode API 返回 409 `MODE_LOCKED`；目录切换不变。仅回环+token 的 `GET /local/<token>/api/status` 给本地页轮询服务就绪/手机/目录，绝不含 token/URL。local.html 有两块双用途二维码：上传码对应 UPLOAD_URL，发送码对应 SEND_PAIR_URI，中文标签与手输回退分别显示；不能互相替代。本地页仍要求 loopback。

### 统一浮窗布局、窗口与拖拽

`sendui.RunIntegrated` 仍是纯 Go Win32/GDI（无 Electron/Node/WebView/CGO），并和独立 `send` 共享同一 `sendUI` 绘制/事件实现：

- **布局**：顶部状态条显示上传/发送就绪、仅局域网、当前手机和上传目录摘要；中段用浅色标题卡分组上传区与发送区，固定中文标签完整显示；默认二维码逻辑边长 300、四 module 静区和设备像素整数 module 缩放；发送 v1 的较密二维码在 100% 下仍为 5 像素/module。顶部有独立可见的拖拽区；底部固定操作栏是“选择文件 / 选择文件夹 / 打开管理页 / 最小化到托盘 / 退出”。`打开管理页` 用 `ShellExecuteW` 打开 `UploadInfo.LocalURL`，只接受 `http://127.0.0.1:` 或 `http://localhost:` 前缀；失败的提示不包含 token。
- **队列**：单独发送队列区可收起/展开，滚轮只滚动鼠标所在区。行显示文件名、大小、进度条、彩色状态/百分比；失败或取消显示“重试”，成功显示“SHA-256 校验通过 · 已保存：<绝对路径>”并可“复制路径”。`sendpc.Server.Updates()` 是带 1 个槽的合并非阻塞通道，在 `version.Add` 处 `changed()` 发出事件，worker 热路径不等待窗口。
- **二维码交互**：上传码可放大、复制链接，发送码可放大、复制配对文本；长 URL/token 用单行省略并保留可读控件，不撑破布局。`RenderIntegratedImage` 用同一 `paintIntegrated`/GDI 绘制到 DIB 供 gozxing 解码 100/150/200% 位图；`RenderIntegratedImageSize` 可绘制 800×1200 的上下堆叠布局（密集 v1 发送码用 gozxing TRY_HARDER+PURE_BARCODE 回退），验收分别解码两个码。它不是本地页 SVG 测试。
- **窗口**：整合窗口设为可调整大小（保留统一 send 旧窗口的固定形态），宽度 ≥1080 逻辑像素用左右两列、较窄时上下堆叠，二维码区可滚轮滚动。`WM_GETMINMAXINFO` 最小 760×630 逻辑像素；Per-Monitor-V2 DPI 感知，`WM_DPICHANGED` 调 `SetWindowPos` 重建字体。`%APPDATA%/VapraLan/window-state.json`（仅 schema/x/y/w/h，可用 `VAPRALAN_WINDOW_STATE` 验收重定向）记住正常窗口矩形；保存后按工作区和最小尺寸钳位，离线/非法 JSON 忽略，不存 token、URL 或队列。
- **托盘**：`Shell_NotifyIconW` 用 `WM_APP+1` 回调。关闭（WM_CLOSE）或最小化只隐藏窗口（隐藏状态下的 timer/更新不再 invalidate）；托盘左键双击用当前可见状态切换显示/隐藏，右键菜单有显示、打开管理页（仅整合窗口）和“退出 Vapra”。只有明确 Exit 调 DestroyWindow/退出，退出后停 HTTP 并关闭发送队列/manager。真实鼠标托盘点击仍 UNVERIFIED。
- **拖拽**：整合窗口和独立 send 窗口用纯 Go COM `IDropTarget`（`RegisterDragDrop`，`DragEnter`/`DragOver` 设效果并置 `dragActive`，`DragLeave`/`Drop` 清除），有独立拖拽区并在悬停时高亮；Drop 用 `IDataObject.GetData(CF_HDROP)` 取多文件/文件夹并释放 `STGMEDIUM`。仍保留 `DragAcceptFiles`/`WM_DROPFILES` → `DragQueryFileW` 兜底、`GetOpenFileNameW(OFN_ALLOWMULTISELECT...)` 原生多选和 `SHBrowseForFolderW`“选择文件夹”按钮。真实 Explorer 拖拽/悬停未自动验证，程序消息不算真鼠标。
- **文件夹 ZIP 任务**：`sendpc.Item.Kind` 为 `folder` 时由单个 `packingLoop` 串行调用 `internal/sendzip.Create`，在发送专用暂存目录用唯一临时名流式写 `archive/zip`，经 `Updates()` 推送“packing”状态、`ArchiveProgress` 百分比、`ArchiveBytes` 临时 ZIP 大小、`OriginalName` 原名和最终 `Name`。普通文件保持直接发送；最终 ZIP 走现有 send v1 文件路径，不改协议。目录遍历 `WalkDir` 不跟随符号链接/重解析点/目录联接，条目名用正斜杠且保留子目录、空目录、Unicode；失败有 `REPARSE_POINT_NOT_FOLLOWED`、`ARCHIVE_READ_FAILED`、`DISK_FULL`、`FILE_TOO_LARGE` 等明确错误，写坏的半包会清理。名称按 `folder.zip`→`folder(1).zip` 分配（不分大小写），手机端仍执行自己的 `name(1).ext` 不覆盖规则。发送成功后手机只把 ZIP 保存为普通文件，不自动解压。
- **ZIP 生命周期**：启动时清理 `%LOCALAPPDATA%\VapraLan\send-staging`；`Cancel` 对 queued/waiting 立即标注并删除临时 ZIP，对 packing 取消上下文、停止遍历并删除半包，对 sending 走原有取消帧后清理。成功/失败/取消/关闭会删除相应临时 ZIP（失败后的 PC 文件夹重试会从原目录重新打包；浏览器暂存压缩包清理后无原件可重试）。下一项发送不会被较早的 ZIP 打包越序：发送 worker 在原队列顺序等待当前文件夹完成后才发。
- **重绘节流**：`refresh(force)` 在 `!visible`/无窗口时先返回，不做 Snapshot/上传摘要读取或 Invalidate。可见时根据 `Snapshot.Version + UploadInfo`（Ready/URL/LocalURL/Dir/Mode/QR 是否在）签名比较；进度更新最频繁约每 110ms 一次，字节变化不能绕过时间节流；packing/done/failed/canceled/verifying/waiting/canceling 或连接/上传摘要变化立即失效。timer 为 100ms，`WM_APP+2` 仅合并唤醒，不直接做 GDI。已用单元测试覆盖 hidden 不排队、未变不重绘、新增队列状态立即重绘。
- `VapraStart.cmd` 用独立进程启动，不默认加防火墙；普通交互启动失败用原生 MessageBox，`-no-window` 只防阻塞验收，不继承 cmd 生命周期。`-no-window` 不替代产品默认浮窗；`send` 仍默认显示纯 Go 单码发送窗口。

### 本地管理页拖拽发送 API

- 仅回环、有效 token、`Origin`/`Sec-Fetch-Site` 同源校验；JSON 端点继续要求 `application/json`，原始文件端点要求 `application/octet-stream`。路由位于 `/local/{token}/api/send/file`、`/api/send/archive` 及 `/api/send/archive/{id}/{dir,file,complete,cancel}`。
- 普通文件由浏览器直接以 File/Blob body 流式 POST 到 `/api/send/file?name=...`；Go 端按 `-max-file-bytes` 流式写发送暂存，成功后 `EnqueueStagedFile`，不碰上传 Manager/保存根。
- 文件夹拖入由 JS 用 `webkitGetAsEntry()`/`FileSystemEntry.createReader()` 递归枚举；逐目录/逐文件请求把相对路径传给 Go。服务端 `validLocalArchiveRel` + `sendzip.EntryName` 拒绝绝对路径、`..`、反斜杠、控制字符等，维护条目去重，`archive/zip` 直接写同一临时 ZIP；文件 body 不整体进内存。完成时关闭 ZIP 后 `EnqueueStagedArchive` 入发送队列（`Kind=archive`）。任何传输/压缩失败、取消或超限都清理临时 ZIP 与该导入会话。
- `/local/{token}/api/status` 仅回环+token，返回 token-free 的 `sendQueue`（ID、名称、原名、状态、字节数、打包百分比、错误码/文字、手机保存名）及活动 `localImport`（名称、原始进度字节、临时 ZIP 大小、百分比）；不返回绝对源/保存路径。`local.js` 只在 `document.visibilityState==='visible'` 时启动/保留 1s 轮询，隐藏时清除 timer，重新可见才恢复。
- 浏览器回退：支持时拖拽文件夹递归读取，不支持或权限被拒、文件过大、上传失败、用户点“取消导入”时给出明确提示并建议 PC 浮窗拖拽或“选择文件夹”。`webkitdirectory` 文件选择器不暴露完全空目录（可在拖拽 FileSystem API 中保留），文档已注明；所有临时 ZIP 在取消/失败时删除。
### 防火墙命名与只添加

上传规则名仍 `Vapra LAN TCP <port>`；发送规则改为 distinct `Vapra LAN Send TCP <port>`。`AddAllowRules` 先探测同名规则：符合 private/domain 就保留，不符合则报告不改；缺失才用 netsh 添加并记录。添加后任一步失败只删除本轮确实创建的规则（通过 `RemoveRulesAddedThisRun`），旧规则绝不自动删。start 的 `-allow-firewall` 使用两实际端口，管理员才可成功；非管理员返回错误并回滚服务，自动验收为 SKIP。`allow-send-firewall.cmd` 用正确发送名，旧脚本不删除上传规则；`allow-all-firewall.cmd` 只加本次成功的两条。脚本通过 `vapralan.exe firewall` 的同一路径，不绕过命名/清理逻辑。当前网络配置文件是 Public 时，private/domain 规则不生效、手机无法上传；`windiag.Format`（独立上传与 start 共用）、`send` 诊断及防火墙添加的错误/确认提示必须明确说明，并提示用户到 Windows“设置 > 网络和 Internet > 当前 Wi-Fi 属性”中改为“专用”。程序不会自动添加 Public 规则；未来若支持 Public 规则，必须同时用 `RemoteAddress` 限定 RFC1918 网段并在文档中说明风险，不能只把 profile 扩成 Public。

## 性能观测和已采用优化

- 访问日志保留旧字段并追加 UTC `started_at`/`ended_at`；route 仍是去 token 模板。页面 load 后同源 JS 使用 Navigation Timing 上报数字到 `POST /u/<token>/api/perf`（本地页 `/local/<token>/api/perf`，后者只回环）。该端点需有效 token 和 JSON、最大 body 512 字节、有限非负毫秒，每源 10 秒滑窗 12 条、进程内 128 条满则覆盖的最旧环形缓冲；仅在内存并写脱敏 pageperf 日志，无落盘、无 URL/token。remote 页面不发送性能数据。页面 GET 在预渲染后尽早 flush，不持上传锁；HTML 仍极小、无内联脚本/样式、同源资源与 data favicon，CSP 未放宽。
- HTTP LAN 每会话支持通过初始化响应的 `chunkSize` 协商（`Manager.InitializeWithChunkSize` / `-upload-chunk-size`），客户端以响应为权威切 Blob/恢复，remote 仍固定 4 MiB。干净 A/B 中 4 MiB（13,378 ms）快于 8 MiB（18,847 ms）和 16 MiB（17,409 ms），所以默认仍 4 MiB；报告给数字。上传 PutChunk 用 1 MiB 缓冲写，合并 buffer 从 32 KiB 变 1 MiB；不每片 fsync，只在合并完的摘要核对后发布前最终 Sync。仍 O_TRUNC、顺序 SHA、大小核对、最终摘要/重名原子发布。失败不留成品。页面每片后的进度渲染合并到 animation frame，最终/错误/重试立即。
- TCP 保持 v1/4 MiB，无逐片 ACK（TCP 窗口自然 pipeline），因此不加协议窗口。`sendpc` 继续保持 TCP_NODELAY 和固定 4 MiB 读缓冲区，增加 `-send-sndbuf-bytes`：默认 0=OS 自动，4 MiB 仅实测对照；用 SO_SNDBUF 查询并记录内核接受值。进度/速率用单调时间和 attempt 开始/结束，UI 显示实时 MB/s、总耗时、阶段；不拿整体平均冒充。
- Android 侧本次改真实 UI/状态：ReceivedItem 用 System.nanoTime 保存开始/结束、采样和 rate，Activity 250ms 更新实时 MB/s/总耗时/当前阶段，Completion 冻结；失败包含 host:port/网络类型和下一步，Service 用 ConnectivityManager 报告 Wi-Fi/以太网/VPN/移动网络，新增普通 ACCESS_NETWORK_STATE 权限。接收数据路径仍 1MiB BufferedOutputStream、只在 file_end flush；JVM 基准显示临时写与发布复制的吞吐，供判断是否必要，不伪称真机。后续潜在网络优化只有在实测下采用。

## 远程中继协议

`vapralan.exe relay` 是独立的 TLS 监听子命令（`internal/relaycli` 包装 `internal/remote.Relay`）。它要求 `-tls-cert`/`-tls-key`，或本机模拟显式传 `-dev-cert-out <目录>` 生成自签证书；没有证书就不监听，不提供明文模式。`-listen` 默认本机回环，公开部署需显式选择监听地址和受信任域名证书。

中继固定路由：

- `GET`/`HEAD /healthz`：纯文本 `ok`。
- `GET /remote/<room>`：内嵌远程浏览器页面；`/remote/assets/app.css|app.js|remote-client.js` 是固定内嵌资源。
- `GET /agent?room=<64hex>`：PC 端 WSS 注册（唯一 agent）。
- `GET /remote-ws?room=<64hex>`：手机浏览器 WSS（每个房间一个连接）。

房间 ID = SHA-256("vapralan-remote-room-v1\x00" + token) 的 hex；链接路径包含它，token 只在 `#token=...` 片段。浏览器不会把片段发给中继。中继在两端都连上后发送不可解析的控制文本 `vapralan-relay-ready-v1`，随后只转发二进制消息并记录消息数、连接元数据；它不解释握手/记录 Content、不保存内容、不写文件。目录/读取/转发日志不包含 token 或文件字节。每房间同一时刻只接一个手机；手机断开时关闭房间，PC agent 自动重连。

### 端到端加密

两端（Go PC agent 和浏览器 WebCrypto）在 RELAY ready 后互换 166 字节握手：魔数、角色、room、临时 P-256 公钥、随机 nonce、HMAC-SHA256 标签。标签用本次 token 作 HMAC key，覆盖握手标签、角色、room、公钥、nonce，因此不含 token 的中继不能伪造任一端。P-256 ECDH 共享秘密与按角色排序的完整握手 transcript 的 SHA-256 作为 salt，HKDF-SHA256 派生 64 字节；按角色分方向使用两把 AES-256-GCM key。

每个方向序号从 0 开始，记录是 `seq(8 big-endian) || AES-GCM(key, nonce=zero4||seq8, plaintext, AAD="vapralan-remote-record-v1")`。接收方要求序号严格递增，重放/乱序/被篡改的密文直接断开。握手是公钥与认证标签，文件数据只在加密记录里；中继看到的是这些不透明二进制 WebSocket 消息。外层 WSS/TLS 负责到中继的传输加密，端到端记录层保证中继不可读。

### 远程应用层与浏览器

解密后的应用消息有两种：JSON 控制（init/status/complete，字段 name、size、uploadId、sha256）、分片消息（4 字节头长 + JSON 元数据 + 原始分片）。PC 端调用同一个 `upload.Manager`，复用 token 认证后的会话、文件名清洗、重名规则、大小/空间/SHA 检查；控制请求经严格字段解码，路径字段同样拒绝。错误带稳定 code/message/details/status。4 MiB 分片在浏览器里 `Blob.slice`→增量 SHA-256→WebCrypto AES-GCM→WSS。`app.js` 通过 `window.VapraRemoteTransport` 把合成 API 路径映射到这些加密 RPC，普通 LAN 路径仍使用 fetch。

远程页面由中继的静态页面提供，读取 URL 查询中的 max/chunk 和片段中的 token。`remote-client.js` 计算 room 校验、生成临时 ECDH key、认证握手、收发有序 AES-GCM 记录，并按协议驱动与 LAN 相同的上传 UI。断线时 pending RPC 被拒绝，PC 端/浏览器会重连；由于浏览器本地摘要状态不跨页面重载保存，不承诺重载后远程续传。连接失败/证书不受信/中继忙/缺少 WebCrypto 会显示明确状态。

## PC → 手机 APP 局域网发送（新增）

`vapralan.exe send [选项] [文件...]` 是独立子命令，不启动 HTTP 上传/remote relay。`-send-port` 默认 18081；`-send-port 0` 仅测试由系统选端口；`-max-file-bytes` 默认 16 GiB；`-lan-ip` 选择 RFC1918 地址；`-allow-firewall` 为当前 port 加 private/domain 入站规则；`-send-file` 可重复、也可用位置参数预装队列。发送服务仅用 `net.Listen("tcp4", "0.0.0.0:<send-port>")`，accept 后第一件事按 `netguard.SourceIPv4/AllowedSource` 检查来源，只接受 RFC1918/回环；其他来源在解析协议前关闭并记脱敏事件。明文 TCP 仅限局域网，不存在公网发送路径。

启动时生成 256 bit token，构建 pairing URI：`vapralan://pair?v=1&host=<RFC1918 IP>&port=<port>&token=<token>&name=<PC 名>`（URL 转义），并生成二维码。stdout 打印 `SEND_PAIR_URI=`、`SEND_HOST=`、`SEND_PORT=` 和终端二维码（配对数据）；stderr 日志不出现 token。`sendpc.ParsePairURI` 用于校验。

### 协议

TCP 长连接，v1。每帧为 4 字节大端长度 N（2 ≤ N ≤ 4 MiB+64 KiB），随后 1 字节 kind + N-1 字节 body：kind=1 是 UTF-8 JSON 控制帧（≤64 KiB）；kind=2 是分片 body：4 字节大端 JSON 头长度 + 分片 JSON `{type:chunk,id,index,length}` + 原始数据（1..4 MiB）。接收方在分配/读取前检查长度；控制 JSON 的 type/字段/版本/ID/尺寸逐一校验。

- 手机先发 `{type:hello,v:1,token,device}`；PC 常量时间比 token，再检查是否已有 active phone；错误/空 token → `TOKEN_INVALID`，有手机 → `PHONE_BUSY`。正确→`hello_ok`（v、PC name、chunkSize、maxFileBytes）。每个 phone 的 hello 有 15 秒超时。
- 发送方（PC）串行发 `file_begin{id,name,size}` → 4 MiB 分片 → `file_end{id,sha256}`；手机流式写自己的临时文件并增量 SHA-256，通过所有尺寸/序号检查且摘要一致才 `file_ack{id,savedName,savedPath,size,sha256}`。PC 再次比较 ack 的 size/sha 并确认 savedName 符合 filename.Sanitize 才 done。摘要不符必须删临时文件并回 `error CHECKSUM_MISMATCH`，绝不发布半文件。
- 其他控制：`cancel`（任一端，带 id/reason）/`cancel_ack`、`error{id,code,message}`、`retry{id}`（手机请求 PC 重发失败件）、`heartbeat`/`heartbeat_ack`。空闲每 5 秒 heartbeat，读取时有 60 秒空闲超时；只要心跳/任何帧在继续就不误断。失败件不阻塞后续队列；手机 cancel/PC cancel 只在接收阶段有效，开始校验/发布后不取消已定成。
- PC worker 是唯一队列调度者。一个文件在 attempt 时固定 id/大小/摘要；`Done`/`Failed`/`Canceled`/`Waiting` 状态在 s.mu 下更新。断线时当前 attempt 的发送/等待立即失败为 Waiting，手机端删除当前临时，重连后 PC 从文件开头重发当前项；之前的 Done 保留。同 token 可自动重连，换 token 必须重扫码。一个时刻只接受一个手机连接。
- `maximum working set`：PC 用固定 4 MiB buffer 流式读/哈希/写；手机构建临时文件也固定帧缓冲（≤4.26 MiB）。真实 exe 的 1 GiB 自动验收测到 PC ~29 MiB、Go 模拟手机进程 ~47 MiB（门限 128 MiB）。
- 手机端 `Pairing.sanitizeFileName` 镜像 `internal/filename.Sanitize`（去 Unicode 控制/双向格式符，拒绝 `/\`、`..`、盘符、Windows 保留名，保留普通 Unicode，限制 UTF-16 长度），重名序列 `name(1).ext`。PC 与手机均不检查 MIME、不转码、不解析、不执行。

### PC 浮窗与托盘的纯 Go Win32 实现

`internal/sendui`（仅 Windows）直接通过 `user32/gdi32/shell32/comdlg32/kernel32/ole32` 的 Win32/COM 调用，无 Electron/Node/WebView/CGO。启动后 `LockOSThread`，消息循环/绘制与两个入口共享：

- 自绘双缓冲 GDI：上传/发送二维码（qrcode 模块逐块 FillRect）、标签、状态、队列、进度条、操作按钮和滚动提示。整合窗口布局见上节；独立 `send` 仍使用原来的固定单码发送窗口。点击区域由最近一次绘制保存，可做取消/重试/放大/复制/管理页/托盘/队列折叠；复制用 CF_UNICODETEXT，核心函数保留原文本。
- `DragAcceptFiles(hwnd,true)` + `WM_DROPFILES` → `DragQueryFileW` 多文件 → `EnqueuePaths`；整合窗口另注册 COM `IDropTarget` 做悬停高亮（见上节）。`选择文件` 按钮用 `GetOpenFileNameW(OFN_ALLOWMULTISELECT|EXPLORER|FILEMUSTEXIST...)` 原生多选对话框回退。真实 Explorer 拖拽仍未自动验证（UNVERIFIED）。
- 通知区域：`Shell_NotifyIconW` 用 `NIM_ADD` 添加图标（`WM_APP+1` 回调）。WM_CLOSE/最小化隐藏窗口（网络服务继续）；左键双击切显示/隐藏，右键 `TrackPopupMenu` 含显示、打开管理页（仅整合）和明确的退出。只有 Exit 才 DestroyWindow；无托盘时关闭直接销毁。窗口可调整大小的形态和几何持久化仅用于整合窗口；`WM_GETMINMAXINFO`、`WM_DPICHANGED` 与 `VAPRALAN_WINDOW_STATE` 验证重定向如上节。真实鼠标右键菜单动作未自动化。
- 刷新/更新：`refresh(force)` 统一从 `Snapshot()` + 上传摘要构造签名，hidden 先返回；可见时仅在签名变化、超过 ~110ms 节流或终止性状态时 Invalidate。`sendpc.Server.Updates()` 的 1 槽通道由 UI 线程外 goroutine 转成 `PostMessage(WM_APP+2)`，合并唤醒，不在 worker 内调用 GDI。100ms timer 只负责采样，不无条件失效。`stateUpdateCount` 只用于单测证明 hidden/未变不重绘。
- 发送/整合窗口显示 token 是配对数据，不是日志/报告。截图不进入验收报告，避免泄 token。`-no-window` 仅用于自动验收/排障，不含浮窗；正常用户路径默认浮窗。默认仅上传入口仍无窗口，独立 `send` 与 `start` 的窗口均可以托盘隐藏。

### Android 接收工程设计

`android/` 是独立 Kotlin/Gradle 工程：applicationId `com.vapralan.receiver`，minSdk 26，compile/target 35，Gradle wrapper 8.9 + AGP 8.7.3 + Kotlin 2.0.21。主要源：

- `Pairing.kt`：纯 JVM 的 URI 解码/严格 RFC1918 IPv4 检查/文件名与重名规则；`Wire.kt`：与 Go 完全相同的帧读取（单个 ≤4.26 MiB 复用 buffer）、JSON 写入与长度校验；`ProtocolTest` 7 项 JVM 单测。
- `ReceiverService.kt`：前台服务（manifest 明确 `android:foregroundServiceType="dataSync"` + `FOREGROUND_SERVICE_DATA_SYNC`；startForeground 用 dataSync 类型），通知渠道/进度、Android 13+ POST_NOTIFICATIONS。单个 `ReceiverWorker` 线程：Socket 只 dial 配置的 RFC1918 PC port，10 s 握手超时，90 s 读超时，5 s heartbeat；自动重连（TOKEN_INVALID 时停并提示重新扫码）、当前临时清理、重新接收当前件。
- `DownloadStore.kt`：Android 10+ 先写 cache 临时文件，摘要验证后以 MediaStore Downloads `IS_PENDING=1` 插入、流式复制、置 `IS_PENDING=0`；失败删 MediaStore 条目；重名按 MediaStore 当前 display name 选择；API 26–28 用公开 Downloads 目录的 temp 文件 + rename，并扫描媒体；显示/回执保存绝对公网路径 `.../Download/VapraLan/<name>`（MediaStore 情况是逻辑公共路径，不是普通文件 API 可访问路径）。
- `ReceiverState.kt`：线程安全快照（连接状态、队列/进度/实际保存名/路径/SHA/错误）；Activity 250 ms polling 更新 UI。
- `MainActivity.kt`：引导文案、扫码（ZXing embedded）、手动 host/port/token 回退、连接/停止、权限请求、可选悬浮窗开关、队列进度、每文件取消/重试；使用 AppCompat 主题、原生 Views，无 WebView/Flutter/ReactNative。
- `ReceiverService` 可选 `TYPE_APPLICATION_OVERLAY` TextView 只显示连接/进度（不是拖拽目标）；`Settings.canDrawOverlays` 未授权不影响接收。Android 8–9 在连接前请求 READ/WRITE_EXTERNAL_STORAGE；Android 10+ 不需存储权限。所有权限、App 引导/失败提示与前台服务类型均在 manifest/源码中明确。

构建用临时 JDK 21.0.13.1+2、Android cmdline-tools 17093898、platform-tools 37.0.3、platform android-35、build-tools 35.0.0 与 34.0.0（AGP 自动拉取）和 Gradle 8.9；详见 `docs/send-report.md` 和 `android/README.md`。生成 debug APK（非发布签名）到 `dist/VapraReceiver-debug.apk`；真机安装/扫码/权限/悬浮窗/后台/真实 1GiB 都是 UNVERIFIED。
### iOS 接收工程设计（ios/，本轮）

`ios/` 是独立 SwiftUI 工程 `VapraReceiver.xcodeproj`（app target `VapraReceiver` + `VapraReceiverTests`），最低 iOS 15、仅 iPhone，Bundle ID `com.vapralan.receiver.ios`。没有 CocoaPods/SPM 第三方包。语义与 Android 接收端对等，并只保留 PC → iPhone 单向接收；iPhone 浏览器网页上传继续用现有页面，不改。

- `Pairing.swift`：严格 `vapralan://pair?v=1...` 解析/百分号解码、RFC1918 IPv4 字面量（拒绝公网/回环/100.64/链路本地/IPv6/DNS/前导零）、手动输入；`sanitizeFileName` 按 Go `filename.Sanitize`（去 C0/C1 与指定 bidi 控制，拒绝路径/非法字符/保留设备名/尾随点空格，UTF-16 ≤255，保留 Unicode）；候选名 `name(1).ext`，`.env` 无扩展类似 Android。
- `Wire.swift`：v1 帧解码在读取 body 前检查 4 字节大端长度（2..4 MiB+64 KiB）；kind=1 JSON≤64 KiB，kind=2 头长/元数据/chunk index/payload length 严格校验；`WireFrameDecoder` 增量重组并用 `finish()` 拒绝 EOF 截断帧。`SHA256Accumulator` 是 CryptoKit 增量 SHA-256 的独立可单测封装。
- `ReceiverEngine.swift`：`NWConnection` 只主动 dial `Pairing` 已校验的 host:port（不监听/不做 DNS），`NWParameters.tcp` 开 noDelay/keepalive/10s connectionTimeout；连接成功发 `hello{v:1,token,device}`，校验 `hello_ok{v:1,chunkSize:4194304,maxFileBytes}`。`TOKEN_INVALID`/`VERSION_UNSUPPORTED` 终止并提示重新扫码；其他断线 1→2→4→8s 封顶最多 5 次自动重试，用户可“重试连接”重新开始。接收心跳每 5 秒，90 秒无数据/失败视为断线。
- 流式文件：`file_begin` → 校验 ID/文件名/大小 → 在 `temporaryDirectory/vapralan-receive` 创建私有 `.part` 并写文件句柄 + 增量 SHA-256；逐片校验序号/期望长度（min(4 MiB, size-received)），失败删临时并回 `error`（`CHUNK_INVALID`/`WRITE_FAILED` 等）。`file_end` 校验 size 和 64 hex SHA-256，不一致回 `CHECKSUM_MISMATCH` 并删临时；一致后 `FileManager.moveItem` 同容器原子改名到 `Documents/VapraLan`，重名顺序 `name(n).ext` 绝不覆盖；`file_ack` 回实际 savedName/savedPath/size/sha256。`cancel`（两侧）/cancel_ack、`retry`、`error`、heartbeat 均有状态路径；ignore 集合适配 PC 在 error 后仍发的 chunk；完成 ack 缓存在同会话重连时可重发；断线当前件发 waiting 并重连重收。
- `ReceiverViewModel`：`ObservableObject` 把引擎事件派发到主线程；SwiftUI 显示中文连接状态/网络类型、PC 名 host:port、扫码/手动输入、队列进度色、失败码/下一步、取消/重试，完成显示完整保存名、绝对路径、SHA-256 校验一致结论和摘要，支持复制路径。AVFoundation 扫码在 `QRScannerView.swift`（只认 QR，权限拒绝有手动输入/设置提示），并注册 `vapralan` URL scheme。
- `Info.plist` 只有 `NSCameraUsageDescription`、`NSLocalNetworkUsageDescription`、vapralan URL scheme、`UIFileSharingEnabled=YES`、`LSSupportsOpeningDocumentsInPlace=YES`；Paths 说明 Files App→我的 iPhone→Vapra Receiver→VapraLan。iOS 不能写公共 Downloads。不申请后台/通知/照片/定位权限；前台/锁屏/切 App 挂起风险、需保持点亮屏幕、退回前台再重试在 UI/docs 明示。
- **验证边界**：17 个 XCTest 方法（配对/RFC1918/文件名/重名、帧/最大帧/截断/元数据、SHA-256 向量）在 `VapraReceiverTests`；macOS GitHub Actions workflow 用 `macos-latest`、动态选 iPhone Simulator、`xcodebuild test CODE_SIGNING_ALLOWED=NO`。当前 Windows 无 Xcode：本地编译/XCTest=BLOCKED，workflow 也尚未在 GitHub 运行；真机安装/签名/扫码/权限/前后台/真实1GiB=UNVERIFIED；未生成 IPA。只在 mac 用户自备 Apple 证书后可签真机（仓库不含签名 secrets）。

## 连接诊断、日志与防火墙

- 默认固定端口 18080，`-port` 仅显式覆盖；`-allow-firewall` 只在管理员运行时添加当前端口 private/domain 入站规则；程序本身不修改网络配置。
- 启动诊断仍只读 Windows 网络配置、防火墙、适配器、规则、默认路由、候选/忽略地址。目录切换/模式事件可写 stderr 元数据；访问日志 `access remote=... method=... route=... status=... duration_ms=...` 的 route 是去 token 模板。远程 agent/中继日志只记状态/房间前缀/计数，不记 token、密钥或文件内容。
- `/healthz` 在 LAN 模式仍是无 token 的 RFC1918/回环健康检查；远程模式非回环连接在 listener 层关闭，只有回环可用于本地诊断。

## 依赖与测试

运行时依赖 Go 标准库、`skip2/go-qrcode`、`golang.org/x/sys` 和纯 Go 的 `github.com/coder/websocket`。iOS 仅使用系统 SwiftUI/UIKit、Network.framework、AVFoundation、CryptoKit，无第三方依赖；GitHub 打包脚本只用 PowerShell/.NET 与 Go。测试专用依赖是纯 Go 的 gozxing、chromedp；浏览器测试用 `browser` build tag 隔离，普通测试不启动 Edge。产品构建/常规测试为 `CGO_ENABLED=0`，`go test -race` 仅为该命令临时启用获准的 C 编译器。

新增测试覆盖：浮窗状态保存/工作区钳位、窄布局 800×1200 GDI 二维码解码、hidden/无变化不重绘与终止状态立即重绘、默认 start 仅一个可见顶层窗口且 3 秒无浏览器/rundll32 子进程、
窗口/几何/启动策略；Manager 切换根后旧 session 继续原根、新文件落新根、每根暂存；目录校验成功创建/失败拒绝（包括模拟不可写）、本地 API 与同源/回环限制、请求携带路径字段拒绝；真实 TLS 中继上的 Go 手机等价握手+多分片+校验失败重试、错误 token 拒绝、明文 HTTP 被拒、中继日志不含内容/token、不可达明确失败；真实 Edge 的远程 WebCrypto 多分片上传和本地页保存目录/模式 UI；旧 LAN 全部 HTTP/browser 回归。
