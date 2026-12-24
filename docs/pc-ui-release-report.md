# Vapra LAN 本轮报告：PC 浮窗 UI/性能、iOS 接收工程与 GitHub 发布准备

日期：2026-12-24（Asia/Shanghai）

本报告是对本轮 A/B/C 的最终收尾记录。Windows 最终产物为 `dist/vapralan.exe`，SHA-256 `33bf3e7702013951b8b6dea8b409d05a4ebdbabc7299ac9b3aa522dcf0ff879d`（16,961,024 字节，`CGO_ENABLED=0`，`-trimpath -buildvcs=false -mod=vendor`）。最终真实 exe 验收为 **29 PASS / 0 FAIL / 1 SKIP / 11 UNVERIFIED**；[acceptance-results.json](acceptance-results.json) 的 `binarySha256` 与上述 exe 相同。

## 1. 最终状态

| 范围 | 交付与证据 |
| --- | --- |
| A：PC 默认只弹浮窗 + UI/性能 | 默认 `start` 只显示统一浮窗；双二维码卡片、折叠/可滚动队列、底部操作栏、托盘、可调整堆叠布局、几何记忆、COM 拖拽高亮、隐藏/签名/110ms 重绘节流均已实现。最终全量 Go 门禁与真实 exe 验收通过。 |
| B：iOS 接收端源码 + CI | 原生 Swift 工程与 17 个 XCTest 方法、macOS `.github/workflows/ios-ci.yml` 已写好并做静态预检。本机没有 Xcode，编译/模拟器/XCTest 为 BLOCKED；真机为 UNVERIFIED；没有 IPA。 |
| C：GitHub 打包脚本与文档 | 本地 `release/v0.2.0-preview.1/` 已生成并由 `SHA256SUMS.txt` 校验；根 `RELEASE_NOTES.md` 已生成。做本地 commit，不 push（无 remote/凭据）。未添加 LICENSE，未生成 IPA。 |

APK 未改动：`VapraReceiver-debug.apk`，SHA-256 `1e4e256bda5b051e13785dc85a9dba9ecf98c90272807568ecbeb26d2718c061`，3,600,932 字节。本轮没有重新跑 Gradle，Android 工程与 APK 均保持上一轮交付。

## 2. A：PC 默认只弹浮窗、UI 与性能

### 2.1 默认行为与界面

- `vapralan.exe start` 默认 `AUTO_OPEN_PAGE=false`，只显示一个统一的 `VapraLanSendWindow`，不启动浏览器/Edge，不出现第二个窗口；显式 `-open-page` 才打开仅回环 `LOCAL_URL`，旧 `-no-open` 仍兼容。机器行保持 `MODE=lan`、`ROLES=upload,send`，不输出 `MODE=all`。默认独立上传入口和 `send` 入口保持原行为。
- 浮窗顶部状态条显示服务就绪、仅局域网、当前手机与上传目录摘要；上传与发送各有固定中文标签的二维码卡片，逻辑二维码尺寸 300px、整数 module、四 module 静区；保留放大与复制链接/配对文本。
- 独立发送队列可滚动、折叠；显示文件名、大小、进度条、状态颜色与文字；失败/取消可重试，成功显示绝对保存路径与 SHA-256 校验结果并可复制路径。底部固定操作栏为选择文件、打开管理页、最小化到托盘、退出。关闭/最小化隐藏到托盘；托盘左键双击切换显示/隐藏，右键有显示、管理页和退出。
- 窗口可调整大小；常规宽度双列，窄至 800 逻辑像素时上下堆叠并可滚轮查看。Per-Monitor-V2 DPI、`WM_DPICHANGED` 重建字体；窗口位置/大小只写入 x/y/w/h，workarea 钳位，文件不含 token、URL 或队列。
- 纯 Go Win32 COM `IDropTarget` 用 `DragEnter`/`DragOver`/`DragLeave` 做拖拽高亮，并在 Drop 时从 `IDataObject` 提取 `CF_HDROP` 多文件；仍保留 `DragAcceptFiles`/`WM_DROPFILES` 和原生多选对话框兜底。真实 Explorer 拖拽/悬停和真实鼠标托盘点击仍是 UNVERIFIED，不用程序消息冒充通过。

