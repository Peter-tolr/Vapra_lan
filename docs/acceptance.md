# 验收记录

> **当前基线（2026-12-24，PC 浮窗 UI/性能、iOS 工程与 GitHub 发布准备轮）：** `vapralan.exe start` 现在默认只显示统一浮窗，不自动启动浏览器；显式 `-open-page` 才打开本地页。新增 UI 分区/折叠队列/底部操作栏/托盘双击/可调整堆叠布局/几何记忆/COM 拖拽高亮、状态签名重绘节流、原生 Swift iOS 接收工程和发布脚本。后续补充 PC 浮窗/本地管理页拖拽区与文件夹流式 ZIP：普通文件不打包直接发送，文件夹流式打包为 ZIP（含目录/空目录/Unicode，默认不跟随链接/重解析点）、临时包清理、本地页回环同源 API。最终 [acceptance-results.md](acceptance-results.md)/[.json](acceptance-results.json) 为 **29 PASS / 0 FAIL / 1 SKIP / 11 UNVERIFIED**，exe SHA-256 `33bf3e7702013951b8b6dea8b409d05a4ebdbabc7299ac9b3aa522dcf0ff879d`（16,961,024 字节），APK 仍 `1e4e256bda5b051e13785dc85a9dba9ecf98c90272807568ecbeb26d2718c061`（未改动）。SKIP 是非管理员防火墙未执行；UNVERIFIED 为真机/真实鼠标项。iOS 本机模拟器构建/XCTest 与真机 IPA 为 BLOCKED，没有伪造；完整证据见 [pc-ui-release-report.md](pc-ui-release-report.md) 和 [ios/README.md](../ios/README.md)。

> **前一轮基线（2026-12-23）：** 在保留默认 LAN 上传、保存目录切换和可选远程 TLS/WSS 中继的基础上，新增**局域网 PC → 手机 APP 发送**（`vapralan.exe send`、纯 Go Win32 浮窗/托盘、Android `Vapra Receiver`）。最新真实 exe 自动验收为 **24 PASS / 0 FAIL / 0 SKIP / 9 UNVERIFIED**（原 22 项全保留 + 2 项 send 真实 exe 检查）；Android 工程已用临时 JDK/SDK/Gradle 构建出 debug APK，JVM 单测 7 项通过。本轮实现/构建/测试/限制见 [send-report.md](send-report.md) 和文末“PC → 手机 APP 局域网发送验收”；前轮见 [optimization-report.md](optimization-report.md)。第一轮记录中的“无信令、仅局域网 HTTP、不转发公网”等是当时范围；当前约束以 [AGENTS.md](../AGENTS.md) 和 [architecture.md](architecture.md) 为准。

## 环境和可复现性

- 平台：Windows 11 AMD64，系统未安装 Go，也没有 gcc。
- Go：从 `https://go.dev/dl/?mode=json` 选择稳定版 `go1.27.5`，下载 `https://go.dev/dl/go1.27.5.windows-amd64.zip`。发布记录给出的 SHA-256 与 `Get-FileHash` 实测一致：`d32fac0b088b92c35df5c230fd5e8a71f3b68c5196c5c53dd349cbcb989e1847`。解压到仓库外临时目录，只给执行命令的进程加 PATH，没有写系统/用户环境变量。
- 仅 race 用的 C 编译器：系统 `gcc` 不可用后，从 WinLibs 的 GitHub 发布取得 `winlibs-x86_64-posix-seh-gcc-16.2.0-mingw-w64ucrt-14.0.0-r3.zip`，来源 `https://github.com/brechtsanders/winlibs_mingw/releases/download/16.2.0posix-23.1.3-14.0.0-ucrt-r3/winlibs-x86_64-posix-seh-gcc-16.2.0-mingw-w64ucrt-14.0.0-r3.zip`，GitHub 发布 API 的 SHA-256 与实测均为 `3c69305081e4a647144339a936244fcf7d3d9e558319e1ad7be2cd2886d4b6a1`。它只在 `go test -race` 进程 PATH 中出现；产品源码不导入 C，产品构建和常规测试为 `CGO_ENABLED=0`。
- 依赖固定并 vendor：`skip2/go-qrcode`、`makiuchi-d/gozxing`、`chromedp`、`golang.org/x/sys`、`github.com/coder/websocket v1.8.17` 及它们的纯 Go 传递依赖。没有 Node 或 CGO 第三方依赖。

## 本次故障定位（先取证再修复）

1. 加入脱敏访问日志后，在用户报告的端口 64070 启动真实 exe。启动时自动打开本地页，日志只出现 3 条回环请求：`127.0.0.1` 的本地页、CSS，以及浏览器额外发起的 `/favicon.ico` 404。
2. 用户用手机实际尝试后，访问日志没有任何新增行，尤其没有来源为手机的 `/u/{token}` 请求。**因此确认：手机请求没有到达 Vapra 服务端，问题不在上传页的 JS/CSS、CSP 或页面渲染耗时。** `健康检查` 在本次修复前尚不存在；日志已足以做这一段分流。
3. 当时的只读系统状态：WLAN（Xiaomi_2E88，192.168.31.196/24）网络配置文件为 **Public（公用）**；唯一活动适配器是物理 WLAN，没有 VPN/虚拟网卡；Windows 防火墙 Public 已启用、Private/Domain 关闭；没有名称含 Vapra LAN 的规则，也没有找到针对 vapralan.exe 的入站放行；当前会话不是管理员。结论是网络入口层问题，最可能由 Windows Public 防火墙拦截；AP 隔离或手机 VPN 仍不能仅凭主机日志完全排除，需改完网络配置后用真机复测。若之后把受信任 Wi-Fi 改为 Private，因其 Private 防火墙目前关闭，建议同时启用 Private 防火墙，并依靠刚添加的端口规则放行，避免其它入站暴露。
4. 已修复入口体验和页面侧可诊断性：默认 18080、`/healthz`、启动网络/防火墙诊断（只读）、显式 `-allow-firewall`（仅 private,domain）、访问日志、HEAD、data URI favicon 和 no-JS 回退。由于当前会话无管理员权限，**未在本机实际添加防火墙规则**；该项验证到命令构造/管理员缺失提示与检测结果，真实规则生效和真机打开仍需用户以管理员执行并复测，不能记为已通过。

