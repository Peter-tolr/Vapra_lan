import SwiftUI
import UIKit

extension ConnectionPhase {
    var title: String {
        switch self {
        case .idle: return "等待配对"
        case .connecting: return "连接中"
        case .connected: return "已连接电脑"
        case .reconnecting: return "自动重连中"
        case .authFailed: return "需要重新扫码"
        case .failed: return "连接已暂停"
        case .stopped: return "已停止"
        }
    }

    var tint: Color {
        switch self {
        case .connected: return .green
        case .connecting, .reconnecting: return .orange
        case .authFailed, .failed: return .red
        case .idle, .stopped: return .secondary
        }
    }

    var isLive: Bool {
        switch self {
        case .connecting, .connected, .reconnecting: return true
        default: return false
        }
    }
}

extension ReceiveStatus {
    var tint: Color {
        switch self {
        case .done: return .green
        case .failed: return .red
        case .waiting: return .orange
        case .verifying: return .blue
        case .receiving: return .accentColor
        case .canceled: return .secondary
        }
    }
}

private func byteLabel(_ n: Int64) -> String {
    ByteCountFormatter.string(fromByteCount: n, countStyle: .file)
}

struct ContentView: View {
    @StateObject private var model = ReceiverViewModel()
    @State private var scannerShown = false
    @State private var manualExpanded = false
    @State private var manualHost = ""
    @State private var manualPort = "18081"
    @State private var manualToken = ""
    @State private var manualName = ""
    @Environment(\.scenePhase) private var scenePhase

    var body: some View {
        NavigationView {
            ScrollView {
                VStack(alignment: .leading, spacing: 16) {
                    connectionCard
                    pairingActions
                    if manualExpanded { manualCard }
                    queueSection
                    storageNote
                }
                .padding(.horizontal, 16)
                .padding(.vertical, 14)
            }
            .background(Color(.systemGroupedBackground).ignoresSafeArea())
            .navigationTitle("Vapra Receiver")
            .navigationBarTitleDisplayMode(.inline)
        }
        .navigationViewStyle(StackNavigationViewStyle())
        .sheet(isPresented: $scannerShown) {
            QRScannerView(onCode: { code in
                scannerShown = false
                model.connect(pairURI: code)
            }, onCancel: { scannerShown = false })
            .ignoresSafeArea()
        }
        .onOpenURL { url in
            model.connect(pairURI: url.absoluteString)
        }
        .alert(item: $model.alert) { value in
            Alert(title: Text("配对提示"), message: Text(value.message),
                  dismissButton: .default(Text("好")))
        }
        .onChange(of: scenePhase) { phase in
            if phase == .active && model.phase == .reconnecting {
                model.foregroundReturned()
            }
        }
    }