### 2.2 重绘节流与数据路径

- 窗口隐藏后 `refresh` 在最开始的可见性检查处返回，timer 和状态更新不得触发无效重绘。
- 可见时先比对 `Snapshot.Version` 与上传摘要签名；稳定状态不重复 invalidate。进度类变化按约 110ms 时间节流，字节更新也受限；完成、失败、校验、断线、连接变化等终止/重要状态立即失效重绘。
- `sendpc.Server.Updates()` 仅增加非阻塞单槽变更通知（不改变 wire protocol）；上传页模板仍预渲染、二维码对象复用。发送 v1、配对 URI、`internal/web/**`、Android 与 APK 均未改。

### 2.3 最终 `go vet` 的 10 处 unsafe.Pointer 告警：根因与修复

修复前 `go vet ./...` 退出 1，报告 10 处 `possible misuse of unsafe.Pointer`。没有加 `//nolint`、没有删检查或放宽 vet；改为不让 Win32 持有/返回 Go 指针，也不把受信任句柄转回 Go 指针。

| 原报错行 | 根因 | 修复 |
| --- | --- | --- |
| `ui_drop_windows.go:64` | `dropFromHandle` 把 Go heap `*winDropTarget` 的地址经 `uintptr` 传回，再 `unsafe.Pointer(h)` 强转 | 删除该强转。`this` 现在指向 `LocalAlloc` 的原生内存块，仅作 COM 标识；回调通过 `map[uintptr]*winDropTarget`（`dropTargets`，有互斥保护）按该地址查回 Go 状态，不解引用 Go 指针 |
| `ui_drop_windows.go:103` | 把 COM 的 `riid` 地址直接转成 `*windows.GUID` | 用 `readWinMemory(riid, &iid)` 把 GUID 复制进有类型的 Go 局部值再比较 |
| `ui_drop_windows.go:110` | 把 COM 的输出 `ppv` 地址直接当 `*uintptr` 写入 | 校验 IID 后用 `writeWinMemory(ppv, &this)` 只写入原生 COM 对象地址，再 AddRef |
| `ui_drop_windows.go:138,140,142` | 直接解引用 OLE 的 `effect` 指针并写回 | 用 helper 读入 `uint32` 局部值，按原 DROPEFFECT 规则（COPY=1）生成值，再 helper 写回 |
| `ui_drop_windows.go:204,208` | 直接把 COM 对象/vtable 槽的地址转成 `*uintptr` | 用 helper 读 `vtbl` 和函数槽；只把得到的函数地址（整数）传给 `syscall.SyscallN` |
| `ui_windows.go:584` | `WM_GETMINMAXINFO` 把 Win32 的 `lParam`（非 Go 内存）直接转成 `*minMaxInfo` | 读入 `minMaxInfo` 局部值、改 `MinTrackSize`、写回原 `lParam` 地址 |
| `ui_windows.go:666` | `WM_DPICHANGED` 把 `lParam` 直接转成 `*winRect` | 读入 `winRect` 局部值后再调用 `SetWindowPos` |

新增 [winmem_windows.go](../internal/sendui/winmem_windows.go) 的 `readWinMemory`/`writeWinMemory` 是唯一把 Win32 提供的地址当内存访问的边界：地址保持 `uintptr`，通过 `golang.org/x/sys/windows.ReadProcessMemory`/`WriteProcessMemory` 复制到类型化的 Go 局部值；`unsafe.Pointer` 只从该局部值取得 `*byte`，绝不把地址转回 `unsafe.Pointer`。这些调用只用于 Win32 的 `lParam`、COM 调用者缓冲区和 `LocalAlloc` 内存，不用于 Go 堆/栈对象。