## T0–T5 任务验收

| 任务 | 结果 | 程序化证据 |
| --- | --- | --- |
| T0 起步 | PASS（第一轮历史） | 先 `git init`；`AGENTS.md` 和 `docs/architecture.md` 存在，必需的启动/测试命令、目录、端口、token、禁止事项与“无信令、仅局域网 HTTP、不转发公网、不解析”检查通过（本轮已显式替换为可选加密中继范围）；Go 官方下载 SHA-256 匹配。 |
| T1 基础 | PASS | `internal/config`、`netguard`、`token`、`qr` 的单元测试通过；默认端口 18080，主地址跳过 VPN/虚拟网卡；矩阵输出用 gozxing 解码为原 URL，SVG 矩形还原和终端字符还原为同一矩阵；可构建独立 exe。 |
| T2 传输与存储 | PASS | `internal/upload`、`server` 测试覆盖 Content-Length 缺失/不等/短读不计数、截断覆盖、缺片、缺省 token、目录穿越、绝对路径、磁盘满 mock、占位失败清理、重名不覆盖、并发完成；新增 `/healthz`、HEAD 无 body、Content-Length、favicon data URI、访问日志无 token、虚拟网卡 URL 排除。符号链接权限测试见下方 SKIP。 |
| T3 页面 | PASS（第一轮 4 个；本轮后共 6 个，见文末） | Edge 的 `go test -tags=browser ./...`：第一轮 4 个浏览器测试。390 px 宽无横向溢出、无内联脚本/样式/外联资源、CSS 实际生效、data favicon、无 404/favicon 请求、无 JS 时仍显示选择标签和明确提示；本地页内联 SVG 存在。 |
| T4 合并与恢复 | PASS | 真实浏览器多文件（含 4 MiB+137 字节和零字节）上传后客户端/服务端摘要一致；模拟 1 号分片网络失败后自动重试按钮可见，恢复事件后从服务端状态续传成功，`digestIncluded` 未重复计入、摘要一致。完成回执同摘要幂等、异摘要 409 由服务端测试覆盖。 |
| T5 总验收 | PASS（第一轮记录；最新 24 PASS 见文末） | 真实复制到隔离目录的 exe 运行 `cmd/acceptance`：19 PASS、0 FAIL、0 SKIP、3 条真机 UNVERIFIED。新增 1 秒首字节/完整加载、`/healthz`、静态资源/HEAD/favicon 和只读 Windows 诊断检查。完整证据见 [acceptance-results.md](acceptance-results.md) / [acceptance-results.json](acceptance-results.json)。 |

## 最终门禁

以下均在最终代码和 vendor 上运行成功：

| 命令 | 结果 |
| --- | --- |
| `CGO_ENABLED=0 go test ./...` | PASS；常规测试不启动 Edge，各包约 1–2 秒。 |
| `CGO_ENABLED=0 go test -tags=browser ./...` | PASS；内部 server 包约 15 秒，运行 4 个原回归 + 远程 WebCrypto 多分片 + 本地页目录/模式 UI，共 6 个浏览器测试。 |
| `CGO_ENABLED=0 go test -tags=testfaults ./...` | PASS；只有此标签构建编译故障注入。 |
| `CGO_ENABLED=0 go vet ./...` | PASS。 |
| `gofmt -l .` | PASS；最终无任何输出（vendor 内上游 Go 文件的格式也已规范化，未改语义）。 |
| `go test -race ./...` | PASS；仅该命令用临时 MinGW 设置 `CGO_ENABLED=1` 和 `CC=gcc`，包含 remote/server 新测试。 |
| `go mod verify` | PASS（all modules verified）。 |
| `CGO_ENABLED=0 go run ./cmd/acceptance -binary dist/vapralan.exe -large 1GiB` | PASS（当前）；**24 PASS / 0 FAIL / 0 SKIP / 9 UNVERIFIED**；1 GiB 上传阶段 16,735 ms、峰值工作集 61 MiB。 |

自动验收程序把实际 token 只保存在内存中，先对每条结果脱敏，再在写出 Markdown/JSON 前检查全文；发现未脱敏 token 会拒绝写报告。报告中不含 token，也不含带 token 的 URL。

## 产品验收标准逐项映射

