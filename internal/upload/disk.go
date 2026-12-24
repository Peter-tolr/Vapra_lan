package upload

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"unicode/utf16"
)

const (
	chunkWriteBuffer = 1 << 20
	mergeWriteBuffer = 1 << 20
)

const tempRoot = ".vapralan-tmp"

type Disk struct {
	root           *os.Root
	rootPath       string
	linkOverride   func(oldname, newname string) error
	renameOverride func(oldname, newname string) error
}

func OpenDisk(rootPath string) (*Disk, error) {
	if err := os.MkdirAll(rootPath, 0700); err != nil {
		return nil, fmt.Errorf("创建上传目录: %w", err)
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return nil, fmt.Errorf("打开上传目录: %w", err)
	}
	return &Disk{root: root, rootPath: rootPath}, nil
}

func (d *Disk) RootPath() string { return d.rootPath }

func validID(id string) bool {
	if len(id) != 32 {
		return false
	}
	for i := 0; i < len(id); i++ {
		if !((id[i] >= '0' && id[i] <= '9') || (id[i] >= 'a' && id[i] <= 'f')) {
			return false
		}
	}
	return true
}

func sessionDir(id string) string { return tempRoot + "/" + id }
func partPath(id string, index int) string {
	return sessionDir(id) + "/" + strconv.Itoa(index) + ".part"
}
func chunkPath(id string, index int) string {
	return sessionDir(id) + "/" + strconv.Itoa(index) + ".chunk"
}
func mergedPath(id string) string { return sessionDir(id) + "/merged.part" }

func (d *Disk) Cleanup() error {
	if err := d.root.RemoveAll(tempRoot); err != nil {
		return fmt.Errorf("清理应用暂存: %w", err)
	}
	if err := d.root.MkdirAll(tempRoot, 0700); err != nil {
		return fmt.Errorf("创建应用暂存: %w", err)
	}
	return nil
}

func (d *Disk) Close() error {
	_ = d.root.RemoveAll(tempRoot)
	return d.root.Close()
}

// Abandon closes the root handle without deleting its scratch directory. It is
// used when a candidate directory fails validation; that directory may still own
// scratch files of an in-progress upload.
func (d *Disk) Abandon() error { return d.root.Close() }

func (d *Disk) Prepare(id string) error {
	if !validID(id) {
		return errors.New("invalid upload id")
	}
	if err := d.root.Mkdir(sessionDir(id), 0700); err != nil {
		return err
	}
	return nil
}

