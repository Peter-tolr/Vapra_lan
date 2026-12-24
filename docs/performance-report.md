# 上一轮一键启动与传输速度优化报告（2026-12-23）

日期：2026-12-23（Asia/Shanghai）

> **历史阶段说明（2026-12-24）：** 本报告描述上一轮 exe `7a682c6f…bf9b` 的传输基准。当前轮已把 `vapralan.exe start` 改为默认只显示统一浮窗、新增 UI 重构/iOS 工程/发布准备，最终 exe 为 `b0e87184…b0bc`。本轮没有改上传/发送数据路径或协议，回归与新的观察值见 [pc-ui-release-report.md](pc-ui-release-report.md) 及 `perf-ui-round-*.json`；旧基线与本报告仍用于说明已采用的传输优化，不应把新轮测量噪声当作进一步提速。

上一轮 Windows exe：`dist/vapralan.exe`，SHA-256 `7a682c6f1b4a1792c91bbbee4e06fccfe00845152f4ea703f5e6532ef505bf9b`（16,537,088 字节，CGO_ENABLED=0 构建）。  
最终 Android APK：`dist/VapraReceiver-debug.apk`，SHA-256 `1e4e256bda5b051e13785dc85a9dba9ecf98c90272807568ecbeb26d2718c061`（3,600,932 字节，debug）。  
原始机器数据：[perf-baseline.json](perf-baseline.json)、[perf-after.json](perf-after.json)、[perf-baseline-android.json](perf-baseline-android.json)、[perf-after-android.json](perf-after-android.json)。基线全量原始 JSON 保留在 [perf-baseline-combined.json](perf-baseline-combined.json)；其中模拟端峰值受同进程其他基准影响，规范基线采用同 exe、同工具单独运行的 send-only 结果（[perf-baseline-send-only.json](perf-baseline-send-only.json)）。规范 `perf-after.json` 同样由主基准与 [perf-after-send.json](perf-after-send.json) 合并，合并只替换 tcpSend 为隔离测量值。

## 做了什么、怎么用

- **一键启动（上一轮行为，当前已更新）**：上一轮 `vapralan.exe start` 会自动打开本地页；当前轮默认只显示统一浮窗，`-open-page` 才显式打开。机器行保持 `MODE=lan`，新增 `ROLES=upload,send` 和 `AUTO_OPEN_PAGE=false|true`；没有 MODE=all，也没有新增 -mode upload。默认 `vapralan.exe` 仍仅上传，`vapralan.exe send` 仍仅发送。当前窗口与启动行为见 [pc-ui-release-report.md](pc-ui-release-report.md)。
- 两码必须按标签：**「手机 → 电脑（浏览器扫码上传）」**对应 UPLOAD_URL；**「电脑 → 手机（在 Vapra Receiver APP 里扫码）」**对应 SEND_PAIR_URI。两码用高 DPI/IP v2、设备像素整数 module、四 module 静区；每个码下有对应 URL 或 host/port/token 字串，另有放大和复制链接。本地页显示两码、两服务就绪、当前手机、目录、角色/模式。
- 两个 token 独立生成、各自认证、互不通用，日志/错误/报告不落 token。任一端口占用、QR/服务/防火墙失败都清理本轮全部对象，不留半服务；本地页模式接口在 start 中返回 409 MODE_LOCKED。`-allow-firewall` 同时加两条规则，发送规则是 `Vapra LAN Send TCP <port>`（不再是上传名的别名）。VapraStart.cmd 默认不加防火墙、独立进程启动，启动失败用原生 MessageBox 明显提示；[allow-firewall.cmd](../dist/allow-firewall.cmd)、[allow-send-firewall.cmd](../dist/allow-send-firewall.cmd)、新增 [allow-all-firewall.cmd](../dist/allow-all-firewall.cmd) 都只添加，不自动删除旧规则。
- 详细操作、独立模式回退、防火墙/脚本说明见 [README.md](../README.md) 和 [architecture.md](architecture.md)。

## 基准方法与限制

