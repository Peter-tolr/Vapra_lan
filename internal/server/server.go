// Package server exposes only the fixed upload routes and embedded pages.
package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"vapralan/internal/apperr"
	"vapralan/internal/netguard"
	"vapralan/internal/oserr"
	"vapralan/internal/qr"
	"vapralan/internal/remote"
	"vapralan/internal/sendpc"
	"vapralan/internal/token"
	"vapralan/internal/upload"
	"vapralan/internal/web"
)

const CSP = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

const (
	ModeLAN    = "lan"
	ModeRemote = "remote"
)

type Options struct {
	Token           string
	Port            int
	Snapshot        netguard.Snapshot
	Manager         *upload.Manager
	Storage         upload.Storage
	MaxFileBytes    int64
	UploadChunkSize int64
	AccessLog       io.Writer
	DiagLines       []string
	Advice          string
	RemoteRelay     string
	RemoteCAFile    string
	OpenDirectory   func(path string) (upload.Storage, error)
	Integrated      bool
	LockLAN         bool
	SendStatus      func() SendStatus
	Send            *sendpc.Server
}

// SendStatus is the token-free read-only send panel. PairURI and QR are used
// only in the initial loopback HTML; the status endpoint omits them.
type SendStatus struct {
	Ready     bool
	Connected bool
	Device    string
	Remote    string
	PCName    string
	Host      string
	Port      int
	Token     string
	PairURI   string
	QR        *qr.Code
}

type Server struct {
	token           string
	port            int
	snapshot        netguard.Snapshot
	manager         *upload.Manager
	storage         upload.Storage
	maxFileBytes    int64
	uploadChunkSize int64
	uploadURL       string
	localURL        string
	primaryQR       *qr.Code
	uploadTmpl      *template.Template
	localTmpl       *template.Template
	assets          map[string][]byte
	accessLog       io.Writer
	accessMu        sync.Mutex
	diagLines       []string
	advice          string

	settingsMu    sync.Mutex // serializes runtime directory and transport changes
	stateMu       sync.RWMutex
	mode          string
	remoteRelay   string
	remoteCAFile  string
	remoteTarget  *remote.Target
	remoteAgent   *remote.Agent
	remoteURL     string
	remoteQR      *qr.Code
	openDirectory func(path string) (upload.Storage, error)
	integrated    bool
	lockLAN       bool
	sendStatus    func() SendStatus
	send          *sendpc.Server
	perf          *perfStore
	uploadPage    []byte
	sendImportMu  sync.Mutex
	sendImport    *localSendArchive
}

type LocalData struct {
	HasUpload     bool
	UploadURL     string
	SVG           template.HTML
	UploadDir     string
	OtherURLs     []LocalURL
	Unsupported   []netguard.Unsupported
	DiagLines     []string
	Advice        string
	Mode          string
	RemoteMode    bool
	Remote        bool
	ModeLabel     string
	RemoteRelay   string
	RemoteCAFile  string
	RemoteState   string
	RemoteDetail  string
	QuickDirs     []QuickDir
	Integrated    bool
	Roles         string
	UploadReady   bool
	SendReady     bool
	SendConnected bool
	SendDevice    string
	SendHost      string
	SendPort      int
	SendPCName    string
	SendPairURI   string
	SendToken     string
	SendQR        template.HTML
	SendDrop      bool
}

type QuickDir struct {
	Label string
	Path  string
}

type LocalURL struct {
	Interface string
	URL       string
}

type UploadPageData struct {
	ChunkSize int64
	MaxBytes  int64
	LimitText string
}

