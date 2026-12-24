package sendui

import "vapralan/internal/qr"

// UploadInfo is a snapshot of the HTTP upload panel shown beside the send panel.
type UploadInfo struct {
	Ready    bool
	URL      string
	LocalURL string
	QR       *qr.Code
	Dir      string
	Mode     string
}

// UploadSource is called on the UI thread. Implementations must not block on a transfer.
type UploadSource func() UploadInfo
