package server

import (
	"archive/zip"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"vapralan/internal/apperr"
	"vapralan/internal/filename"
	"vapralan/internal/sendpc"
	"vapralan/internal/sendzip"
)

var errLocalZipTooLarge = errors.New("local ZIP exceeds max bytes")

// localSendArchive is the single in-progress browser folder-to-ZIP stream.
type localSendArchive struct {
	id           string
	originalName string
	tmpPath      string
	f            *os.File
	zw           *zip.Writer
	entries      map[string]bool
	totalBytes   int64
	rawBytes     atomic.Int64
	zipBytes     atomic.Int64
	busy         atomic.Bool
	cancelled    atomic.Bool
}

type localZipLimitWriter struct {
	w    io.Writer
	sess *localSendArchive
	max  int64
}

func (w *localZipLimitWriter) Write(p []byte) (int, error) {
	if w.sess.zipBytes.Load()+int64(len(p)) > w.max {
		return 0, errLocalZipTooLarge
	}
	n, err := w.w.Write(p)
	w.sess.zipBytes.Add(int64(n))
	return n, err
}

type localRawCounter struct {
	r    io.Reader
	sess *localSendArchive
}

func (r *localRawCounter) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	r.sess.rawBytes.Add(int64(n))
	return n, err
}

func newLocalImportID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func validLocalSendFileName(name string) bool {
	if name == "" || name == "." || name == ".." || len(name) > 1024 {
		return false
	}
	clean, ae := filename.Sanitize(name)
	return ae == nil && clean == name
}

func validLocalFolderName(name string) bool {
	if name == "" || len(name) > 1024 {
		return false
	}
	clean, ae := filename.Sanitize(name)
	return ae == nil && clean == name && !strings.EqualFold(clean, ".") && !strings.EqualFold(clean, "..")
}

func validLocalArchiveRel(raw string) bool {
	if raw == "" || len(raw) > 4096 || strings.HasPrefix(raw, "/") || strings.Contains(raw, "\\") || strings.ContainsRune(raw, '\x00') || strings.ContainsAny(raw, "\r\n") {
		return false
	}
	if path.IsAbs(raw) || filepath.IsAbs(raw) || path.Clean(raw) != raw {
		return false
	}
	for _, part := range strings.Split(raw, "/") {
		if part == "" || part == "." || part == ".." || !validLocalSendFileName(part) {
			return false
		}
	}
	return true
}

func (s *Server) localSendUnavailable(w http.ResponseWriter) bool {
	if s.send == nil {
		writeAPIError(w, apperr.New(409, "SEND_UNAVAILABLE", "本地页拖拽发送仅在一键启动 start 模式可用"))
		return true
	}
	return false
}

func (s *Server) localSendOriginOK(r *http.Request) bool {
	if origin := r.Header.Get("Origin"); origin != "" && !sameLocalOrigin(r, origin) {
		return false
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		return false
	}
	return true
}

func (s *Server) localArchiveByID(id string) *localSendArchive {
	s.sendImportMu.Lock()
	defer s.sendImportMu.Unlock()
	if s.sendImport != nil && s.sendImport.id == id {
		return s.sendImport
	}
	return nil
}

func (s *Server) closePendingLocalImport() {
	s.sendImportMu.Lock()
	sess := s.sendImport
	s.sendImport = nil
	s.sendImportMu.Unlock()
	if sess != nil {
		_ = sess.f.Close()
		_ = os.Remove(sess.tmpPath)
	}
}

func (s *Server) discardLocalArchive(sess *localSendArchive) {
	if sess == nil {
		return
	}
	s.sendImportMu.Lock()
	if s.sendImport == sess {
		s.sendImport = nil
	}
	s.sendImportMu.Unlock()
	_ = sess.f.Close()
	_ = os.Remove(sess.tmpPath)
}