func New(opts Options) (*Server, error) {
	if opts.Token == "" || opts.Manager == nil || opts.Storage == nil {
		return nil, errors.New("server options incomplete")
	}
	chunkSize := opts.UploadChunkSize
	if chunkSize == 0 {
		chunkSize = upload.ChunkSize
	}
	if chunkSize != upload.ChunkSize && (chunkSize < 1<<20 || chunkSize > upload.MaxLANChunkSize) {
		return nil, errors.New("不支持的局域网分片大小")
	}
	if opts.AccessLog != nil {
		opts.AccessLog = &lockedWriter{w: opts.AccessLog}
	}
	s := &Server{
		token: opts.Token, port: opts.Port, snapshot: opts.Snapshot, manager: opts.Manager,
		storage: opts.Storage, maxFileBytes: opts.MaxFileBytes, uploadChunkSize: chunkSize,
		assets: make(map[string][]byte), accessLog: opts.AccessLog,
		diagLines: append([]string(nil), opts.DiagLines...), advice: opts.Advice,
		mode: ModeLAN, remoteRelay: strings.TrimSpace(opts.RemoteRelay), remoteCAFile: strings.TrimSpace(opts.RemoteCAFile),
		integrated: opts.Integrated, sendStatus: opts.SendStatus, send: opts.Send,
		lockLAN: opts.LockLAN,
		perf:    newPerfStore(),
	}
	if opts.OpenDirectory != nil {
		s.openDirectory = opts.OpenDirectory
	} else {
		s.openDirectory = func(path string) (upload.Storage, error) { return upload.OpenDirectory(path) }
	}
	host := "127.0.0.1"
	s.localURL = "http://" + net.JoinHostPort(host, strconv.Itoa(s.port)) + "/local/" + s.token
	if s.snapshot.HasPrimary {
		s.uploadURL = "http://" + net.JoinHostPort(s.snapshot.Primary.IP, strconv.Itoa(s.port)) + "/u/" + s.token
		code, err := qr.Generate(s.uploadURL)
		if err != nil {
			return nil, err
		}
		s.primaryQR = &code
	}
	var err error
	s.uploadTmpl, err = template.New("upload.html").Parse(string(mustAsset("templates/upload.html")))
	if err != nil {
		return nil, fmt.Errorf("parse upload template: %w", err)
	}
	s.localTmpl, err = template.New("local.html").Parse(string(mustAsset("templates/local.html")))
	if err != nil {
		return nil, fmt.Errorf("parse local template: %w", err)
	}
	for _, name := range []string{"app.css", "app.js", "local.js"} {
		b, err := web.FS.ReadFile("assets/" + name)
		if err != nil {
			return nil, err
		}
		s.assets["/assets/"+name] = b
	}
	page, err := executeTemplate(s.uploadTmpl, UploadPageData{ChunkSize: s.uploadChunkSize, MaxBytes: s.maxFileBytes, LimitText: humanBytes(s.maxFileBytes)})
	if err != nil {
		return nil, err
	}
	s.uploadPage = page
	return s, nil
}

func mustAsset(name string) []byte {
	b, err := web.FS.ReadFile(name)
	if err != nil {
		panic(err)
	}
	return b
}

func (s *Server) UploadURL() string { return s.uploadURL }
func (s *Server) LocalURL() string  { return s.localURL }
func (s *Server) QR() *qr.Code {
	s.stateMu.RLock()
	defer s.stateMu.RUnlock()
	if s.mode == ModeRemote {
		return s.remoteQR
	}
	return s.primaryQR
}

// CandidateURLs returns every eligible non-virtual RFC1918 upload URL, primary first.
func (s *Server) CandidateURLs() []string {
	var out []string
	add := func(c netguard.Candidate) {
		if c.Virtual {
			return
		}
		out = append(out, "http://"+net.JoinHostPort(c.IP, strconv.Itoa(s.port))+"/u/"+s.token)
	}
	if s.snapshot.HasPrimary {
		add(s.snapshot.Primary)
	}
	for _, c := range s.snapshot.Candidates {
		if s.snapshot.HasPrimary && c.IP == s.snapshot.Primary.IP {
			continue
		}
		add(c)
	}
	return out
}

// lockedWriter serializes access logs and remote-agent event logs which are
// written by different goroutines but share the same stderr sink.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

type routeKind int

const (
	routeAsset routeKind = iota
	routeUploadPage
	routeInit
	routeStatus
	routeChunk
	routeComplete
	routeLocal
	routeLocalStatus
	routePerf
	routeHealthz
	routeDirectorySetting
	routeModeSetting
	routeLocalSendFile
	routeLocalSendArchiveBegin
	routeLocalSendArchiveDir
	routeLocalSendArchiveFile
	routeLocalSendArchiveComplete
	routeLocalSendArchiveCancel
)

type route struct {
	kind  routeKind
	allow string
	token string
	id    string
	index int
}

func (rt route) permits(method string) bool {
	if method == rt.allow {
		return true
	}
	return rt.allow == "GET" && method == "HEAD"
}

