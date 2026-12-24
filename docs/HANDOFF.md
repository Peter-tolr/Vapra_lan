# HANDOFF — Vapra LAN 本轮收尾状态

更新：2026-12-24（Asia/Shanghai）。暂停已解除；本轮在离线约束下完成收尾。所有后台作业已结束。

## 最终产物与验收

- 分支 `master`，本地 Git 提交已创建（见 `git log -1`）；未配置 remote，未 push。
- `dist/vapralan.exe`：SHA-256 `33bf3e7702013951b8b6dea8b409d05a4ebdbabc7299ac9b3aa522dcf0ff879d`，16,961,024 字节，`CGO_ENABLED=0`、`-trimpath -buildvcs=false -mod=vendor`。
- APK 未改：`1e4e256bda5b051e13785dc85a9dba9ecf98c90272807568ecbeb26d2718c061`，3,600,932 字节。
- 最终真实 exe 验收：**29 PASS / 0 FAIL / 1 SKIP / 11 UNVERIFIED**；`docs/acceptance-results.json` 的 `binarySha256` 等于上述 exe。SKIP 是非管理员防火墙未执行；真机/真实鼠标项 UNVERIFIED。
- 最终离线 Go 门禁全部通过：普通、`-tags=browser`、`-tags=testfaults`、`go vet ./...`（0 输出）、`gofmt -l .`（0 文件）、`go mod verify`、`go test -race ./...`（仅该命令临时 cgo + MinGW）。未加 nolint，未放宽 vet。
- `go vet` 修复：`internal/sendui` 的 COM `this` 改存于原生 `LocalAlloc` 对象并以 Go map 找回状态；Win32 `lParam`/COM 调用者缓冲区通过 `winmem_windows.go` 的进程内存 helper 复制进类型化局部值；新增 `winmem_windows_test.go`。完整 10 行对照见 `docs/pc-ui-release-report.md`。
- Public 网络诊断：`windiag.Format`、`send` 诊断与 `-allow-firewall` 错误/确认提示明确说明 private/domain 入站规则在 Public 下不生效、手机无法上传，并指引到 Windows“设置 > 网络和 Internet > 当前 Wi-Fi 属性”把网络类型改为“专用”。程序不会自动添加 Public 规则；若未来支持，必须同时用 `RemoteAddress` 限定 RFC1918 网段并记录风险。新增 Public/Private/send 诊断测试；全量门禁、验收和性能已对新构建重跑。
- 拖拽与文件夹 ZIP：PC 整合/独立 send 浮窗都有明显拖拽区和“选择文件夹”；普通文件直接发送不打包，文件夹在发送专用暂存目录流式写 `archive/zip`（相对正斜杠路径、空目录、Unicode，不跟随 symlink/junction），进度和临时 ZIP 大小显示在队列；同名成 `(1).zip`，成功/失败/取消/关闭及启动清临时 ZIP。`/local/<token>` 在 start 模式也有拖拽区、文件/文件夹选择/取消导入；浏览器递归 `webkitGetAsEntry` 逐项流式上传，Go 服务端流式 ZIP 入发送队列。API 严格做回环+token+同源+路径校验，页面隐藏停止轮询。README/AGENTS/architecture/acceptance/report 已更新；真实 Explorer 鼠标拖拽和真实手机保存 ZIP 仍是 UNVERIFIED。

## 数据与发布

- 最终 33bf3e77 数据已覆盖 `docs/perf-ui-round-{main,send-r1,send-r2,send-r3,after}.json`；合并文件 `perf-ui-round-after.json` 的规范 TCP 是三次隔离运行中位（8,239.804 ms / 130.31 MB/s），不再引用暂停前中间构建数据。单机采样有波动，不宣称传输提速；报告有完整表与限制。
- `docs/pc-ui-release-report.md` 已补齐，README/performance-report/acceptance 的最终哈希与验收数字已对齐。
- `release/v0.2.0-preview.1/` 已由脚本生成并校验；包含 exe、APK、iOS 源码 zip、README/SECURITY/docs、`RELEASE_NOTES.md`、`SHA256SUMS.txt`；未生成 IPA。根 `RELEASE_NOTES.md` 已生成。
- 打包修复：`package-release.ps1` 校验 acceptance 哈希并拒绝 FAIL；iOS zip 用手工写入的正斜杠条目并做路径校验；两次失败后已修复并成功重跑（未改机器执行策略，仅子进程一次性 `-ExecutionPolicy Bypass`）。
- 本地工具链仍是仓库外临时目录的 Go 1.27.5、vendor、JDK 21、Android SDK、MinGW；本轮未下载工具，未跑 Gradle/Android 构建。

## B（iOS）与剩余边界

- iOS 源码工程、17 个 XCTest 方法、`.github/workflows/ios-ci.yml` 已写完并静态预检；Windows 无法运行 `xcodebuild`，本机编译/XCTest/模拟器 = **BLOCKED**，无 IPA。真机安装/签名/权限/前后台/1 GiB = **UNVERIFIED**；CI 尚未在 GitHub 运行。
- 真实 Explorer 拖拽/悬停、真实托盘鼠标点击、真手机与公网等仍为 UNVERIFIED/BLOCKED。未添加 LICENSE。
- 下一步仅需仓库所有者：添加 remote → `git push` → 按 `RELEASE_NOTES.md` 创建 Release；当前没有 push、tag 或位于远端的 GitHub Release，也不能声称已运行 iOS CI。