// PutChunk always opens its scratch file with O_TRUNC. No append path exists.
func (d *Disk) PutChunk(id string, index int, expected int64, r io.Reader) (retErr error) {
	if !validID(id) || index < 0 || expected <= 0 {
		return errors.New("invalid chunk arguments")
	}
	part := partPath(id, index)
	f, err := d.root.OpenFile(part, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	keepPart := false
	defer func() {
		if !keepPart {
			_ = d.root.Remove(part)
		}
	}()
	// Buffer large sequential writes instead of forcing many small syscalls.
	// Durability is established once on the verified merged file below.
	bw := bufio.NewWriterSize(f, chunkWriteBuffer)
	n, copyErr := io.Copy(bw, io.LimitReader(r, expected+1))
	if copyErr != nil {
		_ = f.Close()
		if errors.Is(copyErr, io.ErrUnexpectedEOF) || errors.Is(copyErr, io.EOF) {
			return fmt.Errorf("%w reading body after %d bytes: %v", ErrChunkSize, n, copyErr)
		}
		return copyErr
	}
	if n != expected {
		_ = f.Close()
		return fmt.Errorf("%w: got %d want %d", ErrChunkSize, n, expected)
	}
	if err := bw.Flush(); err != nil {
		_ = f.Close()
		return fmt.Errorf("刷新分片: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("关闭分片: %w", err)
	}
	if err := d.root.Rename(part, chunkPath(id, index)); err != nil {
		return fmt.Errorf("提交分片: %w", err)
	}
	keepPart = true // rename consumed it
	return nil
}

func (d *Disk) ChunkReady(id string, index int, expected int64) (bool, error) {
	if !validID(id) || index < 0 || expected <= 0 {
		return false, nil
	}
	st, err := d.root.Stat(chunkPath(id, index))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return st.Mode().IsRegular() && st.Size() == expected, nil
}

// Merge reads chunks in ascending order with a small fixed buffer and hashes the same bytes.
func (d *Disk) Merge(id string, sizes []int64) (digest string, retErr error) {
	if !validID(id) {
		return "", errors.New("invalid upload id")
	}
	out, err := d.root.OpenFile(mergedPath(id), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return "", err
	}
	closed := false
	defer func() {
		if !closed {
			_ = out.Close()
		}
		if retErr != nil {
			_ = d.root.Remove(mergedPath(id))
		}
	}()
	h := sha256.New()
	mw := io.MultiWriter(out, h)
	buf := make([]byte, mergeWriteBuffer)
	for i, want := range sizes {
		cf, err := d.root.Open(chunkPath(id, i))
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return "", fmt.Errorf("分片 %d 缺失: %w", i, err)
			}
			return "", err
		}
		st, err := cf.Stat()
		if err != nil {
			_ = cf.Close()
			return "", err
		}
		if !st.Mode().IsRegular() || st.Size() != want {
			_ = cf.Close()
			return "", fmt.Errorf("%w: chunk %d size %d want %d", ErrChunkSize, i, st.Size(), want)
		}
		n, err := io.CopyBuffer(mw, cf, buf)
		closeErr := cf.Close()
		if err != nil {
			return "", fmt.Errorf("合并分片 %d: %w", i, err)
		}
		if closeErr != nil {
			return "", closeErr
		}
		if n != want {
			return "", fmt.Errorf("%w: chunk %d copied %d want %d", ErrChunkSize, i, n, want)
		}
	}
	if err := out.Sync(); err != nil {
		return "", fmt.Errorf("同步合并文件: %w", err)
	}
	if err := out.Close(); err != nil {
		return "", fmt.Errorf("关闭合并文件: %w", err)
	}
	closed = true
	return hex.EncodeToString(h.Sum(nil)), nil
}

func splitName(name string) (stem, ext string) {
	i := strings.LastIndexByte(name, '.')
	if i <= 0 {
		return name, ""
	}
	return name[:i], name[i:]
}

func candidateName(name string, n int) string {
	if n == 0 {
		return name
	}
	stem, ext := splitName(name)
	return stem + "(" + strconv.Itoa(n) + ")" + ext
}

func (d *Disk) linkMerged(id, name string) error {
	if d.linkOverride != nil {
		return d.linkOverride(mergedPath(id), name)
	}
	return d.root.Link(mergedPath(id), name)
}

func (d *Disk) rename(oldname, newname string) error {
	if d.renameOverride != nil {
		return d.renameOverride(oldname, newname)
	}
	return d.root.Rename(oldname, newname)
}

// Publish never overwrites. It first tries Root.Link; on non-existence link errors it falls
// back to an O_EXCL placeholder at the destination followed by Root.Rename of that placeholder.
func (d *Disk) Publish(id, name string) (string, error) {
	if !validID(id) || name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") {
		return "", errors.New("invalid publish name")
	}
	useLink := true
	for n := 0; ; n++ {
		candidate := candidateName(name, n)
		if len(utf16.Encode([]rune(candidate))) > 255 {
			return "", errors.New("文件名过长，无法生成重名序号")
		}
		if useLink {
			err := d.linkMerged(id, candidate)
			if err == nil {
				_ = d.root.Remove(mergedPath(id))
				return candidate, nil
			}
			if isExist(err) {
				continue
			}
			useLink = false
		}
		f, err := d.root.OpenFile(candidate, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			if isExist(err) {
				continue
			}
			return "", fmt.Errorf("创建发布占位: %w", err)
		}
		if err := f.Close(); err != nil {
			_ = d.root.Remove(candidate)
			return "", fmt.Errorf("关闭发布占位: %w", err)
		}
		if err := d.rename(mergedPath(id), candidate); err != nil {
			_ = d.root.Remove(candidate)
			return "", fmt.Errorf("替换发布占位: %w", err)
		}
		return candidate, nil
	}
}

func (d *Disk) DiscardMerged(id string) error {
	if !validID(id) {
		return errors.New("invalid upload id")
	}
	err := d.root.Remove(mergedPath(id))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func (d *Disk) RemoveUpload(id string) error {
	if !validID(id) {
		return errors.New("invalid upload id")
	}
	return d.root.RemoveAll(sessionDir(id))
}
