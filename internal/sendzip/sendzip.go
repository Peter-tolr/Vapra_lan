// Package sendzip streams PC folders into standard ZIP archives for the send queue.
package sendzip

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"vapralan/internal/oserr"
)

// Error is a user-visible archive failure code from folder packaging.
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

func fail(code, format string, args ...any) error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

var errTooLarge = errors.New("zip exceeds max bytes")

// ProgressFunc receives an uncompressed-byte percentage and the current
// temporary ZIP size. Percent can be 0 while the total is not yet meaningful.
type ProgressFunc func(percent int, zipBytes int64)

type quotaWriter struct {
	w       io.Writer
	max     int64
	written int64
}

func (q *quotaWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > q.max-q.written {
		return 0, errTooLarge
	}
	n, err := q.w.Write(p)
	q.written += int64(n)
	return n, err
}

type sourceError struct{ err error }

func (e *sourceError) Error() string { return e.err.Error() }
func (e *sourceError) Unwrap() error { return e.err }

type progressReader struct {
	ctx  context.Context
	r    io.Reader
	done *int64
	cb   func()
}

func (r *progressReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.r.Read(p)
	*r.done += int64(n)
	r.cb()
	if err != nil && !errors.Is(err, io.EOF) {
		return n, &sourceError{err: err}
	}
	return n, err
}

func validRootName(name string) bool {
	return name != "" && name != "." && name != ".." && utf8.ValidString(name) && !strings.ContainsAny(name, "/\\\x00\r\n")
}

// EntryName validates a relative path from filepath.WalkDir and makes its ZIP
// name. The result always uses forward slashes and stays below root.
func EntryName(root, rel string) (string, error) {
	if !validRootName(root) {
		return "", fail("INVALID_ARCHIVE_NAME", "压缩包内的文件夹名无效")
	}
	rel = filepath.ToSlash(rel)
	if rel == "." || rel == "" {
		return root + "/", nil
	}
	if strings.HasPrefix(rel, "/") || strings.ContainsRune(rel, '\x00') || strings.Contains(rel, "\\") || filepath.IsAbs(rel) {
		return "", fail("INVALID_ARCHIVE_PATH", "压缩条目路径无效：%s", rel)
	}
	if rel == ".." || strings.HasPrefix(rel, "../") || strings.Contains(rel, "/../") || strings.HasSuffix(rel, "/..") || strings.HasPrefix(rel, "./") || strings.Contains(rel, "/./") || strings.HasSuffix(rel, "/.") {
		return "", fail("INVALID_ARCHIVE_PATH", "压缩条目路径包含上级目录：%s", rel)
	}
	if !utf8.ValidString(rel) || strings.ContainsAny(rel, "\r\n") {
		return "", fail("INVALID_ARCHIVE_PATH", "压缩条目路径无效：%s", rel)
	}
	for _, part := range strings.Split(rel, "/") {
		if part == "" || part == "." || part == ".." {
			return "", fail("INVALID_ARCHIVE_PATH", "压缩条目路径包含空段或上级目录：%s", rel)
		}
	}
	return root + "/" + rel, nil
}

func archiveErr(err error, rel string) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if errors.Is(err, errTooLarge) {
		return fail("FILE_TOO_LARGE", "文件夹压缩包超过发送大小上限")
	}
	if oserr.IsDiskFull(err) {
		return fail("DISK_FULL", "打包文件夹时磁盘空间不足")
	}
	var se *sourceError
	if errors.As(err, &se) || errors.Is(err, os.ErrPermission) {
		return fail("ARCHIVE_READ_FAILED", "读取文件夹内容失败（权限不足、文件被占用或读取失败）：%s", rel)
	}
	var pe *Error
	if errors.As(err, &pe) {
		return pe
	}
	return fail("ARCHIVE_WRITE_FAILED", "写入临时压缩包失败：%s", rel)
}

func readFailure(err error, rel string) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errTooLarge) {
		return archiveErr(err, rel)
	}
	if oserr.IsDiskFull(err) {
		return archiveErr(err, rel)
	}
	var pe *Error
	if errors.As(err, &pe) {
		return pe
	}
	return fail("ARCHIVE_READ_FAILED", "读取文件夹内容失败（权限不足、文件被占用或读取失败）：%s", rel)
}

func scanEntry(path, root string, info os.FileInfo) error {
	if info.Mode()&os.ModeSymlink != 0 || isReparsePoint(path, info) {
		rel, _ := filepath.Rel(root, path)
		return fail("REPARSE_POINT_NOT_FOLLOWED", "默认不跟随符号链接、重解析点或目录联接：%s", filepath.ToSlash(rel))
	}
	return nil
}

func scanDirectory(ctx context.Context, root string) (int64, error) {
	var total int64
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if walkErr != nil {
			return readFailure(walkErr, filepath.ToSlash(rel))
		}
		info, err := d.Info()
		if err != nil {
			return readFailure(err, filepath.ToSlash(rel))
		}
		if err := scanEntry(path, root, info); err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		if !info.Mode().IsRegular() {
			return fail("UNSUPPORTED_FILE_TYPE", "文件夹包含不支持的条目类型：%s", filepath.ToSlash(rel))
		}
		if info.Size() < 0 || total > (1<<62)-info.Size() {
			return fail("ARCHIVE_READ_FAILED", "文件夹文件大小无效：%s", filepath.ToSlash(rel))
		}
		total += info.Size()
		return nil
	})
	if err != nil {
		return 0, readFailure(err, ".")
	}
	return total, nil
}