COM 对象本身已改为先 `LocalAlloc` 保存一张回调表，再分配只含 vtable 指针的原生对象；`RegisterDragDrop` 收到的是 `LocalAlloc` 地址，Go 状态在全局 map 中。AddRef/Release 计数、引用归零时 `LocalFree` 以及初始化失败回滚均保持显式。没有把 HDROP/HANDLE/HWND 误当指针的条目：HDROP 仍只是传给 `DragQueryFileW` 的整数句柄。

新增 [winmem_windows_test.go](../internal/sendui/winmem_windows_test.go)，覆盖 `readWinMemory`/`writeWinMemory` 的往返，以及原生 COM 对象 vtable/QueryInterface 返回地址/AddRef/Release 生命周期。

### 2.4 最终离线验证

全部 Go 命令在本地工具链上执行，设置 `GOTOOLCHAIN=local`、`GOPROXY=off`、`GOSUMDB=off`、`GOFLAGS=-mod=vendor`；测试/构建 `CGO_ENABLED=0`。只有 Windows 的 `go test -race` 按约定在该命令进程临时 `CGO_ENABLED=1` 并指向绝对路径的 MinGW `gcc.exe`。没有下载、没有网络重试。

| 门禁 | 最终结果 |
| --- | --- |
| `go test -count=1 ./...` | PASS |
| `go test -count=1 -tags=browser ./...` | PASS（含本机 Edge 回归） |
| `go test -count=1 -tags=testfaults ./...` | PASS |
| `go vet ./...` | PASS，0 输出 |
| `gofmt -l .` | PASS，0 个文件 |
| `go mod verify` | PASS，all modules verified |
| `go test -race -count=1 ./...` | PASS |
| 修复后定向 `go test -count=1 ./internal/sendui ./internal/sendpc ./internal/startcli ./internal/server ./internal/upload` | PASS，五个包全部通过 |

`go test -tags=browser` 使用同源页面与本地 Edge，不访问公网；`testfaults` 只在测试构建读取故障注入环境变量；生产 exe 不包含该路径（验收亦确认）。

### 2.5 真实 exe 验收

最终验收由 `go run -mod=vendor ./cmd/acceptance -binary dist/vapralan.exe -large 1GiB -repo .` 对 33bf3e77…879d exe 运行并重新生成 [acceptance-results.md](acceptance-results.md) / [acceptance-results.json](acceptance-results.json)。结果为：

- **29 PASS / 0 FAIL / 1 SKIP / 11 UNVERIFIED**。JSON 的 `binarySha256` 等于最终 exe。
- 默认 `start` 检查 `start_default_window_only_no_browser` 通过：3 秒 settle 始终恰好一个可见 `VapraLanSendWindow`，无 msedge/chrome/firefox/rundll32 子进程，stderr 无 token；显式 `-no-open` 仍被接受。
- `all_mode_window_gdi_qr_bitmap` 通过：实际 GDI 像素在 100/150/200% 及 800×1200 上下堆叠布局下都经 gozxing 解码为准确的 `UPLOAD_URL` / `SEND_PAIR_URI`。这是实际绘制位图，不是 SVG 检查。
- 最新实测：普通 1 GiB 上传 21,121ms、服务峰值 64 MiB；独立 send 1 GiB 5,542ms、PC 30 MiB / 模拟手机 83 MiB；同一次 start 并发 1 GiB 上传 15,759ms 与发送 6,236ms 重叠，PC 39 MiB / 模拟手机 83 MiB；均保持源/回执/落盘 SHA-256 一致且峰值低于 128 MiB。
- 唯一 SKIP 是非管理员身份下不实际写防火墙规则（`all_mode_firewall_not_elevated`）；没有伪造。真实手机/真实 Windows 鼠标交互等保持 UNVERIFIED。

### 2.6 最终性能观察（替换暂停前的中间构建数据）

