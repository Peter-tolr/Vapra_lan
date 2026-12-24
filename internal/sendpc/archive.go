package sendpc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"vapralan/internal/filename"
	"vapralan/internal/sendzip"
)

type packAttempt struct {
	item   *Item
	cancel context.CancelFunc
}

// prepareStagingDir owns a dedicated send-only temporary directory. Stale
// entries from a previous process are removed at startup; nothing from the
// upload save root is touched.
func prepareStagingDir(requested string) (string, error) {
	if strings.TrimSpace(requested) == "" {
		base, err := os.UserCacheDir()
		if err != nil || base == "" {
			base = os.TempDir()
		}
		requested = filepath.Join(base, "VapraLan", "send-staging")
	}
	abs, err := filepath.Abs(requested)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(abs, 0700); err != nil {
		return "", err
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		return "", err
	}
	for _, entry := range entries {
		if err := os.RemoveAll(filepath.Join(abs, entry.Name())); err != nil {
			return "", fmt.Errorf("清理发送暂存 %s: %w", entry.Name(), err)
		}
	}
	return abs, nil
}

// StagingDir is the app-owned directory for temporary send files and ZIPs.
func (s *Server) StagingDir() string { return s.stagingDir }

func (it *Item) sendPath() string {
	if it.archivePath != "" {
		return it.archivePath
	}
	return it.SourcePath
}

func numberedArchiveName(name string, n int) string {
	if n == 0 {
		return name
	}
	stem, ext := name, ""
	if i := strings.LastIndexByte(name, '.'); i > 0 {
		stem, ext = name[:i], name[i:]
	}
	return stem + "(" + strconv.Itoa(n) + ")" + ext
}

func (s *Server) nameTakenLocked(name string) bool {
	for _, it := range s.items {
		if strings.EqualFold(it.Name, name) || (it.SavedName != "" && strings.EqualFold(it.SavedName, name)) {
			return true
		}
	}
	return false
}

// archiveZipNameLocked chooses folder.zip, folder(1).zip, ... without
// colliding with the current queue or a receipt reported by the phone.
func (s *Server) archiveZipNameLocked(folderBase string) (string, error) {
	base, ae := filename.Sanitize(folderBase + ".zip")
	if ae != nil {
		return "", errors.New("文件夹名无法生成安全 ZIP 文件名")
	}
	for n := 0; n < 10000; n++ {
		candidate := numberedArchiveName(base, n)
		if !s.nameTakenLocked(candidate) {
			return candidate, nil
		}
	}
	return "", errors.New("同名 ZIP 过多，无法生成重名序号")
}

func (s *Server) nextFolderToPackLocked() *Item {
	for _, it := range s.items {
		if it.Kind == "folder" && it.archivePath == "" && it.State == "queued" {
			return it
		}
	}
	return nil
}

func packErrorCode(err error) (string, string) {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return "CANCELED", "已取消打包"
	}
	var pe *sendzip.Error
	if errors.As(err, &pe) {
		return pe.Code, pe.Message
	}
	return "ARCHIVE_FAILED", "打包文件夹失败"
}