    private var connectionCard: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack(alignment: .firstTextBaseline, spacing: 8) {
                Circle().fill(model.phase.tint).frame(width: 11, height: 11)
                Text(model.phase.title).font(.headline)
                Spacer()
                Label(model.networkLabel, systemImage: "wifi")
                    .font(.caption)
                    .foregroundColor(.secondary)
                    .lineLimit(1)
            }
            Text(model.statusDetail)
                .font(.subheadline)
                .foregroundColor(.primary)
                .fixedSize(horizontal: false, vertical: true)
            if let pair = model.activePair {
                Text("\(pair.pcName) · \(pair.host):\(pair.port)")
                    .font(.caption.monospaced())
                    .foregroundColor(.secondary)
                    .textSelection(.enabled)
            }
            HStack(spacing: 10) {
                if model.phase.isLive {
                    Button("停止连接", role: .destructive) { model.disconnect() }
                        .buttonStyle(.bordered)
                }
                if model.phase == .failed || model.phase == .authFailed || model.phase == .stopped {
                    Button("重试连接") { model.retryConnection() }
                        .buttonStyle(.borderedProminent)
                }
            }
        }
        .padding(16)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color(.secondarySystemGroupedBackground))
        .clipShape(RoundedRectangle(cornerRadius: 16, style: .continuous))
    }

    private var pairingActions: some View {
        HStack(spacing: 12) {
            Button {
                scannerShown = true
            } label: {
                Label("扫码配对", systemImage: "qrcode.viewfinder")
                    .frame(maxWidth: .infinity)
            }
            .buttonStyle(.borderedProminent)
            .controlSize(.large)

            Button {
                manualExpanded.toggle()
            } label: {
                Label("手动输入", systemImage: "keyboard")
                    .frame(maxWidth: .infinity)
            }
            .buttonStyle(.bordered)
            .controlSize(.large)
        }
    }

    private var manualCard: some View {
        VStack(alignment: .leading, spacing: 10) {
            Text("手动配对").font(.headline)
            Text("从电脑浮窗读取，或点“复制配对文本”。只接受电脑的 RFC1918 IPv4 地址，不解析域名。")
                .font(.caption).foregroundColor(.secondary)
            TextField("host（例如 192.168.1.20）", text: $manualHost)
                .textInputAutocapitalization(.never)
                .autocorrectionDisabled()
                .keyboardType(.numbersAndPunctuation)
                .textFieldStyle(.roundedBorder)
            TextField("port（默认 18081）", text: $manualPort)
                .keyboardType(.numberPad)
                .textFieldStyle(.roundedBorder)
            TextField("token", text: $manualToken)
                .textInputAutocapitalization(.never)
                .autocorrectionDisabled()
                .textFieldStyle(.roundedBorder)
            TextField("电脑名称（可选）", text: $manualName)
                .textFieldStyle(.roundedBorder)
            Button {
                let ok = model.connectManual(host: manualHost, port: manualPort,
                                             token: manualToken, pcName: manualName)
                if ok { manualToken = "" }
            } label: {
                Text("使用这些信息连接").frame(maxWidth: .infinity)
            }
            .buttonStyle(.borderedProminent)
        }
        .padding(16)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color(.secondarySystemGroupedBackground))
        .clipShape(RoundedRectangle(cornerRadius: 16, style: .continuous))
    }

    private var queueSection: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack {
                Text("接收队列").font(.title3.bold())
                Text("\(model.items.count) 个文件").font(.caption).foregroundColor(.secondary)
                Spacer()
                if model.items.contains(where: { $0.status == .done || $0.status == .failed || $0.status == .canceled }) {
                    Button("清除已结束") { model.clearFinished() }
                        .font(.caption)
                }
            }
            if model.items.isEmpty {
                Text(model.phase == .connected ? "已连接电脑，等待它发送文件…" : "还没有文件。扫码或手动输入配对后，电脑会把发送队列发到这里。")
                    .font(.subheadline)
                    .foregroundColor(.secondary)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(16)
                    .background(Color(.secondarySystemGroupedBackground))
                    .clipShape(RoundedRectangle(cornerRadius: 16, style: .continuous))
            } else {
                ForEach(model.items) { item in
                    ReceiveItemRow(item: item,
                                   onCancel: { model.cancel(item) },
                                   onRetry: { model.retry(item) })
                }
            }
        }
    }

    private var storageNote: some View {
        VStack(alignment: .leading, spacing: 7) {
            Label("保存位置", systemImage: "folder")
                .font(.headline)
            Text("校验通过后保存在 App 的 Documents/VapraLan。可在“文件”App → 我的 iPhone → Vapra Receiver → VapraLan 查看或导出。iOS 不允许直接写入公共 Downloads。")
            Label("请保持前台", systemImage: "exclamationmark.triangle")
                .font(.headline)
                .padding(.top, 4)
            Text("iOS 会在锁屏或切到其他 App 后挂起后台 TCP，接收不保证继续。请保持本 App 在前台并点亮屏幕；断线后最多自动重试 5 次（1→2→4→8 秒封顶），之后可点“重试连接”。")
            Text("只主动连接同一局域网的 RFC1918 IPv4 PC，不监听端口，不访问互联网。token 只用于本次内存中的配对，不写入日志。")
                .font(.footnote).foregroundColor(.secondary)
        }
        .font(.footnote)
        .foregroundColor(.secondary)
        .padding(.horizontal, 4)
        .padding(.bottom, 16)
    }
}

private struct ReceiveItemRow: View {
    let item: ReceiveItem
    let onCancel: () -> Void
    let onRetry: () -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(alignment: .firstTextBaseline) {
                Text(item.name).font(.headline).lineLimit(2)
                Spacer(minLength: 8)
                Text(byteLabel(item.size)).font(.caption).monospacedDigit().foregroundColor(.secondary)
            }
            ProgressView(value: item.fraction)
                .progressViewStyle(.linear)
                .tint(item.status.tint)
            HStack(alignment: .firstTextBaseline) {
                Text(item.statusText).font(.subheadline).foregroundColor(item.status.tint)
                Spacer()
                Text("\(item.percent)%").font(.caption.monospacedDigit()).foregroundColor(.secondary)
            }
            if let error = item.errorMessage, !error.isEmpty {
                Text((item.errorCode ?? "") + (item.errorCode == nil ? "" : " · ") + error)
                    .font(.caption).foregroundColor(item.status == .failed ? .red : .secondary)
                    .fixedSize(horizontal: false, vertical: true)
            }
            if item.status == .done {
                completedDetails
            }
            HStack {
                Spacer()
                if item.status == .receiving {
                    Button("取消") { onCancel() }.buttonStyle(.bordered)
                }
                if item.status == .failed || item.status == .canceled {
                    Button("重试") { onRetry() }.buttonStyle(.borderedProminent)
                }
            }
        }
        .padding(14)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color(.secondarySystemGroupedBackground))
        .clipShape(RoundedRectangle(cornerRadius: 16, style: .continuous))
    }

    private var completedDetails: some View {
        VStack(alignment: .leading, spacing: 4) {
            if let name = item.savedName {
                Text("保存名：\(name)").font(.caption)
            }
            if let path = item.savedPath {
                HStack(alignment: .top) {
                    Text("保存位置：\(path)")
                        .font(.caption.monospaced())
                        .textSelection(.enabled)
                    Spacer(minLength: 6)
                    Button("复制路径") { UIPasteboard.general.string = path }
                        .font(.caption)
                        .buttonStyle(.bordered)
                }
            }
            Text("SHA-256 校验结果：一致（已发布）").font(.caption).foregroundColor(.green)
            if let digest = item.sha256 {
                Text(digest).font(.caption2.monospaced()).textSelection(.enabled)
                    .foregroundColor(.secondary)
            }
        }
        .padding(.top, 2)
    }
}