本轮最终实测使用 33bf3e77…879d exe、1 GiB = 1,073,741,824 字节；原始 JSON 为 [perf-ui-round-main.json](perf-ui-round-main.json)、[perf-ui-round-send-r1.json](perf-ui-round-send-r1.json)、[perf-ui-round-send-r2.json](perf-ui-round-send-r2.json)、[perf-ui-round-send-r3.json](perf-ui-round-send-r3.json)，合并文件为 [perf-ui-round-after.json](perf-ui-round-after.json)。这些文件已由本轮 33bf3e77…879d 数据覆盖，不再使用暂停前的中间构建数据。

**页面（Edge headless；每个地址 5 个样本，3 个同源资源，external=0；中位数 ms）**

| 地址 | TTFB | DOMContentLoaded | load |
| --- | ---: | ---: | ---: |
| loopback | 3.8 | 23.1 | 24.5 |
| RFC1918 LAN | 4.1 | 31.5 | 32.7 |

**HTTP 上传（真实 exe，1 GiB；顺序 256×4 MiB）**

| 指标 | 本轮数值 |
| --- | ---: |
| 总耗时 / 吞吐 | 12,415.410 ms / 86.48 MB/s |
| init / complete | 6.594 / 4,598.279 ms |
| 每片平均 / p50 / p95 | 30.51 / 25.38 / 77.49 ms |
| 服务峰值工作集 | 19.97 MiB |
| 新建 / 复用连接 | 1 / 257 |
| SHA-256 一致 | 是 |

**Edge 端到端与 JS SHA-256（1 GiB）**

| 指标 | 本轮数值 |
| --- | ---: |
| 浏览器上传总耗时 / 吞吐 | 94,373.405 ms / 11.38 MB/s |
| 页内 SHA 耗时 / 占比 | 15,981.5 ms / 16.93% |
| 独立纯 JS SHA-256 | 9,656.2 ms / 111.20 MB/s |
| 上传结果 / SHA 一致 | done / 是 |

**TCP 发送（PC → Go 模拟手机；三次隔离进程，取 elapsedMs 中位）**

| 指标 | 本轮数值 |
| --- | ---: |
| 三次 elapsedMs（r1/r2/r3） | 9,374.300 / 5,204.645 / 8,239.804 ms |
| 中位耗时 / 吞吐 | 8,239.804 ms / 130.31 MB/s |
| 帧数 / 帧大小 / 平均每帧 | 256 / 4 MiB / 32.15 ms |
| PC / 模拟端峰值工作集 | 17.91 / 48.07 MiB |
| SO_SNDBUF 请求→接受 / TCP_NODELAY | 0→65,536 B / 是 |
| SHA-256 一致 | 是 |

合并文件 `perf-ui-round-after.json` 从全量 main 文件复制结构和页面/上传/浏览器结果，只把 `tcpSend` 替换为三次隔离运行的中位样本（本轮为 r3），并记录 `tcpSendRunsElapsedMs` 与来源说明；全量 main 中的 in-run send 数字只作原始参考，不作为规范中位。`perfbench` 在写文件前检查不含活动 token/URL。

这些是单机、单次采样为主的观察值；本轮改动目标是默认不再启动浏览器、避免无谓重绘，不是传输算法提速。最终测量中 HTTP、浏览器上传与 TCP 中位较旧轮有波动（TCP 三次跨度 5.20–9.37s），因此**不把本轮数字宣称为传输速度提升，也不据此改协议、4 MiB 分片或发送缓冲默认值**。完整样本和原始计时以 JSON 为准。

### 2.7 后续补充：Public 网络诊断

