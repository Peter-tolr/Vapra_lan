// Package sendpc implements the LAN PC-to-phone send service. It owns the
// paired TCP session, the serial file queue and a versioned framed protocol.
package sendpc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"vapralan/internal/filename"
	"vapralan/internal/qr"
	"vapralan/internal/token"
)

const DefaultPort = 18081

type Config struct {
	Port            int
	Host            string // advertised RFC1918 IPv4 (chosen by CLI/discovery)
	PCName          string
	MaxFileBytes    int64
	AccessLog       io.Writer
	Token           string // tests may inject; production always generates 256-bit
	SendBufferBytes int
	StagingDir      string // optional send-only temporary archive directory
}

type Pairing struct {
	Host   string
	Port   int
	Token  string
	PCName string
	URI    string
}

func BuildPairURI(host string, port int, tokenValue, pcName string) string {
	return "vapralan://pair?v=1&host=" + url.QueryEscape(host) +
		"&port=" + strconv.Itoa(port) +
		"&token=" + url.QueryEscape(tokenValue) +
		"&name=" + url.QueryEscape(pcName)
}

type Item struct {
	ID               string  `json:"id"`
	SourcePath       string  `json:"sourcePath"`
	Name             string  `json:"name"`
	Size             int64   `json:"size"`
	Sent             int64   `json:"sent"`
	State            string  `json:"state"`
	ErrorCode        string  `json:"errorCode,omitempty"`
	ErrorMessage     string  `json:"errorMessage,omitempty"`
	SavedName        string  `json:"savedName,omitempty"`
	SavedPath        string  `json:"savedPath,omitempty"`
	SHA256           string  `json:"sha256,omitempty"`
	StartedUnixNano  int64   `json:"startedUnixNano,omitempty"`
	FinishedUnixNano int64   `json:"finishedUnixNano,omitempty"`
	RateBytesPerSec  float64 `json:"rateBytesPerSec,omitempty"`
	Kind             string  `json:"kind,omitempty"` // folder, archive, or ordinary file
	OriginalName     string  `json:"originalName,omitempty"`
	ArchiveProgress  int     `json:"archiveProgress,omitempty"` // 0..100 while packing
	ArchiveBytes     int64   `json:"archiveBytes,omitempty"`    // current temporary ZIP bytes
	archivePath      string  // temporary ZIP path; never serialized
	temporarySource  bool    // SourcePath is app-owned and must be removed when finished
}

type Snapshot struct {
	Version   uint64
	Connected bool
	Device    string
	Remote    string
	PCName    string
	Items     []Item
}

type Server struct {
	host            string
	port            int
	pcName          string
	maxFileBytes    int64
	token           string
	pairURI         string
	qrCode          *qr.Code
	ln              net.Listener
	log             io.Writer
	sendBufferBytes int
	stagingDir      string
	logMu           sync.Mutex

	mu      sync.Mutex
	cond    *sync.Cond
	items   []*Item
	active  *phoneConn
	current *attempt
	packing *packAttempt
	closed  bool
	version atomic.Uint64
	// updates coalesces state changes for the local window. It carries no data and
	// is never part of the wire protocol. A full channel is simply dropped; the
	// next wakeup reads the authoritative Snapshot.
	updates chan struct{}

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func sanitizeDisplayName(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			b.WriteByte(' ')
		} else {
			b.WriteRune(r)
		}
		if b.Len() >= 120 {
			break
		}
	}
	return strings.TrimSpace(b.String())
}

func newItemID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// Start validates configuration, binds tcp4 only, creates the pairing QR and
// launches the accept and single serial send-queue worker.
func Start(cfg Config) (*Server, error) {
	if cfg.Port < 0 || cfg.Port > 65535 {
		return nil, errors.New("send-port 必须在 0 到 65535 之间")
	}
	if cfg.MaxFileBytes <= 0 {
		return nil, errors.New("max-file-bytes 必须大于 0")
	}
	if cfg.SendBufferBytes < 0 || cfg.SendBufferBytes > 64<<20 {
		return nil, errors.New("send-sndbuf-bytes 必须在 0 到 67108864 之间")
	}
	host := strings.TrimSpace(cfg.Host)
	if host == "" {
		return nil, errors.New("发送模式需要可公布的 IPv4 地址")
	}
	pcName := sanitizeDisplayName(cfg.PCName)
	if pcName == "" {
		if h, err := os.Hostname(); err == nil {
			pcName = sanitizeDisplayName(h)
		}
		if pcName == "" {
			pcName = "Vapra PC"
		}
	}
	tokenValue := cfg.Token
	if tokenValue == "" {
		var err error
		tokenValue, err = token.Generate()
		if err != nil {
			return nil, fmt.Errorf("生成配对 token: %w", err)
		}
	}
	ln, err := net.Listen("tcp4", "0.0.0.0:"+strconv.Itoa(cfg.Port))
	if err != nil {
		return nil, fmt.Errorf("发送端口 %d 不可用，可能已被占用；请用 -send-port 指定其他端口（%w）", cfg.Port, err)
	}
	actual := ln.Addr().(*net.TCPAddr).Port
	stagingDir, err := prepareStagingDir(cfg.StagingDir)
	if err != nil {
		_ = ln.Close()
		return nil, fmt.Errorf("发送暂存目录不可用：%w", err)
	}
	s := &Server{host: host, port: actual, pcName: pcName, maxFileBytes: cfg.MaxFileBytes, token: tokenValue, ln: ln, log: cfg.AccessLog, sendBufferBytes: cfg.SendBufferBytes, stagingDir: stagingDir, updates: make(chan struct{}, 1)}
	s.pairURI = BuildPairURI(host, actual, tokenValue, pcName)
	code, err := qr.Generate(s.pairURI)
	if err != nil {
		_ = ln.Close()
		return nil, err
	}
	s.qrCode = &code
	s.cond = sync.NewCond(&s.mu)
	s.ctx, s.cancel = context.WithCancel(context.Background())
	s.wg.Add(3)
	go s.acceptLoop()
	go s.workerLoop()
	go s.packingLoop()
	return s, nil
}

