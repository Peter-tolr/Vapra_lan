import SwiftUI
import UIKit
import AVFoundation

struct QRScannerView: UIViewControllerRepresentable {
    let onCode: (String) -> Void
    let onCancel: () -> Void

    func makeUIViewController(context: Context) -> QRScannerController {
        let controller = QRScannerController()
        controller.onCode = onCode
        controller.onCancel = onCancel
        return controller
    }

    func updateUIViewController(_ uiViewController: QRScannerController, context: Context) {}
}

final class QRScannerController: UIViewController, AVCaptureMetadataOutputObjectsDelegate {
    private let session = AVCaptureSession()
    private let sessionQueue = DispatchQueue(label: "com.vapralan.receiver.camera")
    private var previewLayer: AVCaptureVideoPreviewLayer?
    private let messageLabel = UILabel()
    private let closeButton = UIButton(type: .system)
    private let settingsButton = UIButton(type: .system)
    private var configured = false
    private var found = false

    var onCode: ((String) -> Void)?
    var onCancel: (() -> Void)?

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = .black
        configureOverlay()
        requestCamera()
    }

    override func viewDidLayoutSubviews() {
        super.viewDidLayoutSubviews()
        previewLayer?.frame = view.bounds
    }

    override func viewWillDisappear(_ animated: Bool) {
        super.viewWillDisappear(animated)
        if configured {
            sessionQueue.async { [weak self] in
                guard let self = self else { return }
                if self.session.isRunning { self.session.stopRunning() }
            }
        }
    }

    private func configureOverlay() {
        messageLabel.translatesAutoresizingMaskIntoConstraints = false
        messageLabel.textColor = .white
        messageLabel.font = .preferredFont(forTextStyle: .headline)
        messageLabel.textAlignment = .center
        messageLabel.numberOfLines = 0
        messageLabel.text = "准备相机…"
        messageLabel.backgroundColor = UIColor.black.withAlphaComponent(0.45)
        messageLabel.layer.cornerRadius = 12
        messageLabel.layer.masksToBounds = true
        view.addSubview(messageLabel)

        closeButton.translatesAutoresizingMaskIntoConstraints = false
        closeButton.setTitle("关闭", for: .normal)
        closeButton.setTitleColor(.white, for: .normal)
        closeButton.titleLabel?.font = .preferredFont(forTextStyle: .headline)
        closeButton.backgroundColor = UIColor.black.withAlphaComponent(0.55)
        closeButton.layer.cornerRadius = 15
        closeButton.contentEdgeInsets = UIEdgeInsets(top: 8, left: 14, bottom: 8, right: 14)
        closeButton.addTarget(self, action: #selector(cancelTapped), for: .touchUpInside)
        view.addSubview(closeButton)

        settingsButton.translatesAutoresizingMaskIntoConstraints = false
        settingsButton.setTitle("打开设置", for: .normal)
        settingsButton.setTitleColor(.white, for: .normal)
        settingsButton.backgroundColor = UIColor.systemBlue
        settingsButton.layer.cornerRadius = 12
        settingsButton.contentEdgeInsets = UIEdgeInsets(top: 10, left: 20, bottom: 10, right: 20)
        settingsButton.addTarget(self, action: #selector(settingsTapped), for: .touchUpInside)
        settingsButton.isHidden = true
        view.addSubview(settingsButton)

        NSLayoutConstraint.activate([
            messageLabel.leadingAnchor.constraint(greaterThanOrEqualTo: view.safeAreaLayoutGuide.leadingAnchor, constant: 16),
            messageLabel.trailingAnchor.constraint(equalTo: closeButton.leadingAnchor, constant: -12),
            messageLabel.topAnchor.constraint(equalTo: view.safeAreaLayoutGuide.topAnchor, constant: 16),
            closeButton.trailingAnchor.constraint(equalTo: view.safeAreaLayoutGuide.trailingAnchor, constant: -16),
            closeButton.topAnchor.constraint(equalTo: view.safeAreaLayoutGuide.topAnchor, constant: 16),
            settingsButton.centerXAnchor.constraint(equalTo: view.centerXAnchor),
            settingsButton.bottomAnchor.constraint(equalTo: view.safeAreaLayoutGuide.bottomAnchor, constant: -40)
        ])
    }

    private func requestCamera() {
        switch AVCaptureDevice.authorizationStatus(for: .video) {
        case .authorized:
            configureSession()
        case .notDetermined:
            AVCaptureDevice.requestAccess(for: .video) { [weak self] granted in
                DispatchQueue.main.async {
                    if granted { self?.configureSession() }
                    else { self?.showCameraProblem("相机权限未授权。可打开设置授权，或关闭后手动输入 host / port / token。", allowSettings: true) }
                }
            }
        default:
            showCameraProblem("相机权限未授权。请到“设置 → Vapra Receiver → 相机”开启，或使用手动输入。", allowSettings: true)
        }
    }

    private func configureSession() {
        guard !configured else { return }
        guard let device = AVCaptureDevice.default(.builtInWideAngleCamera, for: .video, position: .back) else {
            showCameraProblem("此设备没有可用相机。请关闭后使用手动输入或 vapralan:// 配对链接。", allowSettings: false)
            return
        }
        do {
            let input = try AVCaptureDeviceInput(device: device)
            let output = AVCaptureMetadataOutput()
            session.beginConfiguration()
            defer { session.commitConfiguration() }
            guard session.canAddInput(input), session.canAddOutput(output) else {
                showCameraProblem("无法启动相机输入。请关闭后使用手动输入。", allowSettings: false)
                return
            }
            session.addInput(input)
            session.addOutput(output)
            guard output.availableMetadataObjectTypes.contains(.qr) else {
                showCameraProblem("此相机不支持二维码识别。请关闭后使用手动输入。", allowSettings: false)
                return
            }
            output.setMetadataObjectsDelegate(self, queue: .main)
            output.metadataObjectTypes = [.qr]
            let layer = AVCaptureVideoPreviewLayer(session: session)
            layer.videoGravity = .resizeAspectFill
            layer.frame = view.bounds
            view.layer.insertSublayer(layer, at: 0)
            previewLayer = layer
            configured = true
            messageLabel.text = "将电脑浮窗中的二维码放入取景框内\n只识别 vapralan://pair 配对内容"
            sessionQueue.async { [weak self] in
                guard let self = self else { return }
                if !self.session.isRunning { self.session.startRunning() }
            }
        } catch {
            showCameraProblem("无法打开相机：\(error.localizedDescription)。请关闭后使用手动输入。", allowSettings: false)
        }
    }

    private func showCameraProblem(_ text: String, allowSettings: Bool) {
        messageLabel.text = text
        settingsButton.isHidden = !allowSettings
    }

    func metadataOutput(_ output: AVCaptureMetadataOutput,
                        didOutput metadataObjects: [AVMetadataObject],
                        from connection: AVCaptureConnection) {
        guard !found else { return }
        guard let value = metadataObjects
            .compactMap({ $0 as? AVMetadataMachineReadableCodeObject })
            .first(where: { $0.type == .qr })?.stringValue else { return }
        found = true
        UINotificationFeedbackGenerator().notificationOccurred(.success)
        sessionQueue.async { [weak self] in
            guard let self = self else { return }
            if self.session.isRunning { self.session.stopRunning() }
        }
        onCode?(value)
    }

    @objc private func cancelTapped() { onCancel?() }

    @objc private func settingsTapped() {
        guard let url = URL(string: UIApplication.openSettingsURLString) else { return }
        UIApplication.shared.open(url)
    }
}