func (rt route) allowHeader() string {
	if rt.allow == "GET" {
		return "GET, HEAD"
	}
	return rt.allow
}

func parseIndex(seg string) int {
	if seg == "" {
		return -1
	}
	for _, c := range []byte(seg) {
		if c < '0' || c > '9' {
			return -1
		}
	}
	n, err := strconv.Atoi(seg)
	if err != nil || n < 0 {
		return -1
	}
	return n
}

func matchRoute(path string) (route, bool) {
	if path == "/healthz" {
		return route{kind: routeHealthz, allow: "GET"}, true
	}
	switch path {
	case "/assets/app.css", "/assets/app.js", "/assets/local.js":
		return route{kind: routeAsset, allow: "GET", id: path}, true
	}
	if path == "/u" || path == "/u/" {
		return route{kind: routeUploadPage, allow: "GET", token: ""}, true
	}
	if strings.HasPrefix(path, "/u/") {
		rest := strings.TrimPrefix(path, "/u/")
		tok := rest
		tail := ""
		if i := strings.IndexByte(rest, '/'); i >= 0 {
			tok, tail = rest[:i], rest[i+1:]
		}
		if tail == "" {
			return route{kind: routeUploadPage, allow: "GET", token: tok}, true
		}
		if tail == "api/uploads" {
			return route{kind: routeInit, allow: "POST", token: tok}, true
		}
		if tail == "api/perf" {
			return route{kind: routePerf, allow: "POST", token: tok, id: "upload"}, true
		}
		if strings.HasPrefix(tail, "api/uploads/") {
			parts := strings.Split(strings.TrimPrefix(tail, "api/uploads/"), "/")
			switch {
			case len(parts) == 1 && parts[0] != "":
				return route{kind: routeStatus, allow: "GET", token: tok, id: parts[0]}, true
			case len(parts) == 2 && parts[0] != "" && parts[1] == "complete":
				return route{kind: routeComplete, allow: "POST", token: tok, id: parts[0]}, true
			case len(parts) == 3 && parts[0] != "" && parts[1] == "chunks":
				return route{kind: routeChunk, allow: "PUT", token: tok, id: parts[0], index: parseIndex(parts[2])}, true
			}
		}
		return route{}, false
	}
	if path == "/local" || path == "/local/" {
		return route{kind: routeLocal, allow: "GET", token: ""}, true
	}
	if strings.HasPrefix(path, "/local/") {
		rest := strings.TrimPrefix(path, "/local/")
		if rest != "" && !strings.Contains(rest, "/") {
			return route{kind: routeLocal, allow: "GET", token: rest}, true
		}
		parts := strings.Split(rest, "/")
		if len(parts) == 3 && parts[0] != "" && parts[1] == "api" {
			switch parts[2] {
			case "directory":
				return route{kind: routeDirectorySetting, allow: "POST", token: parts[0]}, true
			case "mode":
				return route{kind: routeModeSetting, allow: "POST", token: parts[0]}, true
			case "status":
				return route{kind: routeLocalStatus, allow: "GET", token: parts[0]}, true
			case "perf":
				return route{kind: routePerf, allow: "POST", token: parts[0], id: "local"}, true
			}
		}
		if len(parts) == 4 && parts[0] != "" && parts[1] == "api" && parts[2] == "send" {
			switch parts[3] {
			case "file":
				return route{kind: routeLocalSendFile, allow: "POST", token: parts[0]}, true
			case "archive":
				return route{kind: routeLocalSendArchiveBegin, allow: "POST", token: parts[0]}, true
			}
		}
		if len(parts) == 6 && parts[0] != "" && parts[1] == "api" && parts[2] == "send" && parts[3] == "archive" && parts[4] != "" {
			switch parts[5] {
			case "dir":
				return route{kind: routeLocalSendArchiveDir, allow: "POST", token: parts[0], id: parts[4]}, true
			case "file":
				return route{kind: routeLocalSendArchiveFile, allow: "POST", token: parts[0], id: parts[4]}, true
			case "complete":
				return route{kind: routeLocalSendArchiveComplete, allow: "POST", token: parts[0], id: parts[4]}, true
			case "cancel":
				return route{kind: routeLocalSendArchiveCancel, allow: "POST", token: parts[0], id: parts[4]}, true
			}
		}
	}
	return route{}, false
}

