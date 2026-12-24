# Vapra LAN v0.2.0-preview.1 — 本地 Release 候选说明

生成日期：2026-12-24 21:43 +08:00（Asia/Shanghai）。这是本地打包的预发布候选，尚未创建 GitHub Release，仓库当时也没有已配置的 remote 或发布凭据。

## 本轮改动

- **Public 网络提示**：如果当前网络配置文件是 Public，private/domain 入站规则不生效，手机无法上传；启动诊断及防火墙错误/确认提示会明确说明，并指引到 Windows“设置 > 网络和 Internet > 当前 Wi-Fi 属性”中把网络类型改为“专用”。程序不会自动添加 Public 规则；未来如支持 Public 规则，必须同时用 `RemoteAddress` 限定 RFC1918 网段并说明风险。
- **文件/文件夹拖拽发送**：统一浮窗与独立 send 窗口有可见拖拽区（悬停高亮）和“选择文件夹”；普通文件仍直接走 send v1 不打包，文件夹用 Go `archive/zip` 流式写入发送暂存中的唯一临时 ZIP（相对正斜杠路径、保留子目录/空目录/Unicode，不跟随符号链接/重解析点/目录联接），队列显示打包百分比、临时 ZIP 大小、原名和最终名；同名生成 `文件夹(1).zip`，成功后仍按手机原有不覆盖规则保存。成功/取消/失败/关闭及启动会清理临时 ZIP，`-max-file-bytes` 等错误可见。`start` 的本地管理页 `/local/<token>` 也有发送拖拽区和文件/文件夹/取消按钮：普通文件走回环同源流 API 直接入发送队列，文件夹由 Edge/Chromium `webkitGetAsEntry()` 逐项上传、Go 服务端流式打 ZIP，失败/超限/取消清理临时包；不支持或权限拒绝会提示改用 PC 浮窗或“选择文件夹”，`webkitdirectory` 不暴露完全空目录的限制已写明。手机只把 ZIP 当普通文件保存，不自动解压。真实 Explorer 鼠标拖拽/真实手机保存 ZIP 仍 UNVERIFIED。
- **PC 默认只显示浮窗**：`vapralan.exe start` 默认不再自动打开本地页或 Edge；只创建一个统一 Win32 浮窗。需要自动打开仅回环本地管理页时显式传 `-open-page`；旧脚本的 `-no-open` 仍被接受且保留不打开含义。`vapralan.exe` 默认上传入口和 `vapralan.exe send` 的既有行为不变。
- **浮窗 UI 重构**：顶部状态条（上传/发送就绪、仅局域网、当前手机、上传目录摘要）；上传与发送双二维码卡片分组、固定中文标签；独立发送队列显示名字、大小、进度条、彩色状态和保存路径，支持取消/失败重试/完成复制路径、滚轮滚动和收起展开；底部固定“选择文件 / 选择文件夹 / 打开管理页 / 最小化到托盘 / 退出”操作栏，顶部新增可见拖拽区。二维码仍为大尺寸可扫、整数 module、四 module 静区，支持放大与复制链接/配对文本。
- **窗口体验**：可调整大小，窄窗口使用上下堆叠卡片；Per-Monitor-V2 DPI 与 `WM_DPICHANGED` 字体重建；位置/大小只保存 x/y/w/h 到用户配置，不含 token；关闭或最小化隐藏到托盘，左键双击切换显示、右键菜单含显示/打开管理页/退出；保持拖入文件高亮和原生多选。
- **性能调优**：移除 start 默认启动浏览器开销；浮窗隐藏后不再进行无谓重绘；可见时以状态签名决定是否重绘，进度重绘按约 110ms 时间节流、字节状态变更同样受节流，完成/失败/校验/断线等终止性状态走立即重绘；上传模板继续预渲染，二维码对象缓存复用，发送队列的 UI 状态更新用非阻塞单槽通知通道合并。
- **iOS 原生接收工程**：`ios/VapraReceiver.xcodeproj` 是 SwiftUI/UIKit + Network.framework + AVFoundation + CryptoKit 的 PC → iPhone 接收端工程，Bundle ID `com.vapralan.receiver.ios`，最低 iOS 15；只主动连接严格 RFC1918 IPv4 的电脑发送端口，不监听、不访问互联网。扫码/手动配对、进度、取消、失败重试、完成路径与 SHA-256 展示、Files App 导出、有限退避重连均已写入源码和 17 个 XCTest 方法；不含 Flutter/React Native/Node/WebView。
- **GitHub 发布准备**：新增根 `.gitignore`（排除 exe/APK/IPA、工具链、证书/私钥、本地 token、缓存、日志）、`SECURITY.md`、`scripts/package-release.ps1`、`scripts/verify-release.ps1`、macOS 的 iOS CI workflow。大二进制只作为 Release 附件，不进入 Git 历史。未添加 LICENSE，许可证选择留给仓库所有者。