func (s *Server) Pairing() Pairing {
	return Pairing{Host: s.host, Port: s.port, Token: s.token, PCName: s.pcName, URI: s.pairURI}
}

func (s *Server) QR() *qr.Code { return s.qrCode }
func (s *Server) Port() int    { return s.port }

// Updates signals that Snapshot may have changed. The one-slot channel is
// coalescing and non-blocking, so worker hot paths never wait for a window.
func (s *Server) Updates() <-chan struct{} { return s.updates }
func (s *Server) changed() {
	s.version.Add(1)
	if s.updates != nil {
		select {
		case s.updates <- struct{}{}:
		default:
		}
	}
}

func (s *Server) logf(format string, args ...any) {
	if s.log == nil {
		return
	}
	s.logMu.Lock()
	defer s.logMu.Unlock()
	_, _ = fmt.Fprintf(s.log, format, args...)
}

func safeLogText(v string, max int) string {
	var b strings.Builder
	for _, r := range v {
		if r >= 0x20 && r != 0x7f {
			b.WriteRune(r)
		} else {
			b.WriteByte('?')
		}
		if b.Len() >= max {
			break
		}
	}
	if b.Len() == 0 {
		return "unknown"
	}
	return b.String()
}

// EnqueuePaths adds files and folders in order. Ordinary files are sent
// directly; folders become ZIP jobs. Invalid entries still become visible
// failed queue items so the PC UI can explain the problem and allow retry.
func (s *Server) EnqueuePaths(paths []string) {
	if len(paths) == 0 {
		return
	}
	s.mu.Lock()
	for _, raw := range paths {
		if s.closed {
			break
		}
		p := raw
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		base := filepath.Base(p)
		item := &Item{SourcePath: p, State: "queued"}
		id, err := newItemID()
		if err != nil {
			continue
		}
		item.ID = id
		st, statErr := os.Lstat(p)
		if statErr == nil && st.IsDir() {
			item.Kind = "folder"
			item.OriginalName = sanitizeDisplayName(base)
			item.Name = item.OriginalName
			if st.Mode()&os.ModeSymlink != 0 {
				item.State = "failed"
				item.ErrorCode = "REPARSE_POINT_NOT_FOLLOWED"
				item.ErrorMessage = "默认不跟随符号链接、重解析点或目录联接"
			} else if zipName, zipErr := s.archiveZipNameLocked(base); zipErr != nil {
				item.State = "failed"
				item.ErrorCode = "INVALID_NAME"
				item.ErrorMessage = zipErr.Error()
			} else {
				item.Name = zipName
			}
			s.items = append(s.items, item)
			continue
		}
		cleanName, nameErr := filename.Sanitize(base)
		item.Name = cleanName
		if nameErr != nil {
			item.Name = sanitizeDisplayName(base)
			item.State = "failed"
			item.ErrorCode = "INVALID_NAME"
			item.ErrorMessage = "文件名含路径、控制字符或保留设备名"
			s.items = append(s.items, item)
			continue
		}
		switch {
		case statErr != nil:
			item.State = "failed"
			item.ErrorCode = "FILE_NOT_FOUND"
			item.ErrorMessage = "文件不存在或无法访问"
		case st.Mode()&os.ModeSymlink != 0:
			item.State = "failed"
			item.ErrorCode = "REPARSE_POINT_NOT_FOLLOWED"
			item.ErrorMessage = "默认不跟随符号链接、重解析点或目录联接"
		case !st.Mode().IsRegular():
			item.State = "failed"
			item.ErrorCode = "NOT_A_FILE"
			item.ErrorMessage = "只能发送普通文件或文件夹"
		case st.Size() > s.maxFileBytes:
			item.State = "failed"
			item.ErrorCode = "FILE_TOO_LARGE"
			item.ErrorMessage = "文件超过发送大小上限"
		default:
			item.Size = st.Size()
		}
		s.items = append(s.items, item)
	}
	s.changed()
	s.cond.Broadcast()
	s.mu.Unlock()
}
func (s *Server) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := Snapshot{PCName: s.pcName, Items: make([]Item, len(s.items))}
	for i, it := range s.items {
		out.Items[i] = *it
	}
	if s.active != nil {
		out.Connected = s.active.ready
		out.Device = s.active.device
		out.Remote = s.active.remote
	}
	out.Version = s.version.Load()
	return out
}