// packingLoop serializes directory traversal/ZIP creation. Sending remains on
// one worker too, and nextRunnableLocked preserves queue order while an
// earlier folder is still being packed.
func (s *Server) packingLoop() {
	defer s.wg.Done()
	for {
		s.mu.Lock()
		for !s.closed && s.nextFolderToPackLocked() == nil {
			s.cond.Wait()
		}
		if s.closed {
			s.mu.Unlock()
			return
		}
		it := s.nextFolderToPackLocked()
		ctx, cancel := context.WithCancel(s.ctx)
		att := &packAttempt{item: it, cancel: cancel}
		s.packing = att
		it.State = "packing"
		it.ErrorCode = ""
		it.ErrorMessage = ""
		it.ArchiveProgress = 0
		it.ArchiveBytes = 0
		it.Size = 0
		s.changed()
		s.mu.Unlock()

		path, size, err := sendzip.Create(ctx, it.SourcePath, s.stagingDir, it.OriginalName, s.maxFileBytes, func(pct int, zipBytes int64) {
			s.mu.Lock()
			if s.packing == att && (it.State == "packing" || it.State == "canceling") {
				it.ArchiveProgress = pct
				it.ArchiveBytes = zipBytes
				s.changed()
			}
			s.mu.Unlock()
		})
		cancel()

		s.mu.Lock()
		if s.packing == att {
			s.packing = nil
		}
		switch {
		case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
			it.State = "canceled"
			it.ErrorCode = "CANCELED"
			it.ErrorMessage = "已取消打包"
			it.ArchiveProgress = 0
			it.ArchiveBytes = 0
		case err != nil:
			code, message := packErrorCode(err)
			it.State = "failed"
			it.ErrorCode = code
			it.ErrorMessage = message
			it.ArchiveProgress = 0
			it.ArchiveBytes = 0
		default:
			it.archivePath = path
			it.Size = size
			it.ArchiveBytes = size
			it.ArchiveProgress = 100
			it.State = "queued"
			it.ErrorCode = ""
			it.ErrorMessage = ""
		}
		s.changed()
		s.cond.Broadcast()
		s.mu.Unlock()
	}
}

// detachTemporaryLocked removes ownership of a per-item temporary file from
// the queue state and returns the path to delete outside the server lock.
func detachTemporaryLocked(it *Item) string {
	path := it.archivePath
	it.archivePath = ""
	if it.temporarySource {
		if path == "" {
			path = it.SourcePath
		}
		it.SourcePath = ""
	}
	return path
}

func (s *Server) cleanupTemporaryLocked(it *Item) string {
	path := detachTemporaryLocked(it)
	if path != "" {
		_ = os.Remove(path)
	}
	return path
}

// EnqueueStagedFile accepts an app-owned temporary regular file from the
// loopback management page. The file is already in the send staging directory.
func (s *Server) EnqueueStagedFile(path, name string) (string, error) {
	clean, ae := filename.Sanitize(name)
	if ae != nil || clean != name {
		return "", errors.New("文件名无效或包含路径/控制字符")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	st, err := os.Stat(abs)
	if err != nil || !st.Mode().IsRegular() {
		return "", errors.New("临时发送文件不可用")
	}
	if st.Size() > s.maxFileBytes {
		return "", errors.New("文件超过发送大小上限")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", errors.New("发送服务已关闭")
	}
	id, err := newItemID()
	if err != nil {
		return "", err
	}
	it := &Item{ID: id, SourcePath: abs, Name: clean, Size: st.Size(), State: "queued", temporarySource: true}
	s.items = append(s.items, it)
	s.changed()
	s.cond.Broadcast()
	return id, nil
}

// EnqueueStagedArchive accepts a ZIP produced by the local management page
// from browser-provided folder contents. It has no recoverable source folder,
// so after its temp archive is cleaned a retry reports ARCHIVE_GONE.
func (s *Server) EnqueueStagedArchive(path, originalName string) (id string, zipName string, err error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", "", err
	}
	st, err := os.Stat(abs)
	if err != nil || !st.Mode().IsRegular() {
		return "", "", errors.New("临时压缩包不可用")
	}
	if st.Size() > s.maxFileBytes {
		return "", "", errors.New("文件夹压缩包超过发送大小上限")
	}
	cleanOriginal := sanitizeDisplayName(originalName)
	if cleanOriginal == "" {
		return "", "", errors.New("文件夹名无效")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", "", errors.New("发送服务已关闭")
	}
	zipName, err = s.archiveZipNameLocked(originalName)
	if err != nil {
		return "", "", err
	}
	id, err = newItemID()
	if err != nil {
		return "", "", err
	}
	it := &Item{ID: id, SourcePath: abs, Name: zipName, OriginalName: cleanOriginal, Kind: "archive", Size: st.Size(), ArchiveBytes: st.Size(), ArchiveProgress: 100, State: "queued", archivePath: abs, temporarySource: true}
	s.items = append(s.items, it)
	s.changed()
	s.cond.Broadcast()
	return id, zipName, nil
}