- 真实 exe 单机、同一块盘，Windows 11 AMD64，8 核；Go 1.27.5；Edge 159.0.4402.72 headless。页面走 loopback 和真实 RFC1918 地址各 5 次，表中为样本中位数。TTFB = responseStart−startTime，DOMContentLoaded/load = 对应事件结束−startTime，直接取自页面自身 Performance API；另用同源工具测量静态资源/是否外部请求。
- HTTP：真实 `vapralan.exe` 的 LAN 上传页面 API，顺序 256×4 MiB PUT + init + complete，1 GiB；同时用 `httptrace` 统计连接复用。并另跑 Edge 端到端页面上传和纯 JS SHA-256 微基准。桌面浏览器/loopback/RFC1918 本机地址**都不是真实手机**；真实手机的 Wi-Fi、切后台、厂商策略和真实摘要占比没有验证。
- TCP：真实 `send -no-window` 发给 Go 模拟手机；PC 与模拟端都是普通进程，模拟端只验证同协议与流式写盘/解码。Android：显式 JVM 基准（Gradle `:app:receiveBenchmark`，不在常规单测中）用真实 `Wire.FrameReader`、4 MiB 合成帧、`BufferedOutputStream` 1 MiB、增量 SHA-256 写临时文件，再测另一 1 MiB 流复制阶段；这是桌面 JVM 仿真，**不是 MediaStore/闪存/真实手机吞吐**。
- 基准只用于定位和比较，不把耗时噪声当 PASS/FAIL 门禁；128 MiB 峰值和 SHA/完整性仍是硬门禁。失败/内存限制和真机项见末尾。
- 原始文件：`perf-baseline.json` 的 exe 哈希是优化前 `edb47c2737a0fb7795164a58f8157e219228fbc2713a1bfffcd1d8ab68d2c14b`；`perf-after.json` 是最终 exe `7a682c6f…bf9b`。可重跑命令在 README，工具为 `cmd/perfbench`、Android 的 `receiveBenchmark` 任务。

## 优化前后数据（同一台机器；1 GiB = 1,073,741,824 字节）

### 页面加载（`/u/<token>`，毫秒）

| 地址 | 指标 | 优化前 | 优化后 | 说明 |
| --- | --- | ---: | ---: | --- |
| loopback | TTFB / DOMContentLoaded / load 中位数 | 6.8 / 33.7 / 35.3 | 5.4 / 28.8 / 30.3 | 页面/资源为同源小文件；优化后资源计时 3 项含 load 后的性能上报，external=0 |
| RFC1918 局域网地址 | TTFB / DOMContentLoaded / load 中位数 | 5.6 / 42.5 / 44.0 | 4.6 / 35.2 / 37.0 | 同机真实 LAN URL，不代表真机 Wi-Fi |

完整样本、资源字节数和 external=0 在 JSON。页面本来就很小（原始样本约 35–44 ms），**没有发现数十秒级的页面加载瓶颈**；实测改善为每段约几毫秒，不能夸大为几十倍。做了：上传模板启动时预渲染、headers 后尽早 flush、load 后同源 Performance API 数字上报、访问日志 UTC 开始/结束时间、保留无外部/无内联/CSP 不放宽。真手机若仍看到“内容较多”，应先看 access/pageperf 时间区分请求是否到服务端、是否设备浏览器/网络，而非宣称页面已修好真机。

### HTTP 上传（真实 exe，1 GiB）

| 指标 | 优化前 | 优化后 |
| --- | ---: | ---: |
| 总耗时 | 22,939 ms | 9,943 ms |
| 吞吐 | 46.81 MB/s | 107.99 MB/s |
| 分片数 / 分片大小 | 256 / 4 MiB | 256 / 4 MiB |
| 每片平均耗时 | 18.63 ms | 18.62 ms |
| 每片 p50 / p95 | 16.35 / 32.37 ms | 16.46 / 34.24 ms |
| init / complete 阶段 | 12.8 / 18,157 ms | 75.2 / 5,100 ms |
| 服务峰值工作集 | 18.9 MiB | 20.0 MiB |
| 新建 / 复用连接 | 1 / 257 | 1 / 257 |
| SHA/落盘一致 | PASS | PASS |