| 原验收项 | 自动化结果 | 证据 / 边界 |
| --- | --- | --- |
| 1. 同一 /24 手机扫码 5 秒内打开 | PASS（自动等效）；真实手机 **未验证** | 环境有 WLAN RFC1918 地址。内联 SVG 经 gozxing 解码等于 `UPLOAD_URL`；从该 URL 取得无重定向 HTTP 200 页面，本轮 TTFB 2 ms、完整 2 ms（新门限 1000 ms，仍满足原 5000 ms）。未使用回环或公网地址冒充。真实相机/Wi-Fi 由人工确认。 |
| 2. 上传 1 GB，落盘后 SHA-256 一致 | PASS | `large_1gib_sha256`：1,073,741,824 字节，256 片；源、complete 响应、落盘文件 SHA-256 均为 `c52ec5909cf37954fcd4e87088cada701e0839d2411598de495f1333373a9d0a`，上传阶段耗时 12,627 ms。`GetProcessMemoryInfo` 峰值工作集 60 MiB（门限 128 MiB）。 |
| 3. 同名第二次 `name(1).ext`，不覆盖 | PASS | 两次真实上传得到 `duplicate.acceptance.bin` 和 `duplicate.acceptance(1).bin`，读取旧文件仍是第一次字节。 |
| 4. 无 token / 错 token 403 | PASS | `GET /u/` 与 `POST /u/<wrong>/api/uploads` 都是 403 `TOKEN_INVALID`，错误结构统一。 |
| 5. `../` / 绝对路径不能写到目录外 | PASS（符号链接项 SKIP） | 相对、反斜杠和绝对名初始化均 400 `PATH_TRAVERSAL`，目录外目标不存在。符号链接创建测试因 Windows 当前进程无“创建符号链接”权限被 Go 明确标 SKIP（`A required privilege is not held by the client`），没有算 PASS；目录外防护由 `..`、绝对路径及 root-scoped 句柄测试覆盖。 |
| 6. 手机切后台后续传/重试成功 | PASS（自动等效）；真实手机 **未验证** | Edge 自动化阻断索引 1 的网络，失败状态仍保留 `digestIncluded=[0,1]` 与 `nextChunk=1`；恢复事件后从服务端状态续传成功、摘要一致且 `checksumResets=0`。没有真实手机切后台测试。 |
| 7. 终端和本地页有二维码；完成显示保存路径 | PASS | 单元测试断言终端字符还原与内联 SVG 使用同一矩阵；本地页真实 SVG 解码通过。Edge 测试检查保存路径等于回执路径、显示“SHA-256 校验一致”和完成汇总。没有 OCR 终端字符。 |

## 本次连接修复的验收

| 项目 | 结果 | 证据 / 边界 |
| --- | --- | --- |
| 访问日志和状态分流 | PASS | 真实手机尝试前日志只有 3 条回环请求；尝试后没有新增行。日志格式断言含 `remote`、`method`、去 token 的 `route`、`status`、`duration_ms`，测试确认不含 token。 |
| 默认固定端口 18080 | PASS | config 默认值测试；真实 exe 在默认端口监听 `0.0.0.0:18080`。端口占用提示由显式二次启动验证，失败不改选。 |
| `/healthz` | PASS | 只允许 RFC1918/回环来源、不要求 token，响应严格 `ok\n` 且为 `text/plain`；公网/CGNAT/IPv6 来源 403 的 handler 测试通过。 |
| 静态资源/HEAD/无外部请求 | PASS | 真实 exe 页面、CSS、JS 都 200 且 Content-Length 等于 body；HEAD 200、无 body、头与 GET 相同；页面只有 data favicon，无 `/favicon.ico` 请求；浏览器日志无 404。 |
| CSP/小页面/无 JS | PASS | 无内联脚本或样式、CSS 实际生效（computed style + stylesheet），无外部资源；无 JS 浏览器测试仍可见选择文件标签和“需要启用 JavaScript”提示。 |
| 网络地址与诊断 | PASS | 只读查询真实 WLAN 配置、防火墙、适配器和规则，输出网络类别、规则、默认路由/IPv4 候选与虚拟网卡；单元测试验证虚拟候选不会出现在 URL 列表，主地址不选虚拟网卡。 |
| `-allow-firewall` | 命令参数测试 PASS；实际添加 **未执行** | 单元测试确认命令仅包含 `name=Vapra LAN TCP <port>`、`dir=in`、`action=allow`、`protocol=TCP`、`localport=<port>`、`profile=private,domain`、`enable=yes`，不含 public。当前会话非管理员，运行该参数得到明确的“需要管理员身份”失败且未创建规则；真实提权添加需用户执行后复测。 |
| 真实手机复测 | **未验证** | 需要用户把当前 Wi-Fi 改为“专用”并以管理员运行 `-allow-firewall` 后再扫码/打开 `/healthz`；自动测试不能替手机或修改当前系统防火墙。 |

## 保存目录与远程加密模式优化验收（本轮最新）

本轮真实 exe 自动验收的 **22 PASS** 中，原有 19 项全部保留通过；新增 3 个真实进程项为 `save_directory_switch_inflight`、`remote_relay_tls_mode_switch`、`remote_unreachable_fails_closed`。完整报告见 [acceptance-results.md](acceptance-results.md) / [acceptance-results.json](acceptance-results.json) 与 [optimization-report.md](optimization-report.md)。

