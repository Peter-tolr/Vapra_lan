package upload

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// OpenDirectory validates a PC-selected absolute directory and opens it for a
// runtime switch. Unlike startup, it never cleans the whole app scratch folder:
// another upload session (possibly from this same process) may still use it.
func OpenDirectory(rootPath string) (*Disk, error) {
	if rootPath == "" || strings.ContainsAny(rootPath, "\x00\r\n") {
		return nil, errors.New("保存目录不能为空，也不能包含控制字符")
	}
	if !filepath.IsAbs(rootPath) {
		return nil, errors.New("保存目录必须是绝对路径")
	}
	clean := filepath.Clean(rootPath)
	if st, err := os.Stat(clean); err == nil {
		if !st.IsDir() {
			return nil, fmt.Errorf("保存目录不是文件夹: %s", clean)
		}
	} else if errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(clean, 0700); err != nil {
			return nil, fmt.Errorf("保存目录不存在且无法创建: %w", err)
		}
	} else {
		return nil, fmt.Errorf("无法检查保存目录: %w", err)
	}
	d, err := OpenDisk(clean)
	if err != nil {
		return nil, err
	}
	if err := d.ProbeWritable(); err != nil {
		_ = d.root.Close() // handle only: never wipe scratch which another session may own
		return nil, err
	}
	return d, nil
}

// ProbeWritable creates, syncs and removes a tiny root-scoped file under this
// root's own scratch directory. Staged chunks, the merged file and the final
// name are all under this same root (volume), so no cross-volume publish is
// required.
func (d *Disk) ProbeWritable() error {
	if err := d.root.MkdirAll(tempRoot, 0700); err != nil {
		return fmt.Errorf("无法创建目录内的上传暂存: %w", err)
	}
	id, err := randomUploadID()
	if err != nil {
		return fmt.Errorf("生成写入探测名: %w", err)
	}
	probe := tempRoot + "/.write-probe-" + id
	f, err := d.root.OpenFile(probe, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("保存目录不可写: %w", err)
	}
	_, writeErr := f.Write([]byte{0})
	syncErr := f.Sync()
	closeErr := f.Close()
	removeErr := d.root.Remove(probe)
	if writeErr != nil {
		return fmt.Errorf("保存目录不可写: %w", writeErr)
	}
	if syncErr != nil {
		return fmt.Errorf("保存目录写入未完成: %w", syncErr)
	}
	if closeErr != nil {
		return fmt.Errorf("无法关闭保存目录写入探测: %w", closeErr)
	}
	if removeErr != nil {
		return fmt.Errorf("无法清理保存目录写入探测: %w", removeErr)
	}
	return nil
}
