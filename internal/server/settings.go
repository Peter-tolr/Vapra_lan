package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"vapralan/internal/apperr"
	"vapralan/internal/qr"
	"vapralan/internal/remote"
)

// Mode reports the active transport mode for the listener and status surfaces.
func (s *Server) Mode() string { return s.currentMode() }

func (s *Server) currentMode() string {
	s.stateMu.RLock()
	defer s.stateMu.RUnlock()
	if s.mode == "" {
		return ModeLAN
	}
	return s.mode
}

// ActiveUploadURL is the user-facing URL for the currently selected mode.
func (s *Server) ActiveUploadURL() string {
	s.stateMu.RLock()
	defer s.stateMu.RUnlock()
	if s.mode == ModeRemote {
		return s.remoteURL
	}
	return s.uploadURL
}

// RemoteURL returns the encrypted relay URL after remote mode has been established.
func (s *Server) RemoteURL() string {
	s.stateMu.RLock()
	defer s.stateMu.RUnlock()
	return s.remoteURL
}

func (s *Server) logSetting(format string, args ...any) {
	if s.accessLog == nil {
		return
	}
	s.accessMu.Lock()
	defer s.accessMu.Unlock()
	_, _ = fmt.Fprintf(s.accessLog, "settings "+format+"\n", args...)
}

// SetSaveDirectory validates and opens a new PC-selected absolute directory,
// then switches only future uploads to it. On any failure the previous root
// and all in-flight session roots stay intact.
func (s *Server) SetSaveDirectory(path string) error {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	if strings.TrimSpace(path) == "" || strings.ContainsAny(path, "\x00\r\n") {
		return apperr.New(400, "INVALID_DIRECTORY", "保存目录不能为空，也不能包含控制字符")
	}
	if !filepath.IsAbs(path) {
		return apperr.New(400, "INVALID_DIRECTORY", "保存目录必须是绝对路径")
	}
	clean := filepath.Clean(path)
	storage, err := s.openDirectory(clean)
	if err != nil {
		return apperr.WithDetails(400, "DIRECTORY_UNAVAILABLE", "保存目录不可用："+err.Error(), map[string]any{"path": clean})
	}
	if storage == nil {
		return apperr.New(500, "DIRECTORY_UNAVAILABLE", "保存目录校验没有返回可用的根目录")
	}
	if err := s.manager.SwitchStorage(storage); err != nil {
		if a, ok := storage.(interface{ Abandon() error }); ok {
			_ = a.Abandon()
		}
		return apperr.New(500, "DIRECTORY_SWITCH_FAILED", "切换保存目录失败")
	}
	root := storage.RootPath()
	if root == "" {
		root = clean
	}
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	s.logSetting("event=directory_changed save_dir=%s", root)
	return nil
}

