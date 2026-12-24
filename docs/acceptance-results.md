# Vapra LAN 自动验收结果

- 生成时间：2026-12-24T20:18:22+08:00
- 平台：windows/amd64
- 被测 exe SHA-256：`4a7d6bef78242f7157e399652f8c0bd81cfdc3775c1d7a5a3e7b06b372e1b9b8`

所有条目来自真实 exe 的自动验收；真实手机相关项固定列在最后的“未验证”，不冒充通过。

| 状态 | 验收项 | 断言与证据 | 耗时 ms |
| --- | --- | --- | ---: |
| PASS | 独立目录运行并解析机器可读启动行 | UPLOAD_URL/LOCAL_URL/UPLOAD_DIR parsed from stdout; LOCAL_URL is loopback; directory and isolated copy match | 0 |
| PASS | 通过 RFC1918 URL 首字节与完整上传页均小于 1 秒 | LAN HTTP 200 without redirect, TTFB 2 ms, complete 2 ms, same-origin CSS/JS references, security headers present (limit 1000 ms) | 2 |
| PASS | 本地页内联 SVG 经 gozxing 解码等于上传 URL | inline SVG rects rasterized and decoded with gozxing; payload equals startup UPLOAD_URL (value withheld) | 6 |
| PASS | /healthz 秒开纯文本且不泄露信息 | GET /healthz without token returned plain-text ok with security headers and no sensitive content | 0 |
| PASS | Windows 网络配置与 Vapra LAN 规则检测可读 | read-only probe found 1 network profile(s), 3 firewall profile(s), 1 Vapra LAN rule(s) for TCP 18080; rule name would be "Vapra LAN TCP 18080" | 3272 |
| PASS | 页面 CSS/JS 全部 200、data favicon、HEAD 无 body | CSS/JS are same-origin 200 with correct lengths, favicon is a data URI, no inline style/script, and HEAD matches GET headers with zero body | 1 |
| PASS | 无 token 和错误 token 均为 403 TOKEN_INVALID | GET /u/ and POST /u/<wrong>/api/uploads both returned 403 TOKEN_INVALID | 1 |
| PASS | 未列方法返回 405 与 Allow | DELETE on the valid upload path returned 405 and Allow: GET, HEAD | 0 |
| PASS | .. 与绝对路径拒绝且不产生目录外文件 | relative traversal, backslash traversal and an absolute name all returned 400 PATH_TRAVERSAL; outside targets absent | 1 |
| PASS | 超过 -max-file-bytes 才返回 413 FILE_TOO_LARGE | initialize with declared size max+1 returned HTTP 413 FILE_TOO_LARGE before creating a session | 0 |
| PASS | GetDiskFreeSpaceEx 预留 2*size+64MiB 并返回 507 | initialize requiring 2*size+64MiB more than the volume returned HTTP 507 DISK_FULL | 0 |
| PASS | 未到齐的完成请求返回 CHUNK_MISSING | complete without chunks returned 409 CHUNK_MISSING for both indexes | 1 |
| PASS | 零分片文件直接发布并计算空 SHA-256 | size=0 produced totalChunks=0, the empty SHA-256, and an empty file on disk | 5 |
| PASS | 同名第二次生成 name(1).ext 且原文件不变 | duplicate.acceptance.bin kept its first bytes; second upload became duplicate.acceptance(1).bin | 21 |
| PASS | 流式上传 1GiB 后源、响应、落盘 SHA-256 一致 | size=1073741824 bytes, totalChunks=256, source/response/disk SHA-256 all c52ec5909cf37954fcd4e87088cada701e0839d2411598de495f1333373a9d0a, elapsed=11006 ms | 18435 |
| PASS | 1 GiB 上传时服务峰值工作集受控 | GetProcessMemoryInfo PeakWorkingSetSize=64 MiB (limit 128 MiB, file size 1024 MiB) | 0 |
| PASS | 生产 exe 忽略仅 testfaults 存在的故障环境变量 | uploads succeeded while VAPRALAN_TEST_FAULT=put was set; the production build never compiled injection code | 0 |
| PASS | testfaults 构建注入 ENOSPC 返回 507 | separately built -tags=testfaults exe with VAPRALAN_TEST_FAULT=put returned 507 DISK_FULL and left no final file | 6468 |
| PASS | 本地页切换保存目录：新上传落新根，旧进行中上传不丢 | invalid/uncreatable target and client path field refused; local page and log showed the new absolute root; in-flight upload completed under the original root and a new upload landed under the switched root | 159 |
| PASS | 真实 TLS 中继与远程模式：密文入口就绪、LAN 入口关闭、切回 LAN 恢复 | real relay subcommand used TLS; plain HTTP rejected; remote server advertised https URL with token only in fragment; local page QR decoded to it; LAN TCP was closed in remote mode and restored after local API switch to LAN; relay cwd stayed empty and log had no token | 2910 |
| PASS | 远程中继不可达时启动明确失败，不降级明文 | closed relay address made the real exe exit with the explicit REMOTE_UNAVAILABLE startup error; no silent plaintext fallback | 2866 |
| PASS | 真实 exe 发送模式：二维码配对、token/空 token 拒绝、单手机、多文件重名与零字节 | real exe send -no-window emitted 256-bit pairing URI; empty/wrong token TOKEN_INVALID, second phone PHONE_BUSY; simulated phone received 4 files (multi-chunk, same-name duplicate, zero-byte) with byte equality; no token in stderr | 2943 |
| PASS | 真实 exe 发送 1 GiB：模拟手机流式 SHA-256 一致，PC 与模拟端峰值工作集 <128 MiB | real exe 1 GiB=1073741824 bytes sent in 5024 ms; source/receipt/disk SHA-256 all 8864c2713ee452204a227a67a038e1177e93f4887947e08130ddf58458082914; PC peak working set=30 MiB, simulated phone process peak=83 MiB (limit 128 MiB) | 18294 |
| PASS | start 一键模式：MODE=lan/ROLES=upload,send、双监听、独立 token、双二维码和状态/锁定 | MODE=lan, ROLES=upload,send; both TCP listeners reachable; 256-bit tokens differ and cross-auth fails; local page has two labelled gozxing-decoded QR equal to both startup URLs; token-free status ready; remote switch rejected MODE_LOCKED; stderr has no token | 2904 |
| PASS | 同一次 start 实例并发完成 1 GiB 上传与 1 GiB 发送，PC 与模拟手机峰值均 <128 MiB | concurrent 1 GiB upload=17863 ms and send=10267 ms overlapped; both source/receipt/disk SHA-256 matched; status showed connected phone; PC peak=39 MiB, simulated phone process peak=92 MiB (<128 MiB each); stderr token-free | 31933 |
| PASS | 占用上传或发送端口时 start 明确失败、提示对应端口和参数，且不保留另一半监听 | preoccupied upload and send ports each made start exit non-zero with the occupied port and correct -port/-send-port advice; the other port was closed; equal ports rejected with both flags | 6836 |
| SKIP | start -allow-firewall：非管理员返回带原因的 SKIP | SKIP: 当前进程未以管理员身份运行；没有实际写入或伪造防火墙规则。请管理员用临时端口运行并人工确认两条 private/domain 规则。 | 0 |
| PASS | 默认 start 只显示一个统一浮窗：不自动开本地页或浏览器；显式 -no-open 兼容 | real default start (no -no-window, no -no-open): AUTO_OPEN_PAGE=false, exactly one visible top-level VapraLanSendWindow throughout 3s settle; no browser/rundll32 descendant; real window path and stderr token-free; explicit -no-open remains accepted | 6424 |
| PASS | 实际 GDI 浮窗绘制位图（100/150/200% 整数模块）经 gozxing 解码为 UPLOAD_URL 与 SEND_PAIR_URI | GDI paint buffer at 100/150/200% (integer QR modules and four-module quiet zone) decoded both QRs to exact UPLOAD_URL and SEND_PAIR_URI; 800px wide 1200 high bitmap used the stacked two-card layout and both decoded; separate from local-page SVG check | 564 |
| PASS | 重启清理应用暂存且旧 token 失效 | startup removed stale app-owned temp data, kept finished files, and rejected the previous token with 403 TOKEN_INVALID | 2887 |