| 项目 | 结果 | 证据 / 边界 |
| --- | --- | --- |
| 本地页保存目录设置 | PASS（Edge 浏览器 + server API） | 显示当前绝对路径、常用目录按钮、手动绝对输入；真实 Edge 改成含空格的新路径后活动根切换并重新显示，相对路径显示“绝对路径”错误且活动根不变；同源 Origin 不匹配的 JSON POST 返回 403。 |
| 切换时校验/失败不改配置 | PASS | 真实 exe 中不可创建目录被 400 `DIRECTORY_UNAVAILABLE` 拒绝；单元测试模拟写探针/打开失败同样拒绝；旧根、旧进行中上传保持。`-dir` 默认未变。 |
| 新上传落新根，旧 uploadId 不丢 | PASS | 真实 exe 切换前初始化 2 片文件并只上传第 1 片；切换后完成第 2 片/complete 仍在原根，新上传落新根并 SHA-256/字节一致。Manager 测试确认新 session 绑定 active、旧 session 绑定原 storage；各根暂存位于各自 root 内。 |
| 手机不能传保存路径 | PASS | HTTP 初始化携带 `path`（及 dir/saveDir/root）返回 400 `CLIENT_PATH_FORBIDDEN`，不创建文件；远程 RPC 同样拒绝；LAN/手机 API 仍只收 `{name,size}`。 |
| LAN 全量回归 | PASS | 原 19 项真实 exe 自动验收全通过；LAN URL 页 TTFB 2 ms、完整 2 ms；1 GiB 源/响应/落盘 SHA-256 一致、256 片、上传 13.1 s、峰值工作集 61 MiB；原有重名/穿行/507/413/token/HEAD/favicon/no-JS 全保真。 |
| 真实 TLS 中继子命令 | PASS（本机） | 真实 exe `relay` 启动、dev 证书与 CA 文件；明文 HTTP 请求到 TLS 端口被拒（400）；中继工作目录保持 0 文件；中继 stderr 不出现 token。 |
| 远程真实 exe 启动与模式门禁 | PASS（本机） | `-mode remote` 实际连上 TLS 中继后才启动；`UPLOAD_URL` 为 https 远程 URL 且 token 仅在 # 片段；本地页远程 QR 解码等于该 URL；远程时 RFC1918 到 HTTP 端口在 HTTP 解析前断开，本地页 API 切回 LAN 后原入口 200；中继配置错误模式不变。 |
| 远程不可达/无配置拒绝 | PASS | 关闭地址的 relay 使真实 exe 以 `REMOTE_UNAVAILABLE` 失败退出，LAN 模式未被破坏；`http://`、无 relay 等配置错误明确拒绝；没有任何明文回退。 |
| 远程端到端上传（Go 集成） | PASS（本机 TLS 中继） | 真实 TLS WebSocket 中继 + PC agent + 浏览器等价客户端：4 MiB+137 字节 2 片源/响应/落盘 SHA-256 一致；错误 digest 422 后可重试；错误 token 握手拒绝；中继日志不含 payload marker/digest/token。 |
| 远程真实浏览器 WebCrypto | PASS（桌面 Edge） | `go test -tags=browser` 6 项通过。新 `TestBrowserRemoteEncryptedMultiChunkUpload` 在 https 远程页做真实 WebCrypto ECDH/HMAC/HKDF/AES-GCM 握手并上传多文件，校验字节、摘要、回执绝对路径；状态为端到端加密、无横向溢出。 |
| 本地页模式 UI | PASS（桌面 Edge） | 新 `TestBrowserLocalSettingsDirectoryThenRemoteMode` 先用目录表单切换、再看相对路径错误，然后在中继/CA 表单选 remote，服务真实切换，修改中继被明确要求先切回 LAN，切回 LAN 后原 LAN 入口恢复。 |
| 中继目录/日志无内容 | PASS（本机） | 真实 relay cwd 0 entries；Go 集成上传标记串、token、digest 不在 relay 日志；日志只有连接/配对/关闭/消息计数元数据。中继只写 TLS 开发证书到显式 `-dev-cert-out` 目录（不是上传数据）。 |
| 真实公网/异地、真实手机远程 | **未验证** | 仅本机回环 TLS 中继与桌面 Edge，不代表公网服务器、域名证书、NAT、运营商、真实手机浏览器/相机。不能宣称跨网穿透成功。 |
| P2P 打洞/STUN/ICE | **BLOCKED** | 未实现，未做信令或 WebRTC，不能用中继结果冒充。 |
| 原真机与提权项 | **未验证** | 真实手机同 Wi-Fi 打开/切后台/1 GiB、管理员实际加防火墙规则仍未在本会话执行。 |

上一轮（目录/远程）门禁：`CGO_ENABLED=0 go test ./...`、`-tags=browser ./...`（6）、`-tags=testfaults ./...`、`go vet ./...`、`gofmt -l .`（空）、`go test -race ./...`、`go mod verify` 全部通过；当时 exe SHA-256 = `4f83779ac4024b16e86a2487c8679aae7834054dba39bb659a8097cbf1028ba6`。该哈希已被后续 send 轮重建替代，当前哈希见下节。

## PC → 手机 APP 局域网发送验收（本轮最新）

完整实现/构建环境/工具链校验、启动方式与限制见 [send-report.md](send-report.md)。本轮**没有删除任何旧验收项**：上一轮 22 项原样继续 PASS，真实 exe 自动验收新增 `send_real_phone_sim_queue` 与 `send_1gib_memory_phone_sim` 两项，最终 **24 PASS / 0 FAIL / 0 SKIP / 9 UNVERIFIED**。最终 exe SHA-256 `edb47c2737a0fb7795164a58f8157e219228fbc2713a1bfffcd1d8ab68d2c14b` 与 [acceptance-results.json](acceptance-results.json) 一致；unverified 条目增加了 Android 真机/实际 Explorer 拖拽等。

