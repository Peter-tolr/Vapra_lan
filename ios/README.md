# Vapra Receiver iOS（原生 Swift）

本目录是 **PC → iPhone** 的接收端工程，目标功能与 Android Vapra Receiver 对等：电脑运行 `vapralan.exe send`（或 `vapralan.exe start` 的发送角色）后，iPhone **主动连接** PC 的局域网发送端口，接收文件。iPhone → Windows 的网页上传继续由现有浏览器页面负责；本 App 不提供上传、不监听端口、不访问互联网，也不做远程/P2P。

## 当前状态（2026-12-24，Asia/Shanghai）

- 原生 Swift 工程、Info.plist、Assets、17 个 Swift XCTest 方法、macOS CI workflow 已写入。
- **不是已编译、已安装或已签名产物。** 当前 Windows 工作机没有 Xcode / iOS SDK，无法运行 `xcodebuild`，所以本机编译、模拟器测试和真机 IPA 均为 **BLOCKED / UNVERIFIED**，没有伪造 IPA 或构建成功。
- [.github/workflows/ios-ci.yml](../.github/workflows/ios-ci.yml) 将在 `macos-latest` 上运行 `xcodebuild` 的模拟器构建和 XCTest（`CODE_SIGNING_ALLOWED=NO`）；该 workflow 尚未在 GitHub 运行，不能预先称为 PASS。
- 真机安装、扫码、相机/本地网络权限、前后台/锁屏和真实 1 GiB 接收仍是 **UNVERIFIED**。

## 打开与构建

工程：[VapraReceiver.xcodeproj](VapraReceiver.xcodeproj)；共享 scheme：`VapraReceiver`。

```sh
# 在 macOS + Xcode 15 或更新版本，例如在仓库根目录：
xcodebuild -project ios/VapraReceiver.xcodeproj -scheme VapraReceiver \
  -sdk iphonesimulator -destination 'generic/platform=iOS Simulator' \
  CODE_SIGNING_ALLOWED=NO build

# 选择已安装的具体 iPhone 模拟器后运行测试（CI 会动态选择第一个可用 iPhone）
xcrun simctl list devices available
xcodebuild -project ios/VapraReceiver.xcodeproj -scheme VapraReceiver \
  -destination 'platform=iOS Simulator,name=iPhone 16' \
  CODE_SIGNING_ALLOWED=NO test
```

- Xcode 工程：`VapraReceiver` app（Bundle ID `com.vapralan.receiver.ios`，最低 iOS 15，仅 iPhone）与 `VapraReceiverTests` XCTest target。
- 真机签名需要自己的 Apple Development 证书和 provisioning profile；本仓库不含证书、私钥或 profile，也没有启用签名发布 workflow。配置可参考 workflow 注释里的 secret 名称，但不要把任何 base64 证书/token 提交到 Git。
- 最低 iOS 15；Swift 5 语言模式；无 CocoaPods/SPM 第三方包，无 Flutter/React Native/Node/WebView。扫码用 AVFoundation，连接用 Network.framework（`NWConnection`），增量摘要用 CryptoKit，界面用 SwiftUI/UIKit。

## 配对与网络边界

1. PC 浮窗二维码内容保持现有 v1：

   ```text
   vapralan://pair?v=1&host=<PC RFC1918 IP>&port=<发送端口>&token=<一次性 token>&name=<PC名>
   ```

2. 可在 App 内用 AVFoundation 扫二维码，也可手动输入 host / port / token；iOS 也注册 `vapralan` URL scheme 以接受有效配对链接。
3. `Pairing.parse` 严格解析 URI；只接受 RFC1918 IPv4 字面量：`10/8`、`172.16/12`、`192.168/16`。拒绝公网、回环、`100.64/10`、链路本地、IPv6、主机名、带前导零的数字段及无效端口/token。
4. `NWConnection` 只主动连接 `host:port`，从不监听端口。token 只在内存中用于 `hello` 握手；不写入日志、诊断、文件或 Git。每次 PC 重启 token 会变，旧 token 需要重新扫码。
5. 本地网络是 iOS 隐私权限：首次连接时系统可能弹窗，Info.plist 已包含 `NSLocalNetworkUsageDescription`。相机只用于扫 QR，`NSCameraUsageDescription` 已包含。没有申请定位、联系人、照片、通知或其他无关权限。

## 发送 v1 协议兼容

`VapraReceiver/Model/Wire.swift` 和 `Receiver/ReceiverEngine.swift` 与现有 PC `sendproto` v1 / Android `Wire.kt` 同规则，没有升级协议或改配对 URI：