- `windiag.PublicNetworkWarning` 明确输出：“如果当前网络配置文件是 Public，Windows 防火墙的 private/domain 入站规则不生效，手机无法上传或连接电脑。请到 Windows 设置 > 网络和 Internet > 当前 Wi-Fi 属性 中把网络类型改为“专用”。程序不会自动添加 Public 规则。”
- `windiag.Format`（独立上传与 `start` 的启动诊断、本地页 advice 共用）检测到 Public 时增加该提示，并把精确设置路径加入建议。`send` 的启动诊断同样输出该提示；`firewall` 命令及 `-allow-firewall` 的失败/确认提示也追加该提醒。
- 这次只修改诊断文案/提示，不修改网络配置，也不改变 `AllowRuleArgs`：仍为 `profile=private,domain`，不自动添加 Public 规则。README、architecture、SECURITY 与 AGENTS 明确：如果未来要支持 Public，必须同时用 `RemoteAddress` 限定 RFC1918 网段并在文档说明风险；不能只把 profile 扩成 Public。
- 测试新增/扩展：`TestParseAndFormatBlockedPublicNetwork` 断言 Public 警告、路径和不自动添加规则；`TestPrivateNetworkHasNoPublicWarning`、`TestSendDiagnosticsIncludePublicWarning` 等确认 Private 不误报、send 诊断同样覆盖。完整离线 Go 门禁复跑通过；验收与性能已针对本次 33bf3e77…879d 构建重新生成，计数仍为 **29 PASS / 0 FAIL / 1 SKIP / 11 UNVERIFIED**。

## 3. B：iOS 接收端源码工程与 CI

- [ios/VapraReceiver.xcodeproj](../ios/VapraReceiver.xcodeproj) 是原生 SwiftUI/UIKit + Network.framework（`NWConnection`）+ AVFoundation 扫码 + CryptoKit 增量 SHA-256 的 `Vapra Receiver` 工程；Bundle ID `com.vapralan.receiver.ios`，最低 iOS 15、仅 iPhone。App target 与 XCTest target 两个，9 个 App Swift 文件、3 个测试文件、共 17 个 XCTest 方法。
- 只主动连接严格 RFC1918 IPv4 字面量，不监听、不做 DNS、不访问互联网；兼容 send v1 的帧长度、4 MiB 分片、hello/token、file_begin/chunk/file_end/file_ack、cancel/retry/heartbeat。先写 App 私有临时文件并增量 SHA-256，校验通过后同卷原子 move 到 Documents/VapraLan；重名 `name(1).ext`，不覆盖；失败删除临时文件。UI 明示保持前台、锁屏会挂起、断线最多 5 次退避（1→2→4→8 秒）、TOKEN_INVALID 要重新扫码。
- 静态预检（不等同编译，本次已重跑）：12 个 Swift 文件均被 tree-sitter 解析、无 ERROR；`.xcodeproj/project.pbxproj` 可被 PBX 解析库加载并枚举 2 个 target，24-hex 对象引用闭合；Info.plist、Assets JSON、workflow YAML 可解析；未见证书/私钥。
- [.github/workflows/ios-ci.yml](../.github/workflows/ios-ci.yml) 在 `macos-latest` 上动态选择可用 iPhone Simulator，然后运行 `xcodebuild test ... CODE_SIGNING_ALLOWED=NO`；它尚未在 GitHub 上运行，**不能预先记 PASS**。Windows 本机没有 Xcode/iOS SDK：模拟器构建与 XCTest 为 **BLOCKED**，没有 IPA；真机安装/签名/权限/前后台/真实 1 GiB 为 **UNVERIFIED**。详见 [ios/README.md](../ios/README.md)。

## 4. C：GitHub 打包、验证与本地 Git