| 验收点 | 结果与证据 |
| --- | --- |
| 原有手机→电脑上传/目录/远程 | PASS：上一轮所有测试与真实 exe 22 项继续通过；默认 `vapralan.exe` 行为未变。 |
| PC 保存路径 | PASS：目录切换/旧进行中上传/不可写拒绝/客户端路径字段拒绝等原测试仍通过。 |
| send 搜索来源边界 | PASS（sendpc 测试）：非 RFC1918/回环、`100.64/10`、链路本地、IPv6 在协议解析前被关闭且记脱敏事件；listener 为 tcp4。 |
| send 配对与单手机 | PASS：真实 exe `send -no-window` 256 bit token、固定 URI v1；空/错 token → TOKEN_INVALID；第二台 → PHONE_BUSY；断开重用同 token 可重连；stderr 无 token。 |
| send 流式文件/分片/摘要 | PASS：sendpc 用 Go 模拟手机对 4 MiB+137、零字节、Unicode 名、重名 `name(1).ext`；1 GiB 真实 exe 源/回执/落盘 SHA-256 一致，5.859 s；PC 峰值工作集 29 MiB，模拟手机进程 47 MiB（<128 MiB）。 |
| 取消/失败重试/断线 | PASS：sendpc 测试覆盖 PC 取消不阻塞下一项、手机取消、失败不阻塞队列、PC Retry 与手机 Retry、断线后自动重发当前文件。 |
| 协议帧上限/截断 | PASS：sendproto 测试 JSON/chunk 往返、最大帧、零帧、截断、超大 chunk；Kotlin `ProtocolTest` 7 项 JVM 测试亦同规则。 |
| Android APK | PASS（构建）：`gradle :app:testDebugUnitTest :app:assembleDebug` 成功；aapt2 检查 package `com.vapralan.receiver`、minSdk 26、target/compile 35、权限清单、service `foregroundServiceType=0x1 (dataSync)`。APK `dist/VapraReceiver-debug.apk`，3,596,132 字节，SHA-256 `528f8652942968657911427cbe0edf98dc8f6d3b656e046ec1c5ef8ebe61894a`。 |
| 工具链可复现性 | PASS：JDK 21.0.13.1+2、Android cmdline-tools build 17093898、Gradle 8.9、platform-tools 37.0.3、android-35 r2、build-tools 35.0.0/34.0.0 的 URL/版本/校验和及实际构建已验证并记录在 send-report。临时工具在仓库外，未写用户环境变量。 |
| PC 原生浮窗 | 部分自动/冒烟：真实 exe 成功显示纯 Go Win32 窗口（截图/窗口句柄）、二维码/token/host/port、队列行、失败重试、原生多选文件对话框；代码使用 `DragAcceptFiles`/`WM_DROPFILES`。**实际 Windows 资源管理器拖拽、真实托盘右键菜单点击未自动验证 → UNVERIFIED**，没有冒充 PASS。 |
| Android 真机 | **UNVERIFIED**：APK 未在真机安装；扫码、权限、悬浮窗、同一 Wi-Fi 接收、切后台/Doze、真实 1 GiB、厂商后台策略都没做。JVM 单测/Go 模拟手机不能代替。 |
| 管理员防火墙与原有真机 | **未验证**：`send -allow-firewall`/allow-send-firewall.cmd 复用 AddAllowRule，规则命令行参数已有覆盖；当前会话非管理员，实际提权写入未执行。原手机上传/远程中继真机 UNVERIFIED 仍保留。 |

最终门禁：`CGO_ENABLED=0 go test ./...`（含 send 9 项集成 + sendproto 2 项）、`-tags=browser ./...`（6）、`-tags=testfaults ./...`、`go vet ./...`、`gofmt -l .`（空）、`go test -race ./...`、`go mod verify` 全部通过；`docs/acceptance-results.md/.json` 24 PASS / 9 UNVERIFIED。

## 已知限制与未验证

- 真机项目固定标为未验证：真实手机相机扫码、真实手机同 Wi-Fi 打开、真实手机切后台、真实手机完成 1 GiB 上传。自动验收是本机通过 RFC1918 地址进行的真实 HTTP 测试，不冒充手机或相机测试。
- 局域网 HTTP 不加密，token 是 URL 中的临时 bearer 凭据；拿到链接的私有网段来源可上传。私有网段过滤不是账号认证。不要把端口映射到公网。
- LAN 直连仍只支持 IPv4 RFC1918；LAN 模式不支持 IPv6、`100.64.0.0/10` 或公网来源。可选远程模式走 HTTPS/WSS 中继，不是 NAT 穿透或 WebRTC；P2P/STUN/ICE 当前未实现。没有 mDNS 发现或自动更新；托盘只属于 `send` 浮窗。
- 新增 PC → Android 发送只做局域网、**明文 TCP**（默认 18081），不加密、不远程、不做 P2P；同一时刻一个手机；断线重连会重发当前文件（非字节级续传）。Android APK 是 debug 构建，真机安装/扫码/权限/悬浮窗/后台/真实 1GiB 未验证；实际 Windows 资源管理器拖拽和托盘右键菜单点击未自动验证；管理员实际写发送端口防火墙规则未执行。
- 不支持服务端重启、重新加载页面或被系统回收的页面续传；需要重新上传。启动时清理初始上传根的应用暂存；运行中切到一个已有旧暂存目录时不会清空其它根的暂存。
- 真实公网/异地中继、公网受信任域名证书、真实手机远程模式未验证；本机回环 TLS/桌面 Edge 的通过不能当作公网穿透或真机成功。远程 MVP 每房间同时一个手机连接。中继只对 TLS 可用域名负责，程序不做公网主机/证书托管。
- 默认单文件 16 GiB；当前只有一个服务实例自用，无限流或多用户配额。
- Windows 防火墙放行只在用户显式传 `-allow-firewall` 并以管理员运行时才发生，而且只添加 `private,domain` 规则；程序不会自动改当前网络配置或放行 Public。当前机器为 Public，用户需自行把受信任 Wi-Fi 改为“专用”。真实设备上是否可访问还取决于 AP 客户端隔离、手机 VPN/代理和路由。
- 当前会话不是管理员，所以本次没有实际写入系统防火墙规则；代码路径和命令参数已验证，真实规则生效及真机打开待用户完成管理员操作后复测。
- `dist/allow-firewall.cmd` 是同一命令的右键管理员便捷入口，仅供用户手动运行，不在测试或启动时自动执行；本次没有以管理员身份运行它。