// Create streams a directory tree into a new temporary ZIP under stagingDir.
// It returns the temporary path only after the complete archive has closed
// successfully. On error it removes the partial file.
func Create(ctx context.Context, sourceDir, stagingDir, rootName string, maxBytes int64, progress ProgressFunc) (path string, size int64, err error) {
	if maxBytes <= 0 {
		return "", 0, fail("INVALID_MAX_BYTES", "发送大小上限无效")
	}
	if !validRootName(rootName) {
		return "", 0, fail("INVALID_ARCHIVE_NAME", "压缩包内的文件夹名无效")
	}
	st, err := os.Lstat(sourceDir)
	if err != nil {
		return "", 0, archiveErr(err, ".")
	}
	if err := scanEntry(sourceDir, sourceDir, st); err != nil {
		return "", 0, err
	}
	if !st.IsDir() {
		return "", 0, fail("NOT_A_DIRECTORY", "要打包的路径不是文件夹")
	}
	total, err := scanDirectory(ctx, sourceDir)
	if err != nil {
		return "", 0, err
	}
	f, err := os.CreateTemp(stagingDir, ".vapra-send-zip-*.tmp")
	if err != nil {
		return "", 0, archiveErr(err, ".")
	}
	dest := f.Name()
	ok := false
	defer func() {
		if !ok {
			_ = f.Close()
			_ = os.Remove(dest)
		}
	}()
	q := &quotaWriter{w: f, max: maxBytes}
	zw := zip.NewWriter(q)
	done := int64(0)
	last := time.Time{}
	report := func(force bool) {
		if progress == nil {
			return
		}
		if !force && time.Since(last) < 100*time.Millisecond {
			return
		}
		last = time.Now()
		pct := 0
		if total > 0 {
			pct = int(done * 100 / total)
			if pct > 100 {
				pct = 100
			}
		}
		progress(pct, q.written)
	}
	report(true)
	walkErr := filepath.WalkDir(sourceDir, func(p string, d os.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, _ := filepath.Rel(sourceDir, p)
		relSlash := filepath.ToSlash(rel)
		if walkErr != nil {
			return readFailure(walkErr, relSlash)
		}
		info, err := d.Info()
		if err != nil {
			return readFailure(err, relSlash)
		}
		if err := scanEntry(p, sourceDir, info); err != nil {
			return err
		}
		name, err := EntryName(rootName, rel)
		if err != nil {
			return err
		}
		if info.IsDir() {
			h := &zip.FileHeader{Name: strings.TrimSuffix(name, "/") + "/", Method: zip.Store, Modified: info.ModTime()}
			h.SetMode(info.Mode())
			if _, err := zw.CreateHeader(h); err != nil {
				return archiveErr(err, relSlash)
			}
			return nil
		}
		if !info.Mode().IsRegular() {
			return fail("UNSUPPORTED_FILE_TYPE", "文件夹包含不支持的条目类型：%s", relSlash)
		}
		h := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: info.ModTime()}
		h.SetMode(info.Mode())
		w, err := zw.CreateHeader(h)
		if err != nil {
			return archiveErr(err, relSlash)
		}
		in, err := os.Open(p)
		if err != nil {
			return readFailure(err, relSlash)
		}
		r := &progressReader{ctx: ctx, r: in, done: &done, cb: func() { report(false) }}
		n, copyErr := io.Copy(w, r)
		closeErr := in.Close()
		if copyErr != nil {
			return archiveErr(copyErr, relSlash)
		}
		if closeErr != nil {
			return readFailure(closeErr, relSlash)
		}
		if n != info.Size() {
			return fail("SOURCE_CHANGED", "文件在压缩过程中发生变化，未生成不完整 ZIP：%s", relSlash)
		}
		report(true)
		return nil
	})
	closeArchiveErr := zw.Close()
	if walkErr != nil {
		return "", 0, archiveErr(walkErr, ".")
	}
	if closeArchiveErr != nil {
		return "", 0, archiveErr(closeArchiveErr, ".")
	}
	if q.written > maxBytes {
		return "", 0, fail("FILE_TOO_LARGE", "文件夹压缩包超过发送大小上限")
	}
	if err := f.Sync(); err != nil {
		return "", 0, archiveErr(err, ".")
	}
	if err := f.Close(); err != nil {
		return "", 0, archiveErr(err, ".")
	}
	st2, err := os.Stat(dest)
	if err != nil {
		return "", 0, archiveErr(err, ".")
	}
	if st2.Size() > maxBytes {
		return "", 0, fail("FILE_TOO_LARGE", "文件夹压缩包超过发送大小上限")
	}
	ok = true
	if progress != nil {
		progress(100, st2.Size())
	}
	return dest, st2.Size(), nil
}