## 未验证（真机）

- 真实手机相机扫描二维码并在同一 Wi-Fi 下打开（本程序仅证明二维码解码为局域网 URL 及 HTTP 页面就绪）
- 真实手机切到后台再回来（自动测试用受控的分片断网和恢复事件覆盖同一恢复路径）
- 真实手机完成 1 GiB 上传（自动测试用本机到本机 RFC1918 地址的真实 HTTP 流式请求）
- 真实异地/公网跨网传输（需要公网可达、浏览器信任的 TLS 中继；本次只做本机 TLS 中继与浏览器加密协议模拟，不证明公网路由、NAT 或运营商可达）
- 真实手机通过远程加密中继上传（桌面 Edge 浏览器自动化通过，不等于真机网络/相机验证）
- P2P 打洞/STUN/ICE 信令：BLOCKED（本版没有实现，不能宣称直连穿透成功）
- 真实 Android 手机安装 APK、扫码、通知/悬浮窗权限、同一 Wi-Fi 后台接收与真实 1 GiB 传输（本机只验证 APK 构建、JVM 单测与 Go 模拟手机）
- 真实 Android 硬件上的 MediaStore/旧版 Downloads 写入、前台服务保活与手机端自动重连（JVM 单测和模拟端不能代替）
- 真实 Windows 资源管理器鼠标拖拽并释放到浮窗、拖拽悬停高亮，以及真实鼠标托盘双击/右键菜单点击（已实现 DragAcceptFiles/WM_DROPFILES 与纯 Go COM IDropTarget；自动验收只验证真实窗口/绘制路径，真实鼠标交互未自动验证，不能用程序消息冒充）
- 真实 iPhone 安装、签名 IPA、首次相机权限/本地网络权限、相机扫码和连接同一局域网 PC（ios 工程与 XCTest 已写，但 Windows 无 Xcode，模拟器构建/测试 BLOCKED，真机 IPA 签名未配置，全部 UNVERIFIED）
- 真实 iPhone 后台/锁屏/切 App、有限退避重连、真实 Wi‑Fi 1 GiB 接收、Documents/VapraLan 在 Files App 中可见与导出、真实设备 App 内存/SHA-256 结果（不能拿 Swift 单测或桌面环境冒充）