- 4 字节大端长度前缀，帧长 2..4 MiB+64 KiB；kind 1 为 JSON 控制（≤64 KiB），kind 2 为分片。
- 手机先发 `hello{v:1,token,device}`；校验 PC 的 `hello_ok{v:1,chunkSize:4194304,maxFileBytes}`；`TOKEN_INVALID` / `VERSION_UNSUPPORTED` 停止自动重试并提示重新扫码。
- 串行接收 `file_begin{id,name,size}` → `chunk{id,index,length}`（4 MiB 分片，序号/长度严格校验） → `file_end{id,sha256}`；先写 App 私有临时目录并增量 SHA-256，双方摘要一致后才原子发布。
- 校验/写入失败、截断帧、摘要不一致均删除临时文件并回 `error`（如 `CHECKSUM_MISMATCH`、`CHUNK_INVALID`、`WRITE_FAILED`），绝不发布半文件。
- `file_ack` 返回实际 `savedName`、`savedPath`、`size`、`sha256`；实现 `cancel`/`cancel_ack`、`retry`、`error`、`heartbeat`/`heartbeat_ack`。断线时当前文件回到“等待重连”，重连后 PC 从当前文件开头重发；后续队列不被单件失败阻塞。
- PC 端同一时刻只连接一台手机；第二个连接由 PC 返回 `PHONE_BUSY`。本 App 不会尝试抢占健康连接。
- 断线自动重连是**有限退避**：1→2→4→8 秒（封顶 8 秒），最多 5 次；耗尽后 UI 显示“连接已暂停”，由用户点“重试连接”。身份/版本错误不自动重试，直接要求重新扫码。
- 接收中每 5 秒发 heartbeat；连续 90 秒无电脑数据或心跳失败视为连接失效并走上述重连。保持前台是必要条件。

## 文件保存

- 临时文件：`FileManager.default.temporaryDirectory/vapralan-receive`（App 私有）。App 启动清理上次异常结束可能遗留的私有暂存；不把它当作成品。
- 校验通过后用同容器内的 `FileManager.moveItem` 原子改名发布到 `Documents/VapraLan`。
- 重名绝不覆盖：按 `name(1).ext`、`name(2).ext`… 选择（`.env` → `.env(1)`）；写入前再检查目标存在，失败不当作成功。`savedName` 会通过 `Pairing.sanitizeFileName` 再确认，确保符合 PC `filename.Sanitize`。
- 文件名规则与 PC 相同：拒绝路径/分隔符/盘符/Windows 保留名/尾随点空格/非法字符，移除 C0/C1 控制与 bidi 控制字符，保留普通 Unicode，长度按 UTF-16 码元 ≤255，不检查 MIME、不解析、不执行、不转码。
- 本 App 的 `Info.plist` 设置 `UIFileSharingEnabled=YES` 与 `LSSupportsOpeningDocumentsInPlace=YES`；在“文件”App → 我的 iPhone → Vapra Receiver → VapraLan 可查看/导出。iOS 不允许直接写系统公共 Downloads；UI 显示的是 App Documents 中实际绝对路径（沙盒路径），并支持复制路径。

## 页面与体验

- 连接状态卡：等待配对 / 连接中 / 已连接 / 自动重连 / 需要重新扫码 / 已暂停 / 已停止，显示 PC 名、host:port 和当前网络类型。
- “扫码配对”（AVFoundation）与“手动输入”（host、port、token、可选 PC 名）；无效输入立即提示。
- 接收队列：每文件名称、大小、进度条、百分比、状态颜色；接收中可取消，失败/取消可重试；完成后显示实际保存名、完整绝对路径、SHA-256 校验一致结论和摘要，提供复制路径。
- 顶部可停止连接、重试连接、清除已结束条目；底部固定说明 Files App 位置与前台/锁屏限制。
- 后台/锁屏/切 App 后 iOS 会挂起 TCP；本工程不申请后台模式，**不保证**后台、锁屏或切 App 继续接收。请保持前台点亮屏幕；回到前台可手动重试或等待有限自动重连。

## 测试与 CI

`VapraReceiverTests`（17 个 XCTest 方法，需 macOS 执行）：

- `PairingTests`：URI 解析/百分号编码、v1 固定字段、拒绝非 vapralan/错误版本/公网与 `100.64` 等、严格 RFC1918、手动输入、文件名清洗与路径遍历、UTF-16 长度边界、`name(1).ext` 重名规则。
- `WireTests`：帧往返、分片 JSON/原始字节、增量重组、最大帧边界、超过最大/过小长度、截断帧 EOF、chunk 头长度/序号/长度/空 payload/错误 kind、过大控制帧。
- `SHA256AccumulatorTests`：`abc` 已知向量、分段输入与空输入已知向量。

workflow（`.github/workflows/ios-ci.yml`）步骤：checkout → 打印 Xcode 版本 → 用 `xcrun simctl list` 动态选择可用 iPhone 模拟器 → `xcodebuild test ... CODE_SIGNING_ALLOWED=NO`。只有 macOS 构建和测试可用后才算代码编译 PASS；Windows 本地无法给这个结论。GitHub 上 workflow 尚未运行，当前本地构建状态是 **BLOCKED**。真机安装、扫码、权限、前后台、真实 1 GiB 是 **UNVERIFIED**。

## 已知限制 / BLOCKED

- 本机 Windows 无 Xcode/iOS SDK/模拟器：模拟器编译、XCTest 运行：BLOCKED，等待 macOS runner。
- 真机 IPA：需 Apple 证书和 provisioning profile，当前未配置，BLOCKED；仓库不含任何证书/私钥。未生成或伪造 IPA。
- 真机安装、扫码、相机/本地网络权限、锁屏/后台/切 App、真实 Wi-Fi 1 GiB：UNVERIFIED。
- App Store 上架/隐私申报、发布签名、TestFlight 不在本轮范围；没有擅自添加许可证。
- iOS 无法写公共 Downloads；只保存到 App Documents/VapraLan 并通过 Files 共享。