## 启动方式

```text
dist\VapraStart.cmd                  # 默认只显示统一浮窗，不加防火墙规则
dist\vapralan.exe start              # 同上；不自动打开本地页
dist\vapralan.exe start -open-page   # 显式自动用系统浏览器打开仅回环管理页
dist\vapralan.exe start -allow-firewall   # 管理员显式放行两个实际端口
dist\vapralan.exe send               # 独立 PC → 手机发送（原行为保留）
dist\vapralan.exe                    # 独立上传 / 可选远程中继（原行为保留）
```

浮窗上两个二维码用途固定：**「手机 → 电脑（浏览器扫码上传）」** 对应 `UPLOAD_URL`；**「电脑 → 手机（在 Vapra Receiver APP 里扫码）」** 对应 `SEND_PAIR_URI`。手机浏览器上传页未改；Android v1 发送协议、配对 URI 和 Android APK 均未改。`-no-window` 仍然只用于自动验收/排障。

## 验证与状态

真实 exe 自动验收：**29 PASS / 0 FAIL / 1 SKIP / 11 UNVERIFIED**。原有验收项保留，并新增默认 start 只出现一个浮窗且 3 秒内无浏览器/rundll32 子进程的检查；GDI 位图验收同时覆盖 800 逻辑像素的上下堆叠布局。非管理员防火墙项仍为 SKIP，没有伪造。

- **iOS 构建 BLOCKED**：当前 Windows 环境没有 Xcode/iOS SDK。`.github/workflows/ios-ci.yml` 将在 `macos-latest` 上用 `CODE_SIGNING_ALLOWED=NO` 运行模拟器构建与 XCTest，但该 workflow 还没在 GitHub 运行。本包**没有 IPA**，也没有编译/签名成功声明。
- **UNVERIFIED（真机）**：真实 iPhone 安装、签名 IPA、相机/本地网络权限、真机扫码、锁屏/后台/切 App 与有限退避重连、真实 Wi‑Fi 1 GiB 接收和 Files App 导出；真实 Windows 资源管理器拖放/悬停高亮和真实托盘鼠标点击；原 Android 真机权限/后台/1 GiB、真实 MediaStore，以及旧真机上传/远程项仍未验证。
- **范围外/BLOCKED**：远程 PC → 手机、P2P/STUN/ICE/WebRTC、账号、云、数据库、mDNS、自动更新；未做 macOS 电脑端。

## 产物与校验和

| 文件 | 字节 | SHA-256 |
| --- | ---: | --- |
| `vapralan.exe` | 16961024 | `33bf3e7702013951b8b6dea8b409d05a4ebdbabc7299ac9b3aa522dcf0ff879d` |
| `VapraReceiver-debug.apk` | 3600932 | `1e4e256bda5b051e13785dc85a9dba9ecf98c90272807568ecbeb26d2718c061` |
| `VapraReceiver-ios-source.zip` | 64941 | `c4254702f5799d2760ee61ef7c80ec2e6cf071f85d5bf500448863212ec3af92` |

`VapraReceiver-debug.apk` 状态：Android debug APK included。APK 是上一轮未改动的 debug 构建，不是本轮重新构建；iOS 只有源码压缩包。`SHA256SUMS.txt` 覆盖本目录所有文件，可用仓库的 `scripts/verify-release.ps1 -ReleaseDir .` 或 `sha256sum -c SHA256SUMS.txt` 校验。

## 已知限制

- LAN 上传 HTTP 与 PC → 手机发送都是局域网明文；不要把 18080/18081 映射到公网。token 只对本次进程有效，旧 token 失效；不要在报告、Git、截图或公开 issue 中粘贴活动 token。
- iOS 后台 TCP 会被系统挂起，App 不申请后台模式；接收需保持前台并点亮屏幕。断线最多自动重试 5 次，退避 1→2→4→8 秒封顶；token 无效会要求重新扫码。iOS 只能写 App Documents/VapraLan，Files App 可见；不能直接写公共 Downloads。
- 本轮没有对 1 GiB 数据路径做新算法或协议升级。性能基准中的桌面/模拟环境数字不代表真机吞吐；最终数据与限制见 `docs/pc-ui-release-report.md` 和附带 JSON。
- 仓库没有 LICENSE；在选择许可证前不要假定可公开再分发。GitHub remote/凭据未配置，本包仅本地生成；owner 后续需添加 remote、push 并创建带附件的 GitHub Release。