瓶颈定位：基线约 79% 时间在完成时的顺序合并与 SHA-256/发布阶段，而不是每片 HTTP 传输（分片阶段合计约 4.77 s；complete 18.16 s）。已采用：分片写入 1 MiB 缓冲并以 O_TRUNC 流式写/严格长度；去掉每片 fsync（合并完并核对摘要后、发布前保留最终 Sync）；合并流式 buffer 32 KiB→1 MiB；保留无覆盖 Link/占位+Rename 和全部 SHA 规则。after 的 complete 降到 5.10 s，是主要收益；未牺牲校验/路径/来源/重名语义。keep-alive 实测已复用，不靠重连“看起来快”。每片耗时与基线接近，说明无证据支持在此单机再为每片 fsync/小 buffer 单独计功。

**浏览器端到端（桌面 Headless Edge，1 GiB）**：119,576 ms / 8.98 MB/s → 113,566 ms / 9.45 MB/s（约 -5.0% 时间）。分片后按 animation-frame 合并进度 DOM 重绘为实际采用项；仍顺序 Blob.slice→读取→SHA，不绕过。纯 JS SHA-256 单列：86.79 MB/s、18.80 s、约占端到端 15.7% → 104.67 MB/s、18.28 s、约 16.1%。两次微基准的吞吐有噪声，**没有换摘要算法或提速它的算术，也没有采用 Worker**：测到的摘要份额约 16%，不是主导；增加 Worker 异步流水线需维持传输顺序/退避/重试一致性而收益不确定，所以没有靠它宣称提速。其余时间来自浏览器读盘/内存拷贝/逐请求等待，非真机数据；真机占比 **UNVERIFIED**。没有引入 WebCrypto、CDN、远程字体或放宽 CSP。

### TCP 发送（PC → Go 模拟手机，1 GiB）

| 指标 | 优化前 | 优化后（默认） |
| --- | ---: | ---: |
| 实际发送耗时 | 5,935 ms | 5,868 ms |
| 吞吐 | 180.92 MB/s | 183.00 MB/s |
| 帧数 / 4 MiB 帧均 | 256 / 23.18 ms | 256 / 22.86 ms |
| PC / 模拟端峰值工作集 | 17.57 / 76.61 MiB | 17.84 / 40.27 MiB |
| 内核接受的 SO_SNDBUF | 65,536 B（请求 0） | 65,536 B（请求 0） |
| TCP_NODELAY | 是 | 是 |

TCP 路径原已有 TCP_NODELAY 和复用 4 MiB 读 buffer，且是连续发 4 MiB chunk，只有 file_end 后的 file_ack，**没有逐片 ACK 等待**，所以没有引入应用层 window/pipeline 或改协议。新增可配置 `-send-sndbuf-bytes`，默认仍 **0=系统自动**；内核实际值由 getsockopt 记录，不能用配置值冒充。3 轮独立 A/B（同一临近最终构建）默认 0 的发送耗时 11,086 / 7,051 / 5,854 ms（中位 7,051 ms，152.3 MB/s）；显式 4,194,304 的 accepted 值为 4,194,304，耗时 7,634 / 6,703 / 6,859 ms（中位 6,859 ms，156.5 MB/s），只约 2.8% 中位差且样本波动大，无稳定优势；所以**不改默认**，只保留可配置实验选项和报告。最终隔离测量的吞吐与基线差约 1%，在波动内，不声称显著 TCP 提升。队列速率为按时间采样的移动值（150ms UI tick），完成/断开冻结；解析 frame pool/分片大小不升级，Android v1/4 MiB 不受影响。

### Android 接收（显式 JVM 仿真，1 GiB）

| 指标 | 优化前 | 优化后（无 I/O 算法改动） |
| --- | ---: | ---: |
| 临时文件解析+摘要+1 MiB 缓冲写入 | 4,511 ms / 238.03 MB/s | 4,514 ms / 237.87 MB/s |
| 校验后发布流复制（1 MiB buffer） | 3,063 ms / 350.53 MB/s | 2,174 ms / 493.84 MB/s |
| 合计 | 7,574 ms / 141.76 MB/s | 6,688 ms / 160.54 MB/s |