func (s *Server) handleLocalSendFile(w http.ResponseWriter, r *http.Request) {
	if s.localSendUnavailable(w) {
		return
	}
	if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/octet-stream") || !s.localSendOriginOK(r) {
		writeAPIError(w, apperr.New(403, "LOCAL_WRITE_FORBIDDEN", "只接受本机同源本地页的发送请求"))
		return
	}
	name := r.URL.Query().Get("name")
	if !validLocalSendFileName(name) {
		writeAPIError(w, apperr.New(400, "INVALID_FILE_NAME", "文件名包含路径、控制字符或保留名称"))
		return
	}
	if r.ContentLength >= 0 && r.ContentLength > s.maxFileBytes {
		writeAPIError(w, apperr.New(413, "FILE_TOO_LARGE", "文件超过发送大小上限"))
		return
	}
	f, err := os.CreateTemp(s.send.StagingDir(), ".vapra-local-file-*.tmp")
	if err != nil {
		writeAPIError(w, apperr.New(507, "SEND_STAGING_UNAVAILABLE", "无法创建发送临时文件，请查看电脑磁盘空间"))
		return
	}
	tmp := f.Name()
	ok := false
	defer func() {
		_ = f.Close()
		if !ok {
			_ = os.Remove(tmp)
		}
	}()
	n, err := io.Copy(f, io.LimitReader(r.Body, s.maxFileBytes+1))
	if err != nil {
		writeAPIError(w, apperr.New(400, "UPLOAD_READ_FAILED", "读取上传文件失败，临时文件已清理；可改用 PC 浮窗拖拽或“选择文件”"))
		return
	}
	if n > s.maxFileBytes {
		writeAPIError(w, apperr.New(413, "FILE_TOO_LARGE", "文件超过发送大小上限，临时文件已清理；可改用 PC 浮窗拖拽或“选择文件”"))
		return
	}
	if err := f.Close(); err != nil {
		writeAPIError(w, apperr.New(500, "UPLOAD_WRITE_FAILED", "写入临时发送文件失败，可改用 PC 浮窗拖拽或“选择文件”"))
		return
	}
	id, err := s.send.EnqueueStagedFile(tmp, name)
	if err != nil {
		writeAPIError(w, apperr.New(409, "SEND_ENQUEUE_FAILED", "加入发送队列失败："+err.Error()+"；可改用 PC 浮窗拖拽或“选择文件”"))
		return
	}
	ok = true
	writeJSON(w, 200, map[string]any{"ok": true, "id": id})
}

func (s *Server) handleLocalArchiveBegin(w http.ResponseWriter, r *http.Request) {
	if s.localSendUnavailable(w) {
		return
	}
	if !s.allowLocalMutation(r) || !s.localSendOriginOK(r) {
		writeAPIError(w, apperr.New(403, "LOCAL_WRITE_FORBIDDEN", "只接受本机同源本地页的发送请求"))
		return
	}
	var req struct {
		Name       string `json:"name"`
		TotalBytes int64  `json:"totalBytes"`
	}
	if ae := decodeJSONRequest(r, &req); ae != nil {
		writeAPIError(w, ae)
		return
	}
	if !validLocalFolderName(req.Name) || req.TotalBytes < 0 {
		writeAPIError(w, apperr.New(400, "INVALID_ARCHIVE_NAME", "文件夹名或大小无效"))
		return
	}
	rootEntry, err := sendzip.EntryName(req.Name, ".")
	if err != nil {
		writeAPIError(w, apperr.New(400, "INVALID_ARCHIVE_NAME", "文件夹名无效"))
		return
	}
	s.sendImportMu.Lock()
	if s.sendImport != nil {
		s.sendImportMu.Unlock()
		writeAPIError(w, apperr.New(409, "IMPORT_BUSY", "已有本地页文件夹正在打包，请等它完成或取消后再试"))
		return
	}
	s.sendImportMu.Unlock()
	id, err := newLocalImportID()
	if err != nil {
		writeAPIError(w, apperr.New(500, "INTERNAL_ERROR", "无法创建临时打包任务"))
		return
	}
	f, err := os.CreateTemp(s.send.StagingDir(), ".vapra-local-zip-*.tmp")
	if err != nil {
		writeAPIError(w, apperr.New(507, "SEND_STAGING_UNAVAILABLE", "无法创建临时 ZIP，请检查磁盘空间；可改用 PC 浮窗拖拽或“选择文件”"))
		return
	}
	sess := &localSendArchive{id: id, originalName: req.Name, tmpPath: f.Name(), f: f, entries: make(map[string]bool), totalBytes: req.TotalBytes}
	sess.zw = zip.NewWriter(&localZipLimitWriter{w: f, sess: sess, max: s.maxFileBytes})
	_, err = sess.zw.CreateHeader(&zip.FileHeader{Name: rootEntry, Method: zip.Store, Modified: time.Now()})
	if err == nil {
		sess.entries[rootEntry] = true
		s.sendImportMu.Lock()
		if s.sendImport != nil {
			s.sendImportMu.Unlock()
			_ = f.Close()
			_ = os.Remove(sess.tmpPath)
			err = errors.New("import busy")
		} else {
			s.sendImport = sess
			s.sendImportMu.Unlock()
		}
	} else {
		_ = f.Close()
		_ = os.Remove(sess.tmpPath)
	}
	if err != nil {
		writeAPIError(w, apperr.New(409, "IMPORT_BUSY", "已有本地页文件夹正在打包，或无法开始压缩)"))
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "id": id, "name": req.Name})
}