- [scripts/package-release.ps1](../scripts/package-release.ps1) 在进程内设置 `CGO_ENABLED=0`、`GOOS=windows`、`GOARCH=amd64`，以 `-trimpath -buildvcs=false` 构建 exe，复制 APK、生成仅源码的 iOS zip、README/SECURITY/docs/RELEASE_NOTES 与 SHA256SUMS 到 `release/<label>/`。打包前校验 `acceptance-results.json` 的 binarySha256 与当前 exe 一致，并拒绝含 FAIL 的验收结果；不生成 IPA。
- iOS 源码 zip 现在手工写入正斜杠条目，避免 Windows PowerShell 旧 API 生成反斜杠路径，便于 macOS 解压；归档只含 `ios/` 源码、工程和资源，不含 DerivedData 或用户状态。
- 打包命令：`powershell.exe -NoProfile -ExecutionPolicy Bypass -File scripts/package-release.ps1 -Version v0.2.0-preview.1 -GoExe <本地 go.exe>`（子进程一次性 Bypass，没有改机器执行策略；环境 `GOTOOLCHAIN=local GOPROXY=off GOFLAGS=-mod=vendor`）。发布目录为 `E:\Vapra\release\v0.2.0-preview.1\`；`vapralan.exe` 的哈希仍是 `33bf3e7702013951b8b6dea8b409d05a4ebdbabc7299ac9b3aa522dcf0ff879d`。
- [scripts/verify-release.ps1](../scripts/verify-release.ps1) 已由打包脚本调用并通过：逐文件 SHA-256 校验、拒绝缺项/未列项/路径越界。根 `RELEASE_NOTES.md` 由模板和本轮 acceptance 计数生成；`release/` 与大二进制由根 `.gitignore` 排除，不进入 Git 历史。
- 本地 Git：`master` 已有本地提交；未添加 remote，未 push，未创建 GitHub Release，未添加 LICENSE。下一步需由仓库所有者配置 remote 后 `git push` 并创建 Release；本报告不声称任何远端状态。

## 5. 已知边界

- 真手机、公网中继/P2P、真实 Windows Explorer 拖拽/悬停/托盘鼠标实测仍不能由本机自动结果替代；按原清单标为 UNVERIFIED 或 BLOCKED。
- iOS 构建/测试必须等 macOS runner；本轮没有伪造 IPA 或 XCTest PASS。
- 非管理员防火墙项是 SKIP。
- 无 LICENSE；没有获授权不添加。无 remote/凭据时只做本地 commit 与本地 release 包，不 force push。
## 6. 本轮后续补充：文件夹拖拽与流式 ZIP

- PC 浮窗（整合与独立 send）新增顶部明显拖拽区/悬停高亮和“选择文件夹”按钮；普通文件直接发送，文件夹由 `internal/sendzip` 以 `archive/zip` 流式写入发送专用暂存目录（默认 `%LOCALAPPDATA%\VapraLan\send-staging`），完成后转为普通文件队列任务走原 send v1。队列显示打包百分比、临时 ZIP 大小、原名与最终 ZIP 名；同名依次 `folder.zip`、`folder(1).zip`，手机已有同名文件仍由既有 `name(1).ext` 规则避让。
- ZIP 条目为相对正斜杠路径，保留空目录/Unicode；不跟随符号链接、重解析点、目录联接。`ARCHIVE_READ_FAILED`（共享占用等）、`REPARSE_POINT_NOT_FOLLOWED`、`DISK_FULL`、`FILE_TOO_LARGE` 等失败明确可见且不留下半包；取消 packing 会取消上下文并在成功后清理；成功/失败/取消/关闭都会清临时 ZIP，`Close`/在启动时清发送暂存残留。
- `/local/<token>`（start 模式）新增本地发送拖拽区、文件/文件夹选择与取消导入；普通文件走回环同源原始流 API 直接入发送队列（不写上传目录），文件夹由 Edge/Chromium `webkitGetAsEntry()` 逐项流式上传、Go 服务端流式写 ZIP 后入队。API 要求回环、有效 token、Origin/Sec-Fetch-Site 同源，严格拒绝绝对路径、`..`、反斜杠、控制字符和重复条目；取消/失败清临时 ZIP。`webkitdirectory` 不能提供完全空目录的浏览器限制与回退已在 README/architecture 说明；状态区轮询仅页面可见时运行。
- 自动化：`internal/sendzip`（结构/Unicode/空目录/路径/超限/取消/junction/锁定/磁盘满映射）、`internal/sendpc`（目录 E2E、成功清理、失败重试、重名和手机已存在文件）、`internal/server`（本地 API 安全校验、ZIP、取消/状态）、`internal/sendui`（打包状态/布局）与全量门禁全部通过；真实 Explorer 拖拽与真实手机保存 ZIP 仍 UNVERIFIED。