Android 的接收实现已经是 1 MiB BufferedOutputStream、每 4 MiB 帧只写内存和 MessageDigest、只在 file_end flush。**没有采用新的接收 I/O 算法**；复制阶段波动导致合计不同，不能当成代码优化结果。没有直接写 MediaStore pending（会破坏“私有临时文件、摘要校验后发布”的 AGENTS 约束），没有整片读内存或撤掉校验。新增的是真实 UI/状态：单调时钟 rates、实时 MB/s/总耗时/阶段（接收/校验 SHA-256/完成/等待重连等）、完成时冻结总耗时；失败含 host:port、Wi-Fi/以太网/VPN/移动网络/无活动和下一步（重试/重扫/存储），新增普通 ACCESS_NETWORK_STATE；前台/协议未变。真机 MediaStore/锁屏/Doze/厂商省电与真实吞吐 UNVERIFIED。

### 分片大小 A/B（未改默认）

同一真实 exe、同机同盘、清理后台后 1 GiB HTTP：4 MiB = 13,378 ms / 80.26 MB/s（256 片）；8 MiB = 18,847 ms / 56.97 MB/s（128 片）；16 MiB = 17,409 ms / 61.68 MB/s（64 片）。大分片未改善本机总时间（complete 反而略降，但分片阶段更长）；**保持默认 4 MiB**。实现保留每会话协商能力：初始化响应的 `chunkSize` 是客户端唯一权威（切 Blob/算片数/恢复均用它，测试 8 MiB 会话完整通过），remote 固定 4 MiB，Android 发送协议仍 v1/4 MiB。没有为了测试而默默改动远端。

## 已验证与分类结论

- **PASS（28 项真实 exe）**：原 24 PASS（其中含原 22、独立 send 2 项）全部保持；新增 all_mode_startup_tokens_local_page、all_mode_concurrent_upload_send_memory、all_mode_port_conflict_atomic、all_mode_window_gdi_qr_bitmap 四项（共 28）。包含：2 端口/2 二维码（本地 SVG 与 GDI 位图双重 gozxing 解码）/独立 token 交叉拒绝/本地状态无凭据与 MODE_LOCKED；并发 1 GiB 上传与 1 GiB 发送时间重叠且两端峰值 38/83 MiB <128 MiB；端口占用明确失败且无半监听；窗口 100/150/200% 整数 module 静区；独立上传、send、远程模式及 1 GiB 上传/发送 SHA 保持。
- **FAIL：0。** 这轮结束时所有真实 exe、普通 Go、browser、testfaults、vet、gofmt、race、go mod verify、Android JVM/构建都通过；没有用 TIMEOUT/SKIP/UNVERIFIED 掩盖失败。
- **SKIP：1**（自动验收）：`all_mode_firewall_not_elevated`，原因是当前非管理员；未实际写规则，不冒充通过。规则名/只添加/参数与回滚路径有代码/单测；提升到管理员后需人工确认两条规则。
- **BLOCKED（按需求不做）**：远程 PC→手机、P2P/STUN/ICE/WebRTC、账号、云端、数据库、mDNS、自动更新。
- **UNVERIFIED**：真实手机安装 APK/扫码/相机/通知/存储权限/悬浮窗/同一 Wi-Fi 后台/Doze/厂商省电与真实 1 GiB、真实 MediaStore 写入、真机纯 JS 摘要吞吐占比、实际 Windows Explorer 拖拽、真实托盘右键鼠标点击、Android 上任何未实现的真机吞吐；桌面 Edge、loopback、RFC1918 本机地址、Go 模拟手机、JVM 仿真都不能替代。管理员实际添加防火墙规则只在有权限环境人工执行。
- Android 单测 10 项 JVM（原 ProtocolTest 7 + 新 TransferMetricsTest 3）通过；APK 已重建并把新清单/代码打包（新 SHA 如上），工具链仍为原临时 JDK 21/cmdline-tools/Gradle 8.9/platform-tools/android-35/build-tools（记录见 [send-report.md](send-report.md)）。
- 最终验收原始结果见 [acceptance-results.md](acceptance-results.md) / [acceptance-results.json](acceptance-results.json)，其 binarySha256 等于最终 exe。原始验收/基准都不含 token/URL；`cmd/perfbench` 的 JSON 无 token/URL，报告仅给字节、毫秒和哈希。