func (s *Server) handleLocalArchiveDir(w http.ResponseWriter, r *http.Request, id string) {
	sess := s.localArchiveByID(id)
	if sess == nil {
		writeAPIError(w, apperr.New(404, "IMPORT_NOT_FOUND", "临时打包任务不存在或已完成"))
		return
	}
	if !s.allowLocalMutation(r) || !s.localSendOriginOK(r) {
		writeAPIError(w, apperr.New(403, "LOCAL_WRITE_FORBIDDEN", "只接受本机同源本地页的写入请求"))
		return
	}
	var req struct {
		Path string `json:"path"`
	}
	if ae := decodeJSONRequest(r, &req); ae != nil {
		writeAPIError(w, ae)
		return
	}
	if !validLocalArchiveRel(req.Path) {
		writeAPIError(w, apperr.New(400, "INVALID_ARCHIVE_PATH", "目录路径必须是安全的相对路径"))
		return
	}
	if !sess.busy.CompareAndSwap(false, true) {
		writeAPIError(w, apperr.New(409, "IMPORT_BUSY", "该文件夹正在写入其他条目"))
		return
	}
	defer sess.busy.Store(false)
	if sess.cancelled.Load() {
		s.discardLocalArchive(sess)
		writeAPIError(w, apperr.New(409, "IMPORT_CANCELED", "导入已取消，临时 ZIP 已清理"))
		return
	}
	name, err := sendzip.EntryName(sess.originalName, req.Path)
	if err != nil {
		writeAPIError(w, apperr.New(400, "INVALID_ARCHIVE_PATH", "目录路径无效"))
		return
	}
	name = strings.TrimSuffix(name, "/") + "/"
	if sess.entries[name] {
		writeAPIError(w, apperr.New(409, "DUPLICATE_ARCHIVE_ENTRY", "ZIP 中已有相同目录条目"))
		return
	}
	if _, err := sess.zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store, Modified: time.Now()}); err != nil {
		s.discardLocalArchive(sess)
		writeAPIError(w, apperr.New(413, "FILE_TOO_LARGE", "压缩包超过发送大小上限；可改用 PC 浮窗拖拽或“选择文件夹”"))
		return
	}
	sess.entries[name] = true
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleLocalArchiveFile(w http.ResponseWriter, r *http.Request, id string) {
	sess := s.localArchiveByID(id)
	if sess == nil {
		writeAPIError(w, apperr.New(404, "IMPORT_NOT_FOUND", "临时打包任务不存在或已完成"))
		return
	}
	if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/octet-stream") || !s.localSendOriginOK(r) {
		writeAPIError(w, apperr.New(403, "LOCAL_WRITE_FORBIDDEN", "只接受本机同源本地页的写入请求"))
		return
	}
	rel := r.URL.Query().Get("path")
	if !validLocalArchiveRel(rel) {
		writeAPIError(w, apperr.New(400, "INVALID_ARCHIVE_PATH", "文件路径必须是安全的相对路径"))
		return
	}
	name, err := sendzip.EntryName(sess.originalName, rel)
	if err != nil {
		writeAPIError(w, apperr.New(400, "INVALID_ARCHIVE_PATH", "文件路径无效"))
		return
	}
	if !sess.busy.CompareAndSwap(false, true) {
		writeAPIError(w, apperr.New(409, "IMPORT_BUSY", "该文件夹正在写入其他条目"))
		return
	}
	defer sess.busy.Store(false)
	if sess.cancelled.Load() {
		s.discardLocalArchive(sess)
		writeAPIError(w, apperr.New(409, "IMPORT_CANCELED", "导入已取消，临时 ZIP 已清理"))
		return
	}
	if sess.entries[name] {
		writeAPIError(w, apperr.New(409, "DUPLICATE_ARCHIVE_ENTRY", "ZIP 中已有相同文件条目"))
		return
	}
	entry, err := sess.zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: time.Now()})
	if err != nil {
		s.discardLocalArchive(sess)
		writeAPIError(w, apperr.New(413, "FILE_TOO_LARGE", "压缩包超过发送大小上限；可改用 PC 浮窗拖拽或“选择文件夹”"))
		return
	}
	sess.entries[name] = true
	_, err = io.Copy(entry, &localRawCounter{r: r.Body, sess: sess})
	if err != nil {
		s.discardLocalArchive(sess)
		if r.Context().Err() != nil || errors.Is(err, errLocalZipTooLarge) {
			writeAPIError(w, apperr.New(413, "FILE_TOO_LARGE", "文件过大或压缩包超过发送大小上限，已清理临时 ZIP；可改用 PC 浮窗拖拽或“选择文件夹”"))
		} else {
			writeAPIError(w, apperr.New(400, "UPLOAD_READ_FAILED", "读取上传文件失败，已清理临时 ZIP；可改用 PC 浮窗拖拽或“选择文件夹”"))
		}
		return
	}
	if sess.cancelled.Load() {
		s.discardLocalArchive(sess)
		writeAPIError(w, apperr.New(409, "IMPORT_CANCELED", "导入已取消，临时 ZIP 已清理"))
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "rawBytes": sess.rawBytes.Load()})
}

