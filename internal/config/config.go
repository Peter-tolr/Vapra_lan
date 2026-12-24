// Package config parses process-local command line options.
package config

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"vapralan/internal/remote"
	"vapralan/internal/upload"
)

const (
	DefaultPort         = 18080
	DefaultMaxFileBytes = int64(16 << 30)
)

type Config struct {
	Dir             string
	Port            int
	LANIP           string
	MaxFileBytes    int64
	NoOpen          bool
	AllowFirewall   bool
	Mode            string
	RemoteRelay     string
	RemoteCAFile    string
	UploadChunkSize int64
}

func DefaultDir(home string) string {
	return filepath.Join(home, "VapraLan")
}

func Parse(args []string, home string, errOut io.Writer) (Config, error) {
	if home == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return Config{}, fmt.Errorf("获取用户目录: %w", err)
		}
		home = h
	}
	fs := flag.NewFlagSet("vapralan", flag.ContinueOnError)
	fs.SetOutput(errOut)
	cfg := Config{}
	fs.StringVar(&cfg.Dir, "dir", DefaultDir(home), "上传目录")
	fs.IntVar(&cfg.Port, "port", DefaultPort, "监听端口；0 表示由系统选择（默认 18080）")
	fs.StringVar(&cfg.LANIP, "lan-ip", "", "要显示的 RFC1918 IPv4 地址")
	fs.Int64Var(&cfg.MaxFileBytes, "max-file-bytes", DefaultMaxFileBytes, "单文件字节上限")
	fs.Int64Var(&cfg.UploadChunkSize, "upload-chunk-size", upload.ChunkSize, "局域网上传分片字节数（1–16 MiB；远程固定 4 MiB）")
	fs.BoolVar(&cfg.NoOpen, "no-open", false, "不自动打开本地网页")
	fs.BoolVar(&cfg.AllowFirewall, "allow-firewall", false, "以管理员身份添加当前端口的 private/domain 入站规则")
	fs.StringVar(&cfg.Mode, "mode", "lan", "传输模式：lan（局域网直连）或 remote（远程加密中继）")
	fs.StringVar(&cfg.RemoteRelay, "remote-relay", "", "远程模式中继地址，必须是 https:// 主机（可带端口）")
	fs.StringVar(&cfg.RemoteCAFile, "remote-ca", "", "可选：远程中继私有 CA 证书 PEM 路径")
	fs.Usage = func() {
		fmt.Fprintln(errOut, "用法: vapralan [选项]")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}
	if fs.NArg() != 0 {
		return Config{}, errors.New("不接受位置参数")
	}
	if cfg.Port < 0 || cfg.Port > 65535 {
		return Config{}, errors.New("端口必须在 0 到 65535 之间")
	}
	if cfg.MaxFileBytes <= 0 {
		return Config{}, errors.New("max-file-bytes 必须大于 0")
	}
	if cfg.UploadChunkSize != upload.ChunkSize && (cfg.UploadChunkSize < 1<<20 || cfg.UploadChunkSize > upload.MaxLANChunkSize) {
		return Config{}, errors.New("upload-chunk-size 必须在 1 MiB 到 16 MiB 之间")
	}
	if cfg.Mode == "remote" && cfg.UploadChunkSize != upload.ChunkSize {
		return Config{}, errors.New("远程模式固定 4 MiB 分片，不能用 -upload-chunk-size 修改")
	}
	if strings.TrimSpace(cfg.Dir) == "" {
		return Config{}, errors.New("上传目录不能为空")
	}
	if strings.ContainsAny(cfg.Dir, "\r\n") {
		return Config{}, errors.New("上传目录不能包含换行符")
	}
	abs, err := filepath.Abs(cfg.Dir)
	if err != nil {
		return Config{}, fmt.Errorf("解析上传目录: %w", err)
	}
	cfg.Dir = abs
	cfg.Mode = strings.ToLower(strings.TrimSpace(cfg.Mode))
	if cfg.Mode == "" {
		cfg.Mode = "lan"
	}
	if cfg.Mode != "lan" && cfg.Mode != "remote" {
		return Config{}, errors.New("mode 只能是 lan 或 remote")
	}
	cfg.RemoteRelay = strings.TrimSpace(cfg.RemoteRelay)
	cfg.RemoteCAFile = strings.TrimSpace(cfg.RemoteCAFile)
	if cfg.RemoteRelay != "" {
		relay, err := remote.NormalizeRelay(cfg.RemoteRelay)
		if err != nil {
			return Config{}, fmt.Errorf("remote-relay: %w", err)
		}
		cfg.RemoteRelay = relay
	}
	if cfg.Mode == "remote" && cfg.RemoteRelay == "" {
		return Config{}, errors.New("远程模式需要 -remote-relay https://...；不会回退到明文")
	}
	if cfg.RemoteCAFile != "" {
		p, err := filepath.Abs(cfg.RemoteCAFile)
		if err != nil {
			return Config{}, fmt.Errorf("解析远程 CA 证书路径: %w", err)
		}
		cfg.RemoteCAFile = p
	}
	return cfg, nil
}