// SetTransportMode performs a real connection check before enabling remote
// mode. It never allows a plaintext fallback. Reloading the local page shows
// the live encrypted-agent state.
func (s *Server) SetTransportMode(mode, relay, caFile string) error {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode != ModeLAN && mode != ModeRemote {
		return apperr.New(400, "INVALID_MODE", "传输模式只能是 lan（局域网直连）或 remote（远程加密中继）")
	}
	if s.lockLAN && mode != ModeLAN {
		return apperr.New(409, "MODE_LOCKED", "一键整合模式仅使用局域网直连；请退出后按文档用独立入口启动远程模式")
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	relay = strings.TrimSpace(relay)
	caFile = strings.TrimSpace(caFile)
	if mode == ModeLAN {
		s.stateMu.Lock()
		old := s.remoteAgent
		s.remoteAgent = nil
		s.mode = ModeLAN
		s.stateMu.Unlock()
		if old != nil {
			old.Stop()
		}
		s.logSetting("event=mode_changed mode=lan")
		return nil
	}
	s.stateMu.RLock()
	oldMode, oldTarget, oldAgent := s.mode, s.remoteTarget, s.remoteAgent
	s.stateMu.RUnlock()
	target, err := remote.NewTarget(relay, s.token, caFile)
	if err != nil {
		return apperr.New(400, "REMOTE_CONFIG_INVALID", err.Error())
	}
	if oldAgent != nil {
		if oldMode == ModeRemote && oldTarget != nil && oldTarget.RelayURL == target.RelayURL && oldTarget.CAFile == target.CAFile {
			return nil
		}
		return apperr.New(409, "REMOTE_CONFIG_LOCKED", "请先切换回局域网模式，再修改远程中继地址或 CA 证书")
	}
	remoteURL := target.RemoteURL(s.maxFileBytes)
	code, err := qr.Generate(remoteURL)
	if err != nil {
		return apperr.New(500, "REMOTE_QR_FAILED", "生成远程上传二维码失败")
	}
	agent, err := remote.StartAgent(context.Background(), target, s.manager, s.accessLog)
	if err != nil {
		return apperr.New(502, "REMOTE_UNAVAILABLE", "无法连接远程中继，未切换模式，也不会回退到明文："+err.Error())
	}
	s.stateMu.Lock()
	s.mode = ModeRemote
	s.remoteTarget = target
	s.remoteAgent = agent
	s.remoteURL = remoteURL
	s.remoteQR = &code
	s.remoteRelay = target.RelayURL
	s.remoteCAFile = caFile
	s.stateMu.Unlock()
	s.logSetting("event=mode_changed mode=remote relay=%q", target.RelayURL)
	return nil
}

// Close stops the remote agent when the process is shutting down. It is safe
// when remote mode was never enabled.
func (s *Server) Close() {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	s.stateMu.Lock()
	agent := s.remoteAgent
	s.remoteAgent = nil
	s.stateMu.Unlock()
	if agent != nil {
		agent.Stop()
	}
	s.closePendingLocalImport()
}

func sameLocalOrigin(r *http.Request, origin string) bool {
	u, err := url.Parse(origin)
	return err == nil && u.Scheme == "http" && u.Host == r.Host
}

// allowLocalMutation blocks cross-site JSON writes even though the token is
// also required. Non-browser test clients may omit Origin/Sec-Fetch-Site.
func (s *Server) allowLocalMutation(r *http.Request) bool {
	if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" && !sameLocalOrigin(r, origin) {
		return false
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		return false
	}
	return true
}

func (s *Server) handleSetDirectory(w http.ResponseWriter, r *http.Request) {
	if !s.allowLocalMutation(r) {
		writeAPIError(w, apperr.New(403, "LOCAL_WRITE_FORBIDDEN", "只接受本机同源本地页的 JSON 设置请求"))
		return
	}
	var req struct {
		SaveDir *string `json:"saveDir"`
	}
	if ae := decodeJSONRequest(r, &req); ae != nil {
		writeAPIError(w, ae)
		return
	}
	if req.SaveDir == nil {
		writeAPIError(w, apperr.New(400, "INVALID_DIRECTORY", "缺少保存目录"))
		return
	}
	if err := s.SetSaveDirectory(*req.SaveDir); err != nil {
		writeSettingsError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"saveDir": s.manager.ActiveStorage().RootPath()})
}

func (s *Server) handleSetMode(w http.ResponseWriter, r *http.Request) {
	if !s.allowLocalMutation(r) {
		writeAPIError(w, apperr.New(403, "LOCAL_WRITE_FORBIDDEN", "只接受本机同源本地页的 JSON 设置请求"))
		return
	}
	var req struct {
		Mode     string  `json:"mode"`
		RelayURL *string `json:"relayUrl"`
		CAFile   *string `json:"caFile"`
	}
	if ae := decodeJSONRequest(r, &req); ae != nil {
		writeAPIError(w, ae)
		return
	}
	s.stateMu.RLock()
	relay, caFile := s.remoteRelay, s.remoteCAFile
	s.stateMu.RUnlock()
	if req.RelayURL != nil {
		relay = *req.RelayURL
	}
	if req.CAFile != nil {
		caFile = *req.CAFile
	}
	if err := s.SetTransportMode(req.Mode, relay, caFile); err != nil {
		writeSettingsError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"mode": s.currentMode()})
}

func writeSettingsError(w http.ResponseWriter, err error) {
	var ae *apperr.Error
	if errors.As(err, &ae) {
		writeAPIError(w, ae)
		return
	}
	writeAPIError(w, apperr.New(500, "INTERNAL_ERROR", "内部错误"))
}

func quickDirectoryList() []QuickDir {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	items := []struct{ label, name string }{
		{"用户目录", ""}, {"下载", "Downloads"}, {"桌面", "Desktop"},
		{"文档", "Documents"}, {"图片", "Pictures"}, {"视频", "Videos"},
		{"Vapra Lan 默认目录", "VapraLan"},
	}
	out := make([]QuickDir, 0, len(items))
	seen := make(map[string]bool)
	for _, it := range items {
		p := filepath.Clean(filepath.Join(home, it.name))
		if seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, QuickDir{Label: it.label, Path: p})
	}
	return out
}