func (s *Server) handleLocalArchiveComplete(w http.ResponseWriter, r *http.Request, id string) {
	sess := s.localArchiveByID(id)
	if sess == nil {
		writeAPIError(w, apperr.New(404, "IMPORT_NOT_FOUND", "临时打包任务不存在或已完成"))
		return
	}
	if !s.allowLocalMutation(r) || !s.localSendOriginOK(r) {
		writeAPIError(w, apperr.New(403, "LOCAL_WRITE_FORBIDDEN", "只接受本机同源本地页的写入请求"))
		return
	}
	if !sess.busy.CompareAndSwap(false, true) {
		writeAPIError(w, apperr.New(409, "IMPORT_BUSY", "该文件夹正在写入其他条目"))
		return
	}
	if sess.cancelled.Load() {
		s.discardLocalArchive(sess)
		writeAPIError(w, apperr.New(409, "IMPORT_CANCELED", "导入已取消，临时 ZIP 已清理"))
		return
	}
	err := sess.zw.Close()
	if err != nil {
		s.discardLocalArchive(sess)
		writeAPIError(w, apperr.New(413, "FILE_TOO_LARGE", "压缩包超过发送大小上限，已清理临时 ZIP；可改用 PC 浮窗拖拽或“选择文件夹”"))
		return
	}
	if err := sess.f.Sync(); err != nil {
		s.discardLocalArchive(sess)
		writeAPIError(w, apperr.New(507, "DISK_FULL", "打包时磁盘写入失败，已清理临时 ZIP"))
		return
	}
	if err := sess.f.Close(); err != nil {
		s.discardLocalArchive(sess)
		writeAPIError(w, apperr.New(500, "UPLOAD_WRITE_FAILED", "关闭临时 ZIP 失败，已清理临时文件"))
		return
	}
	st, err := os.Stat(sess.tmpPath)
	if err != nil || st.Size() > s.maxFileBytes {
		s.discardLocalArchive(sess)
		writeAPIError(w, apperr.New(413, "FILE_TOO_LARGE", "压缩包超过发送大小上限，已清理临时 ZIP"))
		return
	}
	s.sendImportMu.Lock()
	if s.sendImport == sess {
		s.sendImport = nil
	}
	s.sendImportMu.Unlock()
	qid, zipName, err := s.send.EnqueueStagedArchive(sess.tmpPath, sess.originalName)
	if err != nil {
		_ = os.Remove(sess.tmpPath)
		writeAPIError(w, apperr.New(409, "SEND_ENQUEUE_FAILED", "加入发送队列失败："+err.Error()+"；临时 ZIP 已清理"))
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "id": qid, "zipName": zipName})
}