type errorJSON struct {
	Error   string         `json:"error"`
	Message string         `json:"message"`
	Details map[string]any `json:"details"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		status = 500
		b = []byte("{\"error\":\"INTERNAL_ERROR\",\"message\":\"内部错误\",\"details\":{}}")
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

func writeAPIError(w http.ResponseWriter, e *apperr.Error) {
	if e == nil {
		e = apperr.New(500, "INTERNAL_ERROR", "内部错误")
	}
	details := e.Details
	if details == nil {
		details = map[string]any{}
	}
	writeJSON(w, e.Status, errorJSON{Error: e.Code, Message: e.Message, Details: details})
}

func mapError(err error) *apperr.Error {
	var ae *apperr.Error
	if errors.As(err, &ae) {
		return ae
	}
	if oserr.IsDiskFull(err) {
		return apperr.New(507, "DISK_FULL", "上传目录所在的磁盘可用空间不足")
	}
	if errors.Is(err, upload.ErrChunkSize) || errors.Is(err, io.ErrUnexpectedEOF) {
		return apperr.New(400, "CHUNK_SIZE_MISMATCH", "分片实际字节数不正确")
	}
	return apperr.New(500, "INTERNAL_ERROR", "内部错误")
}

type accessRecorder struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (w *accessRecorder) WriteHeader(code int) {
	if !w.wrote {
		w.status = code
		w.wrote = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *accessRecorder) Write(p []byte) (int, error) {
	if !w.wrote {
		w.status = 200
		w.wrote = true
	}
	return w.ResponseWriter.Write(p)
}

func (w *accessRecorder) Unwrap() http.ResponseWriter { return w.ResponseWriter }

type headWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
	n      int64
}

func (w *headWriter) WriteHeader(code int) {
	if !w.wrote {
		w.status = code
		w.wrote = true
	}
}

func (w *headWriter) Write(p []byte) (int, error) {
	if !w.wrote {
		w.status = 200
		w.wrote = true
	}
	w.n += int64(len(p))
	return len(p), nil
}

func (w *headWriter) finish() {
	if !w.wrote {
		w.status = 200
		w.wrote = true
	}
	if w.Header().Get("Content-Length") == "" {
		w.Header().Set("Content-Length", strconv.FormatInt(w.n, 10))
	}
	w.ResponseWriter.WriteHeader(w.status)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	rec := &accessRecorder{ResponseWriter: w}
	var out http.ResponseWriter = rec
	var head *headWriter
	if r.Method == "HEAD" {
		head = &headWriter{ResponseWriter: rec}
		out = head
	}
	defer func() {
		if recover() != nil {
			writeAPIError(out, apperr.New(500, "INTERNAL_ERROR", "内部错误"))
		}
		if head != nil {
			head.finish()
		}
		s.logAccess(r, rec, start, time.Since(start))
	}()
	s.setSecurityHeaders(out)
	src, ok := netguard.SourceIPv4(r.RemoteAddr)
	if !ok || !netguard.AllowedSource(src) {
		writeAPIError(out, apperr.New(403, "SOURCE_FORBIDDEN", "只允许受支持的局域网来源"))
		return
	}
	rt, ok := matchRoute(r.URL.Path)
	if !ok {
		writeAPIError(out, apperr.New(404, "NOT_FOUND", "接口不存在"))
		return
	}
	if !rt.permits(r.Method) {
		out.Header().Set("Allow", rt.allowHeader())
		writeAPIError(out, apperr.New(405, "METHOD_NOT_ALLOWED", "请求方法不在白名单"))
		return
	}
	if rt.kind != routeAsset && rt.kind != routeHealthz && !token.Equal(s.token, rt.token) {
		writeAPIError(out, apperr.New(403, "TOKEN_INVALID", "上传令牌无效"))
		return
	}
	if rt.kind != routeHealthz && s.currentMode() == ModeRemote && !src.IsLoopback() {
		writeAPIError(out, apperr.New(403, "MODE_UNAVAILABLE", "当前是远程模式，局域网直连入口已关闭；请使用电脑本地页或远程加密链接"))
		return
	}
	if (rt.kind == routeLocal || rt.kind == routeLocalStatus || rt.kind == routeDirectorySetting || rt.kind == routeModeSetting || rt.kind == routeLocalSendFile || rt.kind == routeLocalSendArchiveBegin || rt.kind == routeLocalSendArchiveDir || rt.kind == routeLocalSendArchiveFile || rt.kind == routeLocalSendArchiveComplete || rt.kind == routeLocalSendArchiveCancel || (rt.kind == routePerf && rt.id == "local")) && !src.IsLoopback() {
		writeAPIError(out, apperr.New(403, "LOCAL_ONLY", "本地页面只允许回环访问"))
		return
	}
	switch rt.kind {
	case routeAsset:
		s.handleAsset(out, rt.id)
	case routeUploadPage:
		s.handleUploadPage(out)
	case routeLocal:
		s.handleLocal(out)
	case routeLocalStatus:
		s.handleLocalStatus(out)
	case routePerf:
		s.handlePerf(out, r, rt.id == "local")
	case routeHealthz:
		s.handleHealthz(out)
	case routeDirectorySetting:
		s.handleSetDirectory(out, r)
	case routeModeSetting:
		s.handleSetMode(out, r)
	case routeLocalSendFile:
		s.handleLocalSendFile(out, r)
	case routeLocalSendArchiveBegin:
		s.handleLocalArchiveBegin(out, r)
	case routeLocalSendArchiveDir:
		s.handleLocalArchiveDir(out, r, rt.id)
	case routeLocalSendArchiveFile:
		s.handleLocalArchiveFile(out, r, rt.id)
	case routeLocalSendArchiveComplete:
		s.handleLocalArchiveComplete(out, r, rt.id)
	case routeLocalSendArchiveCancel:
		s.handleLocalArchiveCancel(out, r, rt.id)
	case routeInit:
		s.handleInit(out, r)
	case routeStatus:
		s.handleStatus(out, rt.id)
	case routeChunk:
		s.handleChunk(out, r, rt.id, rt.index)
	case routeComplete:
		s.handleComplete(out, r, rt.id)
	}
}

func (s *Server) handleHealthz(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Length", "3")
	w.WriteHeader(200)
	_, _ = w.Write([]byte("ok\n"))
}

func (s *Server) setSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Security-Policy", CSP)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

func safeLogValue(v string, max int) string {
	var b strings.Builder
	for _, r := range v {
		if r >= 0x21 && r <= 0x7e {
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

func remoteHostForLog(remote string) string {
	host := remote
	if h, _, err := net.SplitHostPort(remote); err == nil {
		host = h
	}
	return safeLogValue(host, 64)
}

func routeForLog(path string) string {
	rt, ok := matchRoute(path)
	if !ok {
		if path == "/" {
			return "/"
		}
		return "/{unknown}"
	}
	switch rt.kind {
	case routeAsset:
		return rt.id
	case routeUploadPage:
		return "/u/{token}"
	case routeInit:
		return "/u/{token}/api/uploads"
	case routeStatus:
		return "/u/{token}/api/uploads/{uploadId}"
	case routeChunk:
		return "/u/{token}/api/uploads/{uploadId}/chunks/{index}"
	case routeComplete:
		return "/u/{token}/api/uploads/{uploadId}/complete"
	case routeLocal:
		return "/local/{token}"
	case routeLocalStatus:
		return "/local/{token}/api/status"
	case routePerf:
		if rt.id == "local" {
			return "/local/{token}/api/perf"
		}
		return "/u/{token}/api/perf"
	case routeDirectorySetting:
		return "/local/{token}/api/directory"
	case routeModeSetting:
		return "/local/{token}/api/mode"
	case routeLocalSendFile:
		return "/local/{token}/api/send/file"
	case routeLocalSendArchiveBegin:
		return "/local/{token}/api/send/archive"
	case routeLocalSendArchiveDir:
		return "/local/{token}/api/send/archive/{id}/dir"
	case routeLocalSendArchiveFile:
		return "/local/{token}/api/send/archive/{id}/file"
	case routeLocalSendArchiveComplete:
		return "/local/{token}/api/send/archive/{id}/complete"
	case routeLocalSendArchiveCancel:
		return "/local/{token}/api/send/archive/{id}/cancel"
	case routeHealthz:
		return "/healthz"
	default:
		return "/{unknown}"
	}
}

func (s *Server) logAccess(r *http.Request, rec *accessRecorder, started time.Time, elapsed time.Duration) {
	if s.accessLog == nil {
		return
	}
	status := rec.status
	if status == 0 {
		status = 200
	}
	method := safeLogValue(r.Method, 24)
	route := routeForLog(r.URL.Path)
	s.accessMu.Lock()
	defer s.accessMu.Unlock()
	_, _ = fmt.Fprintf(s.accessLog, "access remote=%s method=%s route=%s status=%d duration_ms=%d started_at=%s ended_at=%s\n",
		remoteHostForLog(r.RemoteAddr), method, route, status, elapsed.Milliseconds(), started.UTC().Format(time.RFC3339Nano), started.Add(elapsed).UTC().Format(time.RFC3339Nano))
}

func (s *Server) handleAsset(w http.ResponseWriter, path string) {
	b := s.assets[path]
	if strings.HasSuffix(path, ".css") {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	} else {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(200)
	_, _ = w.Write(b)
}

func humanBytes(n int64) string {
	const (
		kib = int64(1 << 10)
		mib = 1 << 20
		gib = 1 << 30
	)
	switch {
	case n > 0 && n%gib == 0:
		return fmt.Sprintf("%d GiB", n/gib)
	case n > 0 && n%mib == 0:
		return fmt.Sprintf("%d MiB", n/mib)
	case n > 0 && n%kib == 0:
		return fmt.Sprintf("%d KiB", n/kib)
	default:
		return fmt.Sprintf("%d 字节", n)
	}
}

func executeTemplate(t *template.Template, data any) ([]byte, error) {
	var b bytes.Buffer
	if err := t.Execute(&b, data); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func (s *Server) handleUploadPage(w http.ResponseWriter) {
	b := s.uploadPage
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(200)
	_ = http.NewResponseController(w).Flush()
	_, _ = w.Write(b)
}

func (s *Server) handleLocal(w http.ResponseWriter) {
	s.stateMu.RLock()
	mode := s.mode
	if mode == "" {
		mode = ModeLAN
	}
	remoteURL, relay, caFile := s.remoteURL, s.remoteRelay, s.remoteCAFile
	remoteCode, agent := s.remoteQR, s.remoteAgent
	s.stateMu.RUnlock()

	status := remote.Status{State: "lan", Detail: "局域网直连模式"}
	if agent != nil {
		status = agent.Status()
	} else if mode == ModeRemote {
		status = remote.Status{State: "unavailable", Detail: "远程中继未连接"}
	}
	data := LocalData{
		Mode: mode, RemoteMode: mode == ModeRemote, ModeLabel: "局域网直连",
		UploadDir: s.manager.ActiveStorage().RootPath(), DiagLines: s.diagLines, Advice: s.advice,
		RemoteRelay: relay, RemoteCAFile: caFile, RemoteState: status.State, RemoteDetail: status.Detail,
		QuickDirs: quickDirectoryList(),
	}
	if data.RemoteMode {
		data.ModeLabel = "远程模式（端到端加密中继）"
		data.HasUpload = remoteURL != "" && remoteCode != nil
		data.UploadURL = remoteURL
		if remoteCode != nil {
			data.SVG = template.HTML(remoteCode.Matrix.SVG())
		}
	} else {
		data.HasUpload = s.uploadURL != ""
		data.UploadURL = s.uploadURL
		if s.primaryQR != nil {
			data.SVG = template.HTML(s.primaryQR.Matrix.SVG())
		}
	}
	if s.integrated {
		data.Integrated = true
		data.SendDrop = s.send != nil
		data.Roles = "upload,send"
		data.UploadReady = true
		if s.sendStatus != nil {
			st := s.sendStatus()
			data.SendReady = st.Ready
			data.SendConnected = st.Connected
			data.SendDevice = st.Device
			data.SendHost = st.Host
			data.SendPort = st.Port
			data.SendPCName = st.PCName
			data.SendPairURI = st.PairURI
			data.SendToken = st.Token
			if st.QR != nil {
				data.SendQR = template.HTML(st.QR.Matrix.SVG())
			}
		}
	}
	data.Unsupported = append(data.Unsupported, s.snapshot.Unsupported...)
	for _, c := range s.snapshot.Candidates {
		if c.Virtual {
			data.Unsupported = append(data.Unsupported, netguard.Unsupported{Interface: c.Interface, IP: c.IP, Reason: "VPN/虚拟网卡地址，不用于上传"})
			continue
		}
		if mode == ModeRemote {
			continue
		}
		if s.snapshot.HasPrimary && c.IP == s.snapshot.Primary.IP {
			continue
		}
		u := "http://" + net.JoinHostPort(c.IP, strconv.Itoa(s.port)) + "/u/" + s.token
		data.OtherURLs = append(data.OtherURLs, LocalURL{Interface: c.Interface, URL: u})
	}
	b, err := executeTemplate(s.localTmpl, data)
	if err != nil {
		writeAPIError(w, mapError(err))
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(200)
	_, _ = w.Write(b)
}

// handleLocalStatus is a read-only loopback status poll. It never contains a
// token, upload URL, pairing URI, or saved file path.
func (s *Server) handleLocalStatus(w http.ResponseWriter) {
	uploadReady := s.integrated
	info := map[string]any{"integrated": s.integrated, "roles": "", "mode": s.currentMode(), "uploadReady": uploadReady, "uploadDir": s.manager.ActiveStorage().RootPath(), "sendReady": false, "connected": false, "device": ""}
	if s.integrated {
		info["roles"] = "upload,send"
		if s.sendStatus != nil {
			st := s.sendStatus()
			info["sendReady"] = st.Ready
			info["connected"] = st.Connected
			info["device"] = st.Device
			info["sendPort"] = st.Port
			info["sendHost"] = st.Host
		}
	}
	if s.send != nil {
		snap := s.send.Snapshot()
		info["sendQueue"] = localSendQueueItems(snap)
		if imp := s.localImportStatus(); imp != nil {
			info["localImport"] = imp
		}
	}
	writeJSON(w, 200, info)
}

const maxJSONBody = 64 << 10

func decodeJSONRequest(r *http.Request, dst any) *apperr.Error {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxJSONBody+1))
	if err != nil {
		return apperr.New(400, "BAD_REQUEST", "无法读取请求体")
	}
	if len(body) > maxJSONBody {
		return apperr.New(413, "REQUEST_TOO_LARGE", "请求体过大")
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return apperr.New(400, "INVALID_JSON", "请求不是有效的 JSON")
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return apperr.New(400, "INVALID_JSON", "请求包含多余内容")
	}
	return nil
}

func (s *Server) handleInit(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name    string          `json:"name"`
		Size    *int64          `json:"size"`
		Path    json.RawMessage `json:"path"`
		Dir     json.RawMessage `json:"dir"`
		SaveDir json.RawMessage `json:"saveDir"`
		Root    json.RawMessage `json:"root"`
	}
	if ae := decodeJSONRequest(r, &req); ae != nil {
		writeAPIError(w, ae)
		return
	}
	if req.Path != nil || req.Dir != nil || req.SaveDir != nil || req.Root != nil {
		writeAPIError(w, apperr.New(400, "CLIENT_PATH_FORBIDDEN", "上传路径由电脑端设置，手机请求不能携带路径字段"))
		return
	}
	if req.Size == nil {
		writeAPIError(w, apperr.New(400, "INVALID_SIZE", "缺少文件大小"))
		return
	}
	result, err := s.manager.InitializeWithChunkSize(req.Name, *req.Size, s.uploadChunkSize)
	if err != nil {
		writeAPIError(w, mapError(err))
		return
	}
	writeJSON(w, 200, result)
}

func (s *Server) handleStatus(w http.ResponseWriter, id string) {
	st, err := s.manager.Status(id)
	if err != nil {
		writeAPIError(w, mapError(err))
		return
	}
	writeJSON(w, 200, st)
}

func (s *Server) handleChunk(w http.ResponseWriter, r *http.Request, id string, index int) {
	if err := s.manager.PutChunk(id, index, r.ContentLength, r.Body); err != nil {
		writeAPIError(w, mapError(err))
		return
	}
	writeJSON(w, 200, struct {
		Received int `json:"received"`
	}{index})
}

func (s *Server) handleComplete(w http.ResponseWriter, r *http.Request, id string) {
	var req struct {
		SHA256 string `json:"sha256"`
	}
	if ae := decodeJSONRequest(r, &req); ae != nil {
		writeAPIError(w, ae)
		return
	}
	rc, err := s.manager.Complete(id, req.SHA256)
	if err != nil {
		writeAPIError(w, mapError(err))
		return
	}
	writeJSON(w, 200, rc)
}
