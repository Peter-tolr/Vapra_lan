package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"vapralan/internal/upload"
)

func putAcceptanceChunk(ctx context.Context, client *http.Client, base, id string, index int, data []byte) error {
	req, err := http.NewRequestWithContext(ctx, "PUT", fmt.Sprintf("%s/api/uploads/%s/chunks/%d", base, id, index), bytes.NewReader(data))
	if err != nil {
		return errors.New("build chunk request failed")
	}
	req.ContentLength = int64(len(data))
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("chunk transport error")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("chunk status %d", resp.StatusCode)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}

func serverLANUploadURL(srv *runningServer, lanOrigin string) (string, error) {
	localU, err := url.Parse(srv.localURL)
	if err != nil {
		return "", errors.New("invalid local URL")
	}
	lanU, err := url.Parse(lanOrigin)
	if err != nil || lanU.Hostname() == "" {
		return "", errors.New("no RFC1918 address available for LAN-mode check")
	}
	return "http://" + net.JoinHostPort(lanU.Hostname(), localU.Port()) + "/u/" + srv.token, nil
}

func runDirectoryAndRemoteAcceptance(a *acceptanceRun, srv *runningServer, client *http.Client, exe, tempRoot, lanOrigin string, maxBytes int64) {
	a.check("save_directory_switch_inflight", "本地页切换保存目录：新上传落新根，旧进行中上传不丢", func() (string, string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		localAPI := originOf(srv.localURL) + "/local/" + srv.token + "/api/"
		inFlight := make([]byte, int(upload.ChunkSize)+17)
		for i := range inFlight {
			inFlight[i] = byte((i*29 + 13) % 251)
		}
		init, err := initUpload(ctx, client, a.base, "directory-inflight.bin", int64(len(inFlight)))
		if err != nil {
			return "", "", err
		}
		if err := putAcceptanceChunk(ctx, client, a.base, init.UploadID, 0, inFlight[:upload.ChunkSize]); err != nil {
			return "", "", err
		}

		blocker := filepath.Join(tempRoot, "directory-blocker.txt")
		if err := os.WriteFile(blocker, []byte("not a directory"), 0600); err != nil {
			return "", "", err
		}
		err = callJSON(ctx, client, "POST", localAPI+"directory", mustJSON(map[string]any{"saveDir": filepath.Join(blocker, "child")}), nil)
		if err := expectAPIError(err, 400, "DIRECTORY_UNAVAILABLE"); err != nil {
			return "", "", err
		}

		pathTarget := filepath.Join(tempRoot, "path-field-must-not-exist.txt")
		err = callJSON(ctx, client, "POST", a.base+"/api/uploads", mustJSON(map[string]any{"name": "bad.txt", "size": 1, "path": pathTarget}), nil)
		if err := expectAPIError(err, 400, "CLIENT_PATH_FORBIDDEN"); err != nil {
			return "", "", err
		}
		if _, err := os.Stat(pathTarget); !errors.Is(err, os.ErrNotExist) {
			return "", "", errors.New("client-supplied path field created a file")
		}

		newRoot := filepath.Join(tempRoot, "switched-save-root")
		if err := callJSON(ctx, client, "POST", localAPI+"directory", mustJSON(map[string]any{"saveDir": newRoot}), nil); err != nil {
			return "", "", fmt.Errorf("switch directory via local API: %w", err)
		}
		body, status, _, err := getBytes(ctx, client, srv.localURL, 4<<20)
		if err != nil || status != 200 || !strings.Contains(string(body), newRoot) {
			return "", "", errors.New("local page does not display the switched absolute directory")
		}
		if !strings.Contains(srv.stderr.String(), "event=directory_changed save_dir="+newRoot) {
			return "", "", errors.New("directory switch log lacks the absolute path")
		}

		if err := putAcceptanceChunk(ctx, client, a.base, init.UploadID, 1, inFlight[upload.ChunkSize:]); err != nil {
			return "", "", err
		}
		sum := sha256.Sum256(inFlight)
		oldReceipt, err := completeUpload(ctx, client, a.base, init.UploadID, hex.EncodeToString(sum[:]))
		if err != nil {
			return "", "", fmt.Errorf("complete in-flight upload after switch: %w", err)
		}
		if oldReceipt.Path != filepath.Join(srv.uploadDir, "directory-inflight.bin") {
			return "", "", errors.New("in-flight upload did not stay in its original root")
		}
		got, err := os.ReadFile(oldReceipt.Path)
		if err != nil || !bytes.Equal(got, inFlight) {
			return "", "", errors.New("in-flight upload bytes lost across directory switch")
		}

		newData := []byte("a new upload after the PC-only directory switch")
		newReceipt, err := uploadBytes(ctx, client, a.base, "after-directory-switch.txt", newData)
		if err != nil {
			return "", "", fmt.Errorf("new upload after switch: %w", err)
		}
		if newReceipt.Path != filepath.Join(newRoot, "after-directory-switch.txt") {
			return "", "", errors.New("new upload did not land in the switched absolute directory")
		}
		got, err = os.ReadFile(newReceipt.Path)
		if err != nil || !bytes.Equal(got, newData) {
			return "", "", errors.New("new-root upload bytes mismatch")
		}
		return "invalid/uncreatable target and client path field refused; local page and log showed the new absolute root; in-flight upload completed under the original root and a new upload landed under the switched root", "", nil
	})

	a.check("remote_relay_tls_mode_switch", "真实 TLS 中继与远程模式：密文入口就绪、LAN 入口关闭、切回 LAN 恢复", func() (string, string, error) {
		if lanOrigin == "" {
			return "", "SKIP: 没有 RFC1918 地址可验证 LAN 入口关闭", nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		relayWork := filepath.Join(tempRoot, "acceptance-relay-cwd")
		certDir := filepath.Join(tempRoot, "acceptance-relay-cert")
		if err := os.MkdirAll(relayWork, 0700); err != nil {
			return "", "", err
		}
		relay, err := startRelay(exe, relayWork, certDir)
		if err != nil {
			return "", "", err
		}
		defer relay.stop()
		if relay.url == "" || relay.caFile == "" || len(relay.certSHA) != 64 {
			return "", "", errors.New("relay TLS startup metadata incomplete")
		}

		plainReq, _ := http.NewRequestWithContext(ctx, "GET", strings.Replace(relay.url, "https://", "http://", 1)+"/healthz", nil)
		resp, err := client.Do(plainReq)
		if err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<10))
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return "", "", errors.New("plain HTTP was accepted by the TLS-only relay")
			}
		}

		remoteDir := filepath.Join(tempRoot, "remote-mode-uploads")
		remoteWork := filepath.Join(tempRoot, "remote-mode-cwd")
		if err := os.MkdirAll(remoteWork, 0700); err != nil {
			return "", "", err
		}
		rsrv, err := startServerWithArgs(exe, remoteWork, remoteDir, maxBytes, nil, "-mode", "remote", "-remote-relay", relay.url, "-remote-ca", relay.caFile)
		if err != nil {
			return "", "", fmt.Errorf("remote-mode real exe startup: %w", err)
		}
		defer rsrv.stop()
		a.secret = append(a.secret, rsrv.token)

		remoteU, err := url.Parse(rsrv.uploadURL)
		if err != nil || !strings.HasPrefix(rsrv.uploadURL, relay.url+"/remote/") || remoteU.Fragment != "token="+rsrv.token || strings.Contains(remoteU.RawQuery, rsrv.token) {
			return "", "", errors.New("remote URL shape wrong: expected https relay path and token only in fragment")
		}
		body, status, _, err := getBytes(ctx, client, rsrv.localURL, 8<<20)
		if err != nil || status != 200 || !strings.Contains(string(body), `data-mode="remote"`) {
			return "", "", errors.New("local page does not show remote mode")
		}
		decoded, err := decodeInlineSVGQr(body)
		if err != nil || decoded != rsrv.uploadURL {
			return "", "", errors.New("remote local-page QR does not decode to the remote encrypted URL")
		}

		lanURL, err := serverLANUploadURL(rsrv, lanOrigin)
		if err != nil {
			return "", "", err
		}
		lanReq, _ := http.NewRequestWithContext(ctx, "GET", lanURL, nil)
		lanResp, lanErr := client.Do(lanReq)
		if lanErr == nil {
			_ = lanResp.Body.Close()
			return "", "", errors.New("LAN HTTP still received a response while remote mode was active")
		}

		lanAPI := originOf(rsrv.localURL) + "/local/" + rsrv.token + "/api/mode"
		if err := callJSON(ctx, client, "POST", lanAPI, mustJSON(map[string]any{"mode": "lan"}), nil); err != nil {
			return "", "", fmt.Errorf("switch remote process back to LAN: %w", err)
		}
		_, status, _, err = getBytes(ctx, client, lanURL, 4<<20)
		if err != nil || status != 200 {
			return "", "", errors.New("LAN upload entry did not return after switching back from remote mode")
		}
		entries, err := os.ReadDir(relayWork)
		if err != nil || len(entries) != 0 {
			return "", "", errors.New("relay working directory received files")
		}
		if strings.Contains(relay.stderr.String(), rsrv.token) {
			return "", "", errors.New("relay log leaked token")
		}
		if !strings.Contains(relay.stderr.String(), "relay agent_connected") {
			return "", "", errors.New("relay metadata log lacks agent connection event")
		}
		return "real relay subcommand used TLS; plain HTTP rejected; remote server advertised https URL with token only in fragment; local page QR decoded to it; LAN TCP was closed in remote mode and restored after local API switch to LAN; relay cwd stayed empty and log had no token", "", nil
	})

	a.check("remote_unreachable_fails_closed", "远程中继不可达时启动明确失败，不降级明文", func() (string, string, error) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return "", "", err
		}
		closedAddr := ln.Addr().String()
		_ = ln.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		work := filepath.Join(tempRoot, "remote-unreachable-cwd")
		_ = os.MkdirAll(work, 0700)
		cmd := exec.CommandContext(ctx, exe, "-mode", "remote", "-remote-relay", "https://"+closedAddr, "-dir", filepath.Join(tempRoot, "remote-unreachable-uploads"), "-port", "0", "-no-open")
		cmd.Dir = work
		out, runErr := cmd.CombinedOutput()
		if runErr == nil {
			return "", "", errors.New("remote mode with an unreachable relay unexpectedly kept running")
		}
		if !strings.Contains(string(out), "REMOTE_UNAVAILABLE") {
			return "", "", errors.New("unreachable remote relay did not produce the explicit REMOTE_UNAVAILABLE startup error")
		}
		return "closed relay address made the real exe exit with the explicit REMOTE_UNAVAILABLE startup error; no silent plaintext fallback", "", nil
	})
}