func (s *Server) findItemLocked(id string) *Item {
	for _, it := range s.items {
		if it.ID == id {
			return it
		}
	}
	return nil
}

func clearItemResult(it *Item) {
	it.ErrorCode = ""
	it.ErrorMessage = ""
	it.SavedName = ""
	it.SavedPath = ""
	it.SHA256 = ""
	it.Sent = 0
	it.StartedUnixNano = 0
	it.FinishedUnixNano = 0
	it.RateBytesPerSec = 0
}

// Retry requeues one failed/canceled item. A PC folder is repacked from its
// original directory; browser-staged files whose temp source was already
// cleaned cannot be retried and get an explicit failure.
func (s *Server) Retry(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	it := s.findItemLocked(id)
	if it == nil || (it.State != "failed" && it.State != "canceled") {
		return
	}
	if it.Kind == "archive" && it.archivePath == "" {
		it.State = "failed"
		it.ErrorCode = "ARCHIVE_GONE"
		it.ErrorMessage = "临时压缩包已清理，请重新拖入文件夹"
		s.changed()
		s.cond.Broadcast()
		return
	}
	if it.temporarySource && it.archivePath == "" && it.SourcePath == "" {
		it.State = "failed"
		it.ErrorCode = "TEMP_SOURCE_GONE"
		it.ErrorMessage = "临时文件已清理，请重新拖入或选择文件"
		s.changed()
		s.cond.Broadcast()
		return
	}
	clearItemResult(it)
	it.State = "queued"
	if it.Kind == "folder" {
		it.Size = 0
		it.ArchiveProgress = 0
		it.ArchiveBytes = 0
	} else {
		it.Size = 0
		if st, err := os.Stat(it.SourcePath); err == nil && st.Mode().IsRegular() {
			it.Size = st.Size()
		}
	}
	s.changed()
	s.cond.Broadcast()
}

// Cancel stops a queued file/folder immediately, cancels an active ZIP job or
// send, and removes per-item temporary archives/files. Final verification is
// the one boundary left to the receiver's atomic publish decision.
func (s *Server) Cancel(id string) {
	s.mu.Lock()
	it := s.findItemLocked(id)
	if it == nil {
		s.mu.Unlock()
		return
	}
	var remove string
	switch it.State {
	case "queued", "waiting":
		it.State = "canceled"
		it.ErrorCode = "CANCELED"
		it.ErrorMessage = "已取消"
		remove = detachTemporaryLocked(it)
		s.changed()
		s.cond.Broadcast()
	case "packing":
		it.State = "canceling"
		if s.packing != nil && s.packing.item == it {
			s.packing.cancel()
		}
		s.changed()
	case "sending":
		it.State = "canceling"
		if s.current != nil && s.current.item == it {
			s.current.cancel()
		}
		s.changed()
	}
	s.mu.Unlock()
	if remove != "" {
		_ = os.Remove(remove)
	}
}

// Close stops accept, any active ZIP job, the queue worker and the phone
// connection, then removes every temporary file owned by this server.
func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.cancel()
	active := s.active
	cur := s.current
	pack := s.packing
	s.cond.Broadcast()
	s.mu.Unlock()
	if cur != nil {
		cur.cancel()
	}
	if pack != nil {
		pack.cancel()
	}
	if active != nil {
		active.close()
	}
	_ = s.ln.Close()
	s.wg.Wait()
	s.mu.Lock()
	for _, it := range s.items {
		detachTemporaryLocked(it)
	}
	s.mu.Unlock()
	if s.stagingDir != "" {
		_ = os.RemoveAll(s.stagingDir)
	}
	return nil
}

// ParsePairURI is the reference parser for tests/manual input (Android has its
// own parser with the same constraints). It requires the fixed v1 scheme.
func ParsePairURI(raw string) (Pairing, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "vapralan" || u.Host != "pair" {
		return Pairing{}, errors.New("不是 Vapra 配对二维码")
	}
	q := u.Query()
	if q.Get("v") != "1" {
		return Pairing{}, errors.New("不支持的配对版本")
	}
	host := q.Get("host")
	port, err := strconv.Atoi(q.Get("port"))
	if host == "" || err != nil || port < 1 || port > 65535 || q.Get("token") == "" {
		return Pairing{}, errors.New("配对二维码字段不完整")
	}
	return Pairing{Host: host, Port: port, Token: q.Get("token"), PCName: q.Get("name"), URI: raw}, nil
}