## 一键整合与传输优化验收（当前最新）

- 真实 exe 最终自动验收 **28 PASS / 0 FAIL / 1 SKIP / 9 UNVERIFIED**（见 [acceptance-results.md](acceptance-results.md) / [.json](acceptance-results.json)）；原 24 项（包含原 22 项）全部保持并新增 4 个真实 exe 整合项。SKIP 仅是非管理员无法执行防火墙写规则；真机项保持 UNVERIFIED。
- 新增 `all_mode_startup_tokens_local_page`：真实 start 输出 `MODE=lan`/`ROLES=upload,send`，两个 tcp4 端口可连；两 token 不同且交叉认证被拒；本地页两个带中文用途标签的二维码用 gozxing 分别解码到 `UPLOAD_URL` 与 `SEND_PAIR_URI`；回环只读状态返回就绪但无凭据，mode API 返回 409 `MODE_LOCKED`。
- 新增 `all_mode_concurrent_upload_send_memory`：同一次真实的 start 实例中，1 GiB 上传（15,759 ms）和 1 GiB 发送（6,236 ms）时间重叠，两者源/回执/落盘 SHA-256 一致；当前连接手机状态正确；PC 峰值 39 MiB、Go 模拟手机进程峰值 83 MiB，均小于 128 MiB。另有独立 send 1 GiB 5,542 ms、PC 30 MiB、模拟端 83 MiB；真实 exe 普通 1 GiB 上传耗时 21,121 ms、服务峰值 64 MiB。
- 新增 `all_mode_port_conflict_atomic`：预占上传或发送端口都非零退出，消息含实际端口及 `-port`/`-send-port` 修改指引，另一侧端口没有残留监听；两端口相同提前拒绝。新增 `all_mode_window_gdi_qr_bitmap`：用真实 `paintIntegrated` GDI 绘制到内存位图（不是 SVG），在 100/150/200% 下以整数 module + 四 module 静区画出两个码，gozxing 分别解回准确的 UPLOAD_URL / SEND_PAIR_URI。实际 Explorer 拖拽/托盘真实鼠标点击仍 UNVERIFIED，不能算自动通过。
- `all_mode_firewall_not_elevated` 是非管理员 **SKIP**，没有写规则或冒充成功。规则命令的单元测试确认发送名为 `Vapra LAN Send TCP <port>`，上传名不同，profile 仅 private,domain。VapraStart.cmd 独立进程冒烟：cmd 退出后两个监听仍在；脚本默认不自动加防火墙。
- 最终门禁 PASS：`CGO_ENABLED=0 go test ./...`、`-tags=browser ./...`（含本地设置/远程页面回归）、`-tags=testfaults ./...`、`go vet ./...`、`gofmt -l .`（空）、`go test -race ./...`（临时 MinGW）、`go mod verify`。Android `:app:testDebugUnitTest` **10 个 JVM 单测**通过（原 7 + 新 3 个状态/速率/错误提示测试），`:app:assembleDebug` 成功，APK 3,600,932 字节、SHA-256 `1e4e256bda5b051e13785dc85a9dba9ecf98c90272807568ecbeb26d2718c061`；manifest 增普通 `ACCESS_NETWORK_STATE` 权限，协议/URI 未变。最终门禁前修复了 sendui 的 10 处 `unsafe.Pointer` vet 告警（COM this 改原生 LocalAlloc 对象 + Go map；Win32 lParam 经 x/sys/windows 进程内存 helper）；没有加 nolint，最终 `go vet ./...` 0 输出，详见 [pc-ui-release-report.md](pc-ui-release-report.md)。
- 性能验收：页面/HTTP/浏览器/TCP 使用真实最终 exe，Android 接收用显式 JVM 基准（桌面仿真，不冒充手机）。实际采用的优化、未采用的 A/B 项（8/16 MiB 分片、4 MiB SO_SNDBUF 默认、Worker、直接写 MediaStore）、前后表格与内核实际值见 [performance-report.md](performance-report.md)、[perf-baseline.json](perf-baseline.json)、[perf-after.json](perf-after.json)、[perf-baseline-android.json](perf-baseline-android.json)、[perf-after-android.json](perf-after-android.json)。当前没有已知 FAIL；FAIL 不是用 SKIP/UNVERIFIED 掩盖的项。
- BLOCKED（按要求不做的范围）：远程 PC→手机、P2P/STUN/ICE/WebRTC、账号、云端、数据库、mDNS、自动更新。真实手机安装/扫码/权限/后台/悬浮窗、真实 1 GiB 同 Wi-Fi 传收、真机摘要占比、真实 MediaStore、实际 Windows Explorer 拖拽和真实托盘右键点击仍 **UNVERIFIED**；管理员实际写两条防火墙规则的项是 **SKIP**。

## 本轮（2026-12-24）：PC 默认只弹浮窗、UI/性能、iOS 与发布

