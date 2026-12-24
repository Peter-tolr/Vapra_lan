# 保存目录与远程加密模式优化报告

日期：2026-12-22（Asia/Shanghai）  
该轮（目录/远程优化）完成时二进制：`dist/vapralan.exe`，SHA-256 `4f83779ac4024b16e86a2487c8679aae7834054dba39bb659a8097cbf1028ba6`。该哈希已被后续 PC → 手机 send 轮重建替代；当前哈希见 [send-report.md](send-report.md)。

## 目标与根因/现状

本轮只扩展现有“手机 → 电脑”网页上传，不开始 PC → 手机 APP。原实现把上传 Manager 固定绑定到启动时的单个根目录，只有 `-dir` 启动覆盖，本地页只能展示目录；因此要在运行中更换保存位置就必须让 session 显式绑定初始化时的根，并给 PC 回环本地页增加验证/切换入口。

原传输只有 RFC1918/回环局域网明文 HTTP；直接把公网来源放进来会失去安全边界。因此跨网选择做成独立、显式启用的远程模式：PC 端和远程浏览器经 TLS/WSS 中继，端点之间再做 token 认证的端到端加密；中继不持有 token、不解密文件、不落盘。没有可用的 NAT 打洞基础设施，所以 P2P/STUN/ICE/WebRTC **BLOCKED，未实现**，只交付可实际运行的中继 MVP；没有做假的 P2P 直连标签。

默认仍是 LAN 模式。原有 19 项真实 exe 自动验收和全部 LAN 测试保持通过，另增 3 项本轮真实 exe 自动验收。

## 改动

### 1. PC 保存目录可选、可在运行中切换

新增纯 Go 的本地页设置，不需要 Electron、Node、CGO、平台 GUI 绑定或浏览器目录上传权限：

- 本地页显示当前绝对路径、常用目录快捷按钮、手填绝对路径和“应用保存目录”。
- `POST /local/<token>/api/directory` 只接受回环来源、有效 token、同源 JSON（提供 Origin/Sec-Fetch-Site 时校验）；手机上传 API 仍只收 `{name,size}`，携带 `path`/`dir`/`saveDir`/`root` 返回 400 `CLIENT_PATH_FORBIDDEN`。
- `-dir` 和默认 `%USERPROFILE%/VapraLan` 不变。切换前校验绝对路径、创建不存在的目录、确认不是文件，再在该根 `.vapralan-tmp` 下创建/sync/关闭/删除 root-scoped 写探针。暂存与成品在同一个上传根内，不需要跨卷发布。
- `upload.Manager` 每个 session 在 Initialize 时保存自己的 `Storage`；后续 PutChunk/Status/Complete 始终使用它。新上传用 active 根；旧进行中 uploadId 继续旧根；旧根保留到进程结束。回执由 session 根拼接绝对路径。
- 失败（相对路径、不可创建、写探针/模拟不可写）返回 400 `INVALID_DIRECTORY`/`DIRECTORY_UNAVAILABLE`，不改变活动根，不清理旧暂存。成功时日志含 `event=directory_changed save_dir=<绝对路径>`。

### 2. 模式可选：LAN 直连 / 远程加密中继

- 新增 `-mode lan|remote`（默认 lan）、`-remote-relay`、`-remote-ca`。远程模式没有配置或测试中继不可达时启动/切换明确失败（`REMOTE_CONFIG_INVALID`/`REMOTE_UNAVAILABLE`），不静默降级明文。
- 新增 `vapralan.exe relay` 子命令（`internal/relaycli` + `internal/remote`）：只监听 TLS；`-tls-cert/-tls-key` 用于真实部署，`-dev-cert-out <目录>` 只用本机模拟自签证书。没有证书时不监听。
- 中继固定服务 `/remote/<room>` 页面、同源固定资源、`/healthz`、`/agent` 与 `/remote-ws`。room 是 token 的 SHA-256 派生值；token 只放在浏览器 `#token=` 片段，不发给中继。中继配对两端的 WSS 后只转发不透明二进制消息并记录元数据/计数；不解析文件、不命名、不落盘、不记字节。
- 远程浏览器页面仍保留选择文件、进度、重试、完成路径和 SHA-256 UI。`remote-client.js` 用 WebCrypto 做临时 P-256 ECDH、token-HMAC 握手认证、HKDF-SHA256 和分方向 AES-256-GCM 有序记录；`app.js` 经 transport 适配复用原上传流程/摘要逻辑。
- PC 端 agent 只向配置的 https relay 发起 WSS；断线自动重连，绝不向 LAN/公网降级。远程模式启用时 HTTP listener 在解析 HTTP 前关闭非回环 TCP，HTTP 层另有 `MODE_UNAVAILABLE` + 原来源检查纵深防御；切回 LAN 后原 RFC1918 入口恢复。本地页可切换模式，远程配置/CA 在远程中不可热改（先切回 LAN）。
- 远程分片通过同一 upload.Manager，不检查 MIME、不转码、不解析，沿用同一套重名/名称清洗规则；4 MiB 分片在浏览器 WebCrypto 加密，服务端解密后同样用 root-scoped 临时目录与无覆盖发布。远程 MVP 每房间同时只接一个手机连接。

### 3. 文档与自动验收

- 更新了 `AGENTS.md`、`README.md`、`docs/architecture.md` 的本轮范围/协议/磁盘边界，原先“没有公网中继/只有 LAN HTTP”的描述已被本轮可选模式取代；同时明确 P2P 未实现。
- 新增服务真实 exe 的验收项：`save_directory_switch_inflight`、`remote_relay_tls_mode_switch`、`remote_unreachable_fails_closed`。自动报告从 19 PASS 更新为 **22 PASS / 0 FAIL / 0 SKIP / 6 UNVERIFIED**。
- 新增 Go/浏览器测试覆盖目录切换与旧会话、写探针、客户端路径字段、同源本地写、远端 TLS 中继端到端上传、错误 token、明文拒绝、真实浏览器 WebCrypto 多分片和本地页设置 UI。

