# HANDOFF — Vapra LAN 本轮收尾状态

更新：2026-12-24（Asia/Shanghai）。暂停已解除；本轮在离线约束下完成收尾。所有后台作业已结束。

## 最终产物与验收

- 分支 `master`，本地 Git 提交已创建（见 `git log -1`）；未配置 remote，未 push。
- `dist/vapralan.exe`：SHA-256 `b0e87184654dc5df58e24e05695d9729c94bb3490433a27ef0c62ee802a2b0bc`，16,643,584 字节，`CGO_ENABLED=0`、`-trimpath -buildvcs=false -mod=vendor`。
- APK 未改：`1e4e256bda5b051e13785dc85a9dba9ecf98c90272807568ecbeb26d2718c061`，3,600,932 字节。
- 最终真实 exe 验收：**29 PASS / 0 FAIL / 1 SKIP / 11 UNVERIFIED**；`docs/acceptance-results.json` 的 `binarySha256` 等于上述 exe。SKIP 是非管理员防火墙未执行；真机/真实鼠标项 UNVERIFIED。
- 最终离线 Go 门禁全部通过：普通、`-tags=browser`、`-tags=testfaults`、`go vet ./...`（0 输出）、`gofmt -l .`（0 文件）、`go mod verify`、`go test -race ./...`（仅该命令临时 cgo + MinGW）。未加 nolint，未放宽 vet。
- `go vet` 修复：`internal/sendui` 的 COM `this` 改存于原生 `LocalAlloc` 对象并以 Go map 找回状态；Win32 `lParam`/COM 调用者缓冲区通过 `winmem_windows.go` 的进程内存 helper 复制进类型化局部值；新增 `winmem_windows_test.go`。完整 10 行对照见 `docs/pc-ui-release-report.md`。

## 数据与发布

- 最终 b0e 数据已覆盖 `docs/perf-ui-round-{main,send-r1,send-r2,send-r3,after}.json`；合并文件 `perf-ui-round-after.json` 的规范 TCP 是三次隔离运行中位（7,133.392 ms / 150.52 MB/s），不再引用暂停前中间构建数据。单机采样有波动，不宣称传输提速；报告有完整表与限制。
- `docs/pc-ui-release-report.md` 已补齐，README/performance-report/acceptance 的最终哈希与验收数字已对齐。
- `release/v0.2.0-preview.1/` 已由脚本生成并校验；包含 exe、APK、iOS 源码 zip、README/SECURITY/docs、`RELEASE_NOTES.md`、`SHA256SUMS.txt`；未生成 IPA。根 `RELEASE_NOTES.md` 已生成。
- 打包修复：`package-release.ps1` 校验 acceptance 哈希并拒绝 FAIL；iOS zip 用手工写入的正斜杠条目并做路径校验；两次失败后已修复并成功重跑（未改机器执行策略，仅子进程一次性 `-ExecutionPolicy Bypass`）。
- 本地工具链仍是仓库外临时目录的 Go 1.27.5、vendor、JDK 21、Android SDK、MinGW；本轮未下载工具，未跑 Gradle/Android 构建。

## B（iOS）与剩余边界

- iOS 源码工程、17 个 XCTest 方法、`.github/workflows/ios-ci.yml` 已写完并静态预检；Windows 无法运行 `xcodebuild`，本机编译/XCTest/模拟器 = **BLOCKED**，无 IPA。真机安装/签名/权限/前后台/1 GiB = **UNVERIFIED**；CI 尚未在 GitHub 运行。
- 真实 Explorer 拖拽/悬停、真实托盘鼠标点击、真手机与公网等仍为 UNVERIFIED/BLOCKED。未添加 LICENSE。
- 下一步仅需仓库所有者：添加 remote → `git push` → 按 `RELEASE_NOTES.md` 创建 Release；当前没有 push、tag 或位于远端的 GitHub Release，也不能声称已运行 iOS CI。