最终实际 exe 自动验收：**29 PASS / 0 FAIL / 1 SKIP / 11 UNVERIFIED**（30 个检查项），JSON 的 `binarySha256` 等于最终 exe `33bf3e7702013951b8b6dea8b409d05a4ebdbabc7299ac9b3aa522dcf0ff879d`。旧 28 项 PASS 全部保留，新增 `start_default_window_only_no_browser`；扩展原有 `all_mode_window_gdi_qr_bitmap` 覆盖 800 宽上下堆叠布局。唯一 SKIP 仍是当前非管理员未能实际写防火墙；UNVERIFIED 从 9 增至 11，新增/更新真实 Windows 拖拽与托盘点击、真实 iPhone 安装/签名/权限/前后台/1 GiB 等范围，不能算通过。

### A. 默认只弹浮窗与 UI/性能

- **默认行为**：`vapralan.exe start` 现在默认 `AUTO_OPEN_PAGE=false`，不调用系统浏览器/Edge，仅一个可见顶层 `VapraLanSendWindow`。新增的 `start_default_window_only_no_browser` 用默认 real start（不传 `-no-window`/`-no-open`，仅用后面的显式 false 覆盖验收 helper 的自动化参数）等机器行后枚举可见顶层窗口：3 秒 settle 内始终恰好 1 个，无 msedge/chrome/firefox/rundll32 子进程，stderr 无 token。`-open-page` 的解析/opt-in 行为有 Go 单测；`-no-open` 仍兼容。默认独立上传与 `send` 的启动路径未改。
- **Public 网络提示**：`windiag.Format`（独立上传和 `start` 共用）检测到 Public 时明确输出：private/domain 入站规则不生效、手机无法上传或连接电脑，并提示到 Windows“设置 > 网络和 Internet > 当前 Wi-Fi 属性”把网络类型改为“专用”。`send` 诊断和 `-allow-firewall` 防火墙命令的错误/确认提示也输出同一提醒。单测覆盖 Public 必含提示及 Private 不误报；`AllowRuleArgs` 断言继续要求 `profile=private,domain` 且不得出现 public。本程序不实现、不自动添加 Public 规则；文档注明若未来支持必须叠加 `RemoteAddress` 的 RFC1918 限制并说明风险。
- **浮窗**：顶部状态条、双 QR 卡片（固定标签，300 逻辑像素 QR + 整 module + 四 module 静区）、独立可滚动/可折叠队列、底部固定“选择文件/打开管理页/最小化到托盘/退出”；成功行显示绝对保存路径 + SHA 校验并复制路径，失败/取消行可重试；二维码放大/复制链接或配对文本，长 URL/token 省略不破版。
- **窗口/托盘/拖拽**：可调整大小，宽 ≥1080 逻辑像素双列、窄时上下堆叠；`WM_GETMINMAXINFO`、Per-Monitor-V2 DPI/字体重建、`WM_DPICHANGED`、位置/大小 geometry JSON（仅 schema/x/y/w/h，token-free，workarea 钳位，坏 JSON 忽略）；`RunWindow` 可加载几何，验收在独立环境路径。关闭/最小化隐藏到托盘；托盘左键双击切换，右键含显示/打开管理页/退出；新增纯 Go COM `IDropTarget` 悬停高亮 + CF_HDROP 多文件提取。**真实 Explorer 鼠标拖拽、悬停高亮和真实鼠标托盘菜单仍是 UNVERIFIED**；程序消息/合成点击未计 PASS。`start` 的管理页按钮只打开 `http://127.0.0.1:` 或 localhost 的 LOCAL_URL。
- **重绘节流**：`refresh(force)` 在隐藏或无效 HWND 先返回；可见才对比 `Snapshot.Version + UploadInfo` 签名，110ms 时间节流，packing/done/failed/canceled/verifying/waiting/canceling/连接或上传摘要变化立即重绘；`Server.Updates()` 合并非阻塞唤醒。新增 Go 单测证明 hidden 不排队、未变化不重复 invalidate、新队列状态立即 invalidate；旧版上传页模板仍启动预渲染、二维码对象缓存复用。移除 start 默认浏览器路径，未测量“任意系统浏览器启动耗时”的固定数字，只确认默认不再触发它；没有把其它本轮数据路径噪声声称成代码提速。
- **窗口位图**：`all_mode_window_gdi_qr_bitmap` 用同一 `paintIntegrated` 的 GDI DIB 在 100/150/200% 解码两码；`RenderIntegratedImageSize(...,800,1200,1)` 的上下堆叠布局分别裁剪并用 gozxing 解出 `UPLOAD_URL`/`SEND_PAIR_URI`（密集发送 QR 使用 gozxing 的 TRY_HARDER+PURE_BARCODE 回退，仍解码实际 GDI 像素并校验格式/内容）。
- **回归门禁**：本轮数据路径未改协议/4 MiB/配对 URI/上传页/Android APK。最终实测 1 GiB 上传耗时 21,121 ms、服务峰值 64 MiB 且源/响应/落盘 SHA 一致；独立 send 1 GiB 5,542 ms、PC 30 MiB / 模拟手机 83 MiB、SHA 一致；同一次 start 并发 1 GiB 上传 15,759 ms 与发送 6,236 ms 重叠，PC 39 MiB / 模拟手机 83 MiB（均 <128 MiB），两端 SHA/落盘一致。端口冲突、token 交叉拒绝、CSP/安全头、目录切换、远程旧回归都保留通过。

### A2. 文件夹拖拽、流式 ZIP 与本地页发送 API（本轮后续补充）