## 启动与模式配置

默认 LAN 与之前相同：

```text
dist\vapralan.exe
# 或：dist\vapralan.exe -mode lan -dir D:\Incoming
```

本机模拟远程（两个终端）：

```text
dist\vapralan.exe relay -listen 127.0.0.1:18443 -dev-cert-out devrelay
dist\vapralan.exe -mode remote -remote-relay https://127.0.0.1:18443 -remote-ca devrelay\relay-cert.pem -dir D:\Incoming
```

第一条打印 `RELAY_URL=`、`RELAY_CA_FILE=`、`RELAY_CERT_SHA256=`；第二条的 `UPLOAD_URL=`/二维码是远程链接。也可先以 LAN 启动，在本地页的“传输模式”区填中继/CA 后选 remote 并应用；程序先实际连接中继再切模式，失败保持原模式。

真实公网部署需把中继放在两端可达的机器/入口，使用 `-tls-cert`/`-tls-key` 或正确的 TLS 反代及受信任域名证书。自签 `-dev-cert-out` 只用于本机模拟，不等于公网穿透。

## 测试结果

| 门禁/测试 | 结果与证据 |
| --- | --- |
| `CGO_ENABLED=0 go test ./...` | PASS。包含新增 Manager 根绑定/目录校验、server 设置 API/模式切换、config、remote 中继端到端集成测试。 |
| `CGO_ENABLED=0 go test -tags=browser ./...` | PASS。共 6 个 Edge 浏览器测试（原 4 个回归 + 远程 WebCrypto 多分片 + 本地页目录/模式 UI）。远程测试为真实浏览器 WebCrypto 握手，经 TLS 中继上传 4 MiB+137 字节、小文件和零字节文件，源/响应/落盘摘要一致。 |
| `CGO_ENABLED=0 go test -tags=testfaults ./...` | PASS。磁盘故障注入构建仍返回 507 且不留下成品。 |
| `CGO_ENABLED=0 go vet ./...` | PASS。 |
| `gofmt -l .` | PASS，无输出（vendor 已保持 gofmt 格式）。 |
| `go test -race ./...` | PASS，使用经核对来源/哈希的临时 MinGW；产品构建仍 `CGO_ENABLED=0`。 |
| `go mod verify` | PASS。新增纯 Go `github.com/coder/websocket v1.8.17` 已 vendor。 |
| 真实 exe 自动验收 | **22 PASS / 0 FAIL / 0 SKIP / 6 UNVERIFIED**，见 `docs/acceptance-results.md`/`.json`。 |
| LAN 原回归 | 真实局域网 URL 页 TTFB 2 ms、完整 2 ms；1 GiB=1,073,741,824 字节、256 片，源/响应/落盘 SHA-256 一致，上传阶段约 13.1 s，峰值工作集 61 MiB；重名、零字节、路径穿越、507、token/405/HEAD/favicon 等原项全 PASS。 |
| 目录切换真实 exe | 不可创建目录与客户端 `path` 字段被拒；本地页/日志显示新绝对根；切换前已开始的 2 片上传继续完成在原根，新上传落新根；旧根字节不丢。 |
| 中继真实 exe | TLS 中继子命令启动、明文 HTTP 返回 400；远程服务器只公布 https URL 且 token 只在片段；本地页远程二维码可解码为该 URL；远程模式 LAN TCP 被关闭，切回 LAN 后恢复；中继工作目录 0 文件且日志无 token。 |
| 远程失败关闭 | 关闭端口的中继地址使真实 exe 以明确 `REMOTE_UNAVAILABLE` 退出，未保持运行或降级明文。 |
| 远程端到端 Go 集成 | 经 TLS 中继完成 4 MiB+137 字节上传并核验 SHA-256/落盘；校验失败 422 后可重试；错误 token 握手被拒；中继日志不含 payload marker/token/digest；中继 cwd 无数据文件。 |

自动报告 hash 与当前 `dist/vapralan.exe` 的 SHA-256 一致；报告生成器检查所有条目和全文，任何未脱敏 token 会阻止写报告。

## 未验证 / BLOCKED

- **真实公网/异地跨网传输未验证**：只在本机用自签 TLS 中继、桌面 Edge 与 Go 客户端模拟两端，不证明公网服务器、域名证书、NAT、运营商路由或目标网络可达。
- **真实手机通过远程模式上传未验证**：桌面 Edge 自动化通过 WebCrypto；真机浏览器兼容、相机扫码、前后台切换、Wi-Fi 与移动网络切换未测。
- **P2P 打洞 / STUN / ICE / WebRTC 信令：BLOCKED**（本版未实现）；本机中继结果不能当作穿透成功。
- 原有真手机项仍未验证：真实手机同 Wi-Fi 打开、切后台续传、真实手机 1 GiB 上传。
- 原有管理员操作仍未在本会话执行：实际 Windows 防火墙规则生效需用户提权；当前网络 Public/Private 需用户确认。设置目录、模式与中继不会修改系统防火墙。
- 远程 MVP 一次每房间一个手机连接，不做多手机并发、账号或云端；远程页面重载/浏览器回收后不承诺续传（页面内断线有自动重连，LAN 的既有自动恢复逻辑不受影响）。

完整逐项证据与可用命令见 `README.md`、`docs/architecture.md`、`docs/acceptance.md` 和自动生成的验收结果。