func (s *Server) handleLocalArchiveCancel(w http.ResponseWriter, r *http.Request, id string) {
	sess := s.localArchiveByID(id)
	if sess == nil {
		writeAPIError(w, apperr.New(404, "IMPORT_NOT_FOUND", "临时打包任务不存在或已完成"))
		return
	}
	if !s.allowLocalMutation(r) || !s.localSendOriginOK(r) {
		writeAPIError(w, apperr.New(403, "LOCAL_WRITE_FORBIDDEN", "只接受本机同源本地页的写入请求"))
		return
	}
	if sess.busy.Load() {
		sess.cancelled.Store(true)
		writeJSON(w, 200, map[string]any{"ok": true, "cancelRequested": true})
		return
	}
	s.discardLocalArchive(sess)
	writeJSON(w, 200, map[string]any{"ok": true})
}

type localImportView struct {
	Name       string `json:"name"`
	State      string `json:"state"`
	RawBytes   int64  `json:"rawBytes"`
	TotalBytes int64  `json:"totalBytes"`
	ZipBytes   int64  `json:"zipBytes"`
	Percent    int    `json:"percent"`
}

func (s *Server) localImportStatus() *localImportView {
	s.sendImportMu.Lock()
	sess := s.sendImport
	s.sendImportMu.Unlock()
	if sess == nil {
		return nil
	}
	raw := sess.rawBytes.Load()
	pct := 0
	if sess.totalBytes > 0 {
		pct = int(raw * 100 / sess.totalBytes)
		if pct > 99 {
			pct = 99
		}
		if pct < 0 {
			pct = 0
		}
	}
	return &localImportView{Name: sess.originalName, State: "packing", RawBytes: raw, TotalBytes: sess.totalBytes, ZipBytes: sess.zipBytes.Load(), Percent: pct}
}

type localSendQueueItem struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	OriginalName    string `json:"originalName,omitempty"`
	Kind            string `json:"kind,omitempty"`
	State           string `json:"state"`
	Size            int64  `json:"size"`
	Sent            int64  `json:"sent"`
	ArchiveProgress int    `json:"archiveProgress,omitempty"`
	ArchiveBytes    int64  `json:"archiveBytes,omitempty"`
	ErrorCode       string `json:"errorCode,omitempty"`
	ErrorMessage    string `json:"errorMessage,omitempty"`
	SavedName       string `json:"savedName,omitempty"`
}

func localSendQueueItems(snap sendpc.Snapshot) []localSendQueueItem {
	out := make([]localSendQueueItem, 0, len(snap.Items))
	for _, it := range snap.Items {
		out = append(out, localSendQueueItem{ID: it.ID, Name: it.Name, OriginalName: it.OriginalName, Kind: it.Kind, State: it.State, Size: it.Size, Sent: it.Sent, ArchiveProgress: it.ArchiveProgress, ArchiveBytes: it.ArchiveBytes, ErrorCode: it.ErrorCode, ErrorMessage: it.ErrorMessage, SavedName: it.SavedName})
	}
	return out
}