- **浮窗拖拽区**：整合窗口顶部新增 44px 高明显拖拽区（拖入高亮），独立 send 窗口顶部也有拖拽区；底部操作栏新增“选择文件夹”。原生 `SHBrowseForFolderW` 目录选择、`DragAcceptFiles`/`WM_DROPFILES` + 纯 Go COM `IDropTarget` 均将路径交给同一个 `sendpc.EnqueuePaths`。普通文件仍直接入发送队列（`Kind=""`，不打包）；目录生成 `Kind="folder"` 的 ZIP 任务。
- **Go 压缩与队列**：`internal/sendzip.Create` 用 `archive/zip` 流式写到唯一临时名，测试验证嵌套目录、空目录、Unicode、内容 SHA-256、相对正斜杠条目；`internal/sendpc` 测试验证等待/`packing`/完成态、进度 `/ArchiveBytes`、原名和最终 `folder.zip`、同名 `(1)`、手机已有同名 zip 仍不覆盖、`-max-file-bytes` 失败并清理、取消当前压缩清理、发送失败清理后重试重新打包并成功，以及启动清残留。目录联接（Windows junction）测试实际运行并报 `REPARSE_POINT_NOT_FOLLOWED`；锁住文件返回 `ARCHIVE_READ_FAILED`；`ENOSPC` 映射 `DISK_FULL`。
- **本地页 API**：`/local/<token>/api/send/file`（原始流普通文件）、`/api/send/archive` + `{id}/dir|file|complete|cancel`（浏览器文件夹逐项流式 ZIP）。HTTP 测试确认普通文件不误入上传队列、ZIP 结构/Unicode/空目录正确、重复名 `(1)`、取消清理临时 ZIP、路径 `..`/绝对路径拒绝、错误 token → 403、非回环 → 403 `LOCAL_ONLY`、错 Origin/Sec-Fetch-Site/Content-Type → 403；状态包含 `sendQueue`/`localImport` 且不含绝对路径/token。`local.js` 使用 `webkitGetAsEntry()`/`FileSystemEntry.createReader()` 逐项流式上传，提供“选择文件/选择文件夹/取消导入”，失败提示改用 PC 浮窗或“选择文件夹”；`webkitdirectory` 不暴露完全空目录的限制已写 README/architecture。`local.js` 轮询只在页面 visible 时启动，隐藏时 `clearInterval`。
- **布局回归**：窄堆叠 GDI 位图测试与验收 `all_mode_window_gdi_qr_bitmap` 的裁剪坐标更新到新拖拽区下方，仍用 gozxing 解码实际 GDI 像素。全量离线门禁（普通/browser/testfaults/vet/gofmt/go mod verify/race）再次通过；真实 Explorer 鼠标拖拽、真实手机保存 ZIP 仍标 UNVERIFIED。
### B. iOS 接收工程

- 工程：`ios/VapraReceiver.xcodeproj`，原生 SwiftUI/UIKit + Network.framework + AVFoundation + CryptoKit，Bundle ID `com.vapralan.receiver.ios`，最低 iOS 15、仅 iPhone；只有 `VapraReceiver` app target 和 `VapraReceiverTests` XCTest target。17 个 XCTest 方法：PairingTests（URI/RFC1918/文件名/重名）、WireTests（最大/截断/元数据/control size）、SHA256AccumulatorTests（增量与已知向量）。协议与 Android v1 完全一致，未改配对 URI。
- 静态预检（不等同编译）：12 个 Swift 文件用 tree-sitter 全部无 ERROR 节点；`.xcodeproj/project.pbxproj` 可被 PBX 解析库加载并枚举到两个 target，所有 24-hex 对象引用闭合；Info.plist 与 asset JSON 可解析，权限字符串/URL scheme/file-sharing 标志存在；workflow YAML 可被 PyYAML 解析。没有运行 `xcodebuild`。
- **BLOCKED**：Windows 无 Xcode/iOS SDK/模拟器，本机不能编译 iOS 或运行 XCTest；.github/workflows/ios-ci.yml 的 macos-latest（动态 iPhone Simulator、CODE_SIGNING_ALLOWED=NO test）尚未在 GitHub 运行，不能预先记 PASS。未生成 IPA；真 iPhone 签名需 owner 自己的 Apple 证书/provisioning secrets。**没有把文档/测试源码写成构建成功**。
- **UNVERIFIED**：真实 iPhone 安装/签名、首次相机与本地网络权限、真机扫码、后台/锁屏/切 App 的 TCP 挂起、有限退避重连、真实 Wi‑Fi 1 GiB、Documents/VapraLan 的 Files 可见/导出、真实设备 SHA/内存。UI 已说明前台保持、5 次退避（1/2/4/8 秒封顶）、TOKEN_INVALID 要重新扫码和 iOS 不能写公共 Downloads 的限制。

### C. GitHub 打包准备

- 根 `.gitignore` 排除 exe/APK/IPA、Go/JDK/Android SDK/Gradle 工具链、Devrelay 自签证书、密钥/证书/profile、缓存、本地配置/日志/token；保留 vendor、源码、Android 和 iOS 工程与脚本。`SECURITY.md` 说明不提交 token/私钥、不映射到公网、Release 校验和、签名边界与许可证未定。
- `scripts/package-release.ps1` 在 **CGO_ENABLED=0** 下构建 Windows exe，复制 APK（存在时）、生成 iOS 源码 zip、README/文档/notes 和 `SHA256SUMS.txt` 到 `release/<label>/`；`scripts/verify-release.ps1` 离线逐文件校验并拒绝缺项/未列项/路径越界。只生成 iOS source zip，不生成 IPA。
- 打包与本地 Git 提交结果、最终 release 产物 SHA-256、GitHub push/Release 的下一步见 [pc-ui-release-report.md](pc-ui-release-report.md)。仓库没有 remote 或发布凭据；不能伪称已 push/release，也不 force push。未添加 LICENSE。


