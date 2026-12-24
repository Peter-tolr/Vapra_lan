package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"vapralan/internal/sendpc"
	"vapralan/internal/sendsim"
	"vapralan/internal/windiag"
)

type runningAll struct {
	cmd                                     *exec.Cmd
	stderr                                  *lockedBuffer
	waitCh                                  chan error
	stopOnce                                sync.Once
	uploadURL, localURL, uploadDir, pairURI string
	mode, roles, host                       string
	autoOpenPage                            string
	uploadPort, sendPort                    int
	uploadToken, sendToken                  string
	pair                                    sendpc.Pairing
}

func startAllExe(exe, workDir, uploadDir string, maxBytes int64, extra ...string) (*runningAll, error) {
	args := []string{"start", "-no-window", "-no-open", "-port", "0", "-send-port", "0", "-dir", uploadDir, "-max-file-bytes", strconv.FormatInt(maxBytes, 10), "-pc-name", "Vapra All Acceptance"}
	args = append(args, extra...)
	cmd := exec.Command(exe, args...)
	cmd.Dir = workDir
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start all executable: %w", err)
	}
	ra := &runningAll{cmd: cmd, stderr: &lockedBuffer{}, waitCh: make(chan error, 1)}
	go func() { ra.waitCh <- cmd.Wait() }()
	go func() {
		_, _ = io.Copy(ra.stderr, io.LimitReader(stderrPipe, 1<<20))
		_, _ = io.Copy(io.Discard, stderrPipe)
	}()
	type field struct{ k, v string }
	fields := make(chan field, 32)
	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 4096), 1<<20)
		for sc.Scan() {
			line := strings.TrimSuffix(sc.Text(), "\r")
			for _, k := range []string{"MODE=", "ROLES=", "AUTO_OPEN_PAGE=", "UPLOAD_URL=", "LOCAL_URL=", "UPLOAD_DIR=", "SEND_PAIR_URI=", "SEND_PORT=", "SEND_HOST="} {
				if strings.HasPrefix(line, k) {
					select {
					case fields <- field{strings.TrimSuffix(k, "="), strings.TrimPrefix(line, k)}:
					default:
					}
					break
				}
			}
		}
	}()
	seen := map[string]bool{}
	needed := 9
	timer := time.NewTimer(20 * time.Second)
	defer timer.Stop()
	for len(seen) < needed {
		select {
		case f := <-fields:
			if seen[f.k] {
				continue
			}
			seen[f.k] = true
			switch f.k {
			case "MODE":
				ra.mode = f.v
			case "ROLES":
				ra.roles = f.v
			case "AUTO_OPEN_PAGE":
				ra.autoOpenPage = f.v
			case "UPLOAD_URL":
				ra.uploadURL = f.v
			case "LOCAL_URL":
				ra.localURL = f.v
			case "UPLOAD_DIR":
				ra.uploadDir = f.v
			case "SEND_PAIR_URI":
				ra.pairURI = f.v
			case "SEND_PORT":
				ra.sendPort, _ = strconv.Atoi(f.v)
			case "SEND_HOST":
				ra.host = f.v
			}
		case e := <-ra.waitCh:
			return nil, fmt.Errorf("all mode exited before startup lines: %w; stderr=%s", e, ra.stderr.String())
		case <-timer.C:
			ra.stop()
			return nil, errors.New("timed out waiting for all startup lines")
		}
	}
	pair, err := sendpc.ParsePairURI(ra.pairURI)
	if err != nil {
		ra.stop()
		return nil, errors.New("all send pairing URI invalid")
	}
	ra.pair = pair
	ra.sendToken = pair.Token
	ra.sendPort = pair.Port
	ra.host = pair.Host
	u, err := url.Parse(ra.uploadURL)
	if err != nil {
		ra.stop()
		return nil, err
	}
	ra.uploadPort, _ = strconv.Atoi(u.Port())
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) != 2 || parts[0] != "u" || parts[1] == "" {
		ra.stop()
		return nil, errors.New("upload URL shape invalid")
	}
	ra.uploadToken = parts[1]
	return ra, nil
}
func (r *runningAll) stop() {
	r.stopOnce.Do(func() {
		if r.cmd.Process != nil {
			_ = r.cmd.Process.Kill()
		}
		select {
		case <-r.waitCh:
		case <-time.After(5 * time.Second):
		}
	})
}

func allUpload(base, name string, data []byte) (receipt, error) {
	c := newClient()
	ctx := context.Background()
	init, err := initUpload(ctx, c, base, name, int64(len(data)))
	if err != nil {
		return receipt{}, err
	}
	if err := putAllChunks(ctx, c, base, init, strings.NewReader(string(data))); err != nil {
		return receipt{}, err
	}
	return completeUpload(ctx, c, base, init.UploadID, sha256Bytes(data))
}

func checkAllStartup(a *acceptanceRun, exe, tempRoot string) {
	a.check("all_mode_startup_tokens_local_page", "start 一键模式：MODE=lan/ROLES=upload,send、双监听、独立 token、双二维码和状态/锁定", func() (string, string, error) {
		dir := filepath.Join(tempRoot, "all-startup-upload")
		work := filepath.Join(tempRoot, "all-startup-work")
		_ = os.MkdirAll(dir, 0700)
		_ = os.MkdirAll(work, 0700)
		ra, err := startAllExe(exe, work, dir, 1<<30)
		if err != nil {
			return "", "", err
		}
		defer ra.stop()
		a.secret = append(a.secret, ra.uploadToken, ra.sendToken)
		if ra.mode != "lan" || ra.roles != "upload,send" {
			return "", "", fmt.Errorf("mode/roles lines wrong: mode=%q roles=%q", ra.mode, ra.roles)
		}
		if ra.uploadToken == ra.sendToken {
			return "", "", errors.New("upload and send tokens are equal")
		}
		for _, tok := range []string{ra.uploadToken, ra.sendToken} {
			raw, e := base64.RawURLEncoding.DecodeString(tok)
			if e != nil || len(raw) != 32 {
				return "", "", errors.New("a token is not 256-bit")
			}
		}
		if ra.sendPort <= 0 || ra.uploadPort <= 0 || ra.sendPort == ra.uploadPort {
			return "", "", errors.New("integrated ports invalid")
		}
		for _, p := range []int{ra.uploadPort, ra.sendPort} {
			c, e := net.DialTimeout("tcp4", "127.0.0.1:"+strconv.Itoa(p), 2*time.Second)
			if e != nil {
				return "", "", fmt.Errorf("port %d is not listening", p)
			}
			_ = c.Close()
		}
		if _, e := sendsim.Dial("127.0.0.1:"+strconv.Itoa(ra.sendPort), ra.uploadToken, "cross token"); !simRemoteCode(e, "TOKEN_INVALID") {
			return "", "", errors.New("upload token was not rejected by send service")
		}
		origin := originOf(ra.uploadURL)
		bad, _, _, e := getBytes(context.Background(), newClient(), origin+"/u/"+url.PathEscape(ra.sendToken), 1<<20)
		if e != nil || !strings.Contains(string(bad), "TOKEN_INVALID") {
			return "", "", errors.New("send token was not rejected by HTTP upload")
		}
		page, status, _, e := getBytes(context.Background(), newClient(), ra.localURL, 4<<20)
		if e != nil || status != 200 {
			return "", "", fmt.Errorf("local page status %d", status)
		}
		labels := []string{"手机 → 电脑（浏览器扫码上传）", "电脑 → 手机（在 Vapra Receiver APP 里扫码）"}
		for _, l := range labels {
			if !strings.Contains(string(page), l) {
				return "", "", errors.New("local page missing a QR purpose label")
			}
		}
		svgs := regexp.MustCompile("(?s)<svg[^>]*>.*?</svg>").FindAll(page, -1)
		if len(svgs) != 2 {
			return "", "", fmt.Errorf("local page SVG count=%d want 2", len(svgs))
		}
		decoded := map[string]bool{}
		for _, svg := range svgs {
			v, e := decodeInlineSVGQr(svg)
			if e != nil {
				return "", "", e
			}
			decoded[v] = true
		}
		if !decoded[ra.uploadURL] || !decoded[ra.pairURI] {
			return "", "", errors.New("local page QR payloads do not equal both startup URLs")
		}
		if !strings.Contains(string(page), "send-service-state") || !strings.Contains(string(page), "upload-service-state") {
			return "", "", errors.New("local page lacks service state markers")
		}
		localToken, _ := extractToken(ra.localURL)
		localOrigin := originOf(ra.localURL)
		stBody, _, _, e := getBytes(context.Background(), newClient(), localOrigin+"/local/"+url.PathEscape(localToken)+"/api/status", 1<<20)
		if e != nil {
			return "", "", errors.New("status endpoint failed")
		}
		if strings.Contains(string(stBody), ra.uploadToken) || strings.Contains(string(stBody), ra.sendToken) {
			return "", "", errors.New("status endpoint leaked a token")
		}
		var st struct {
			Integrated  bool   `json:"integrated"`
			Roles       string `json:"roles"`
			Mode        string `json:"mode"`
			UploadReady bool   `json:"uploadReady"`
			SendReady   bool   `json:"sendReady"`
			UploadDir   string `json:"uploadDir"`
		}
		if json.Unmarshal(stBody, &st) != nil || !st.Integrated || st.Roles != "upload,send" || st.Mode != "lan" || !st.UploadReady || !st.SendReady || filepath.Clean(st.UploadDir) != filepath.Clean(dir) {
			return "", "", errors.New("status contents wrong")
		}
		modeBody, _ := json.Marshal(map[string]string{"mode": "remote", "relayUrl": "https://127.0.0.1:1"})
		e = callJSON(context.Background(), newClient(), "POST", localOrigin+"/local/"+url.PathEscape(ra.uploadToken)+"/api/mode", modeBody, nil)
		if ae := expectAPIError(e, 409, "MODE_LOCKED"); ae != nil {
			return "", "", fmt.Errorf("all mode did not return MODE_LOCKED: %v", ae)
		}
		ra.stop()
		if strings.Contains(ra.stderr.String(), ra.uploadToken) || strings.Contains(ra.stderr.String(), ra.sendToken) {
			return "", "", errors.New("stderr leaked a token")
		}
		return "MODE=lan, ROLES=upload,send; both TCP listeners reachable; 256-bit tokens differ and cross-auth fails; local page has two labelled gozxing-decoded QR equal to both startup URLs; token-free status ready; remote switch rejected MODE_LOCKED; stderr has no token", "", nil
	})

	a.check("all_mode_concurrent_upload_send_memory", "同一次 start 实例并发完成 1 GiB 上传与 1 GiB 发送，PC 与模拟手机峰值均 <128 MiB", func() (string, string, error) {
		dir := filepath.Join(tempRoot, "all-concurrent-upload")
		work := filepath.Join(tempRoot, "all-concurrent-work")
		simDir := filepath.Join(tempRoot, "all-concurrent-phone")
		for _, d := range []string{dir, work, simDir} {
			_ = os.MkdirAll(d, 0700)
		}
		src := filepath.Join(tempRoot, "all-concurrent-source.bin")
		sum, e := makeLargeFile(src, 1<<30, 20261224)
		if e != nil {
			return "", "", e
		}
		defer os.Remove(src)
		ra, e := startAllExe(exe, work, dir, 1<<40, "-send-file", src)
		if e != nil {
			return "", "", e
		}
		defer ra.stop()
		a.secret = append(a.secret, ra.uploadToken, ra.sendToken)
		client, e := sendsim.Dial("127.0.0.1:"+strconv.Itoa(ra.sendPort), ra.sendToken, "Vapra all concurrent simulated phone")
		if e != nil {
			return "", "", e
		}
		defer client.Close()
		rec := &acceptanceSendReceiver{client: client, dir: simDir}
		type upRes struct {
			rc         receipt
			err        error
			start, end time.Time
		}
		upCh := make(chan upRes, 1)
		go func() {
			start := time.Now()
			f, er := os.Open(src)
			if er != nil {
				upCh <- upRes{err: er, start: start, end: time.Now()}
				return
			}
			defer f.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
			defer cancel()
			c := newClient()
			init, er := initUpload(ctx, c, ra.uploadURL, "all-concurrent-upload.bin", 1<<30)
			if er == nil {
				er = putAllChunks(ctx, c, ra.uploadURL, init, f)
			}
			var rc receipt
			if er == nil {
				rc, er = completeUpload(ctx, c, ra.uploadURL, init.UploadID, sum)
			}
			upCh <- upRes{rc: rc, err: er, start: start, end: time.Now()}
		}()
		sendStart := time.Now()
		if e := rec.collect(client, 20*time.Minute, func() bool { return len(rec.receipts) == 1 }); e != nil {
			return "", "", e
		}
		sendEnd := time.Now()
		up := <-upCh
		if up.err != nil {
			return "", "", up.err
		}
		if up.rc.SHA256 != sum || up.rc.Size != 1<<30 {
			return "", "", errors.New("concurrent upload receipt mismatch")
		}
		if len(rec.receipts) != 1 || rec.receipts[0].sha256 != sum || rec.receipts[0].size != 1<<30 {
			return "", "", errors.New("concurrent send receipt mismatch")
		}
		if got, e := sha256File(rec.receipts[0].path); e != nil || got != sum {
			return "", "", errors.New("concurrent send disk sha mismatch")
		}
		if got, e := sha256File(up.rc.Path); e != nil || got != sum {
			return "", "", errors.New("concurrent upload disk sha mismatch")
		}
		if !(up.start.Before(sendEnd) && sendStart.Before(up.end)) {
			return "", "", errors.New("upload and send did not overlap")
		}
		localToken, _ := extractToken(ra.localURL)
		body, _, _, e := getBytes(context.Background(), newClient(), originOf(ra.localURL)+"/local/"+url.PathEscape(localToken)+"/api/status", 1<<20)
		if e != nil {
			return "", "", e
		}
		var st struct {
			Connected bool   `json:"connected"`
			Device    string `json:"device"`
		}
		_ = json.Unmarshal(body, &st)
		if !st.Connected || st.Device == "" {
			return "", "", errors.New("status did not report connected phone")
		}
		pcPeak, e := peakWorkingSetBytes(ra.cmd.Process.Pid)
		if e != nil {
			return "", "", e
		}
		simPeak, e := peakWorkingSetBytes(os.Getpid())
		if e != nil {
			return "", "", e
		}
		const limit = uint64(128 << 20)
		if pcPeak > limit || simPeak > limit {
			return "", "", fmt.Errorf("concurrent peak memory PC=%d MiB sim=%d MiB limit=128 MiB", pcPeak>>20, simPeak>>20)
		}
		client.Close()
		ra.stop()
		if strings.Contains(ra.stderr.String(), ra.uploadToken) || strings.Contains(ra.stderr.String(), ra.sendToken) {
			return "", "", errors.New("stderr leaked a token")
		}
		return fmt.Sprintf("concurrent 1 GiB upload=%d ms and send=%d ms overlapped; both source/receipt/disk SHA-256 matched; status showed connected phone; PC peak=%d MiB, simulated phone process peak=%d MiB (<128 MiB each); stderr token-free", up.end.Sub(up.start).Milliseconds(), sendEnd.Sub(sendStart).Milliseconds(), pcPeak>>20, simPeak>>20), "", nil
	})
}

func freeTCP4() (int, error) {
	l, e := net.Listen("tcp4", "0.0.0.0:0")
	if e != nil {
		return 0, e
	}
	p := l.Addr().(*net.TCPAddr).Port
	l.Close()
	return p, nil
}
func portClosed(p int) bool {
	c, e := net.DialTimeout("tcp4", "127.0.0.1:"+strconv.Itoa(p), 300*time.Millisecond)
	if e != nil {
		return true
	}
	_ = c.Close()
	return false
}
func runStartFailure(exe, work, dir string, port, sendPort int) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "start", "-no-window", "-no-open", "-dir", dir, "-port", strconv.Itoa(port), "-send-port", strconv.Itoa(sendPort))
	cmd.Dir = work
	out, e := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return "", errors.New("start failure case timed out instead of exiting")
	}
	if e == nil {
		return "", errors.New("start unexpectedly succeeded in a port conflict case")
	}
	return string(out), nil
}

func checkAllPortConflicts(a *acceptanceRun, exe, tempRoot string) {
	a.check("all_mode_port_conflict_atomic", "占用上传或发送端口时 start 明确失败、提示对应端口和参数，且不保留另一半监听", func() (string, string, error) {
		work := filepath.Join(tempRoot, "all-conflict-work")
		_ = os.MkdirAll(work, 0700)
		for _, which := range []string{"upload", "send"} {
			occupied, e := net.Listen("tcp4", "0.0.0.0:0")
			if e != nil {
				return "", "", e
			}
			op := occupied.Addr().(*net.TCPAddr).Port
			other, e := freeTCP4()
			if e != nil {
				occupied.Close()
				return "", "", e
			}
			upPort, sendPort := other, op
			flag := "-send-port"
			if which == "upload" {
				upPort = op
				sendPort = other
				flag = "-port"
			}
			out, e := runStartFailure(exe, work, filepath.Join(tempRoot, "all-conflict-"+which), upPort, sendPort)
			occupied.Close()
			if e != nil {
				return "", "", e
			}
			if !strings.Contains(out, strconv.Itoa(op)) || !strings.Contains(out, flag) {
				return "", "", fmt.Errorf("%s conflict message missing port or %s", which, flag)
			}
			if !portClosed(other) {
				return "", "", fmt.Errorf("%s conflict left other port %d listening", which, other)
			}
		}
		p, e := freeTCP4()
		if e != nil {
			return "", "", e
		}
		out, e := runStartFailure(exe, work, filepath.Join(tempRoot, "all-conflict-same"), p, p)
		if e != nil {
			return "", "", e
		}
		if !strings.Contains(out, "-port") || !strings.Contains(out, "-send-port") {
			return "", "", errors.New("same-port error does not name both flags")
		}
		return "preoccupied upload and send ports each made start exit non-zero with the occupied port and correct -port/-send-port advice; the other port was closed; equal ports rejected with both flags", "", nil
	})
	a.check("all_mode_firewall_not_elevated", "start -allow-firewall：非管理员返回带原因的 SKIP", func() (string, string, error) {
		if !processElevated() {
			return "", "SKIP: 当前进程未以管理员身份运行；没有实际写入或伪造防火墙规则。请管理员用临时端口运行并人工确认两条 private/domain 规则。", nil
		}
		up, e := freeTCP4()
		if e != nil {
			return "", "", e
		}
		send, e := freeTCP4()
		if e != nil {
			return "", "", e
		}
		names := []string{windiag.AllowRuleName(up), windiag.SendAllowRuleName(send)}
		for _, name := range names {
			r := windiag.ProbeNamed(up, name)
			if r.Known() && len(r.MatchingRules) > 0 {
				return "", "", errors.New("test port already has a same-name rule")
			}
		}
		work := filepath.Join(tempRoot, "all-firewall-work")
		_ = os.MkdirAll(work, 0700)
		ra, e := startAllExe(exe, work, filepath.Join(tempRoot, "all-firewall-upload"), 1<<30, "-port", strconv.Itoa(up), "-send-port", strconv.Itoa(send), "-allow-firewall")
		if e != nil {
			return "", "", e
		}
		defer ra.stop()
		a.secret = append(a.secret, ra.uploadToken, ra.sendToken)
		defer windiag.RemoveRulesAddedThisRun(names)
		for _, r := range []struct {
			p int
			n string
		}{{up, windiag.AllowRuleName(up)}, {send, windiag.SendAllowRuleName(send)}} {
			rep := windiag.ProbeNamed(r.p, r.n)
			found := false
			for _, x := range rep.MatchingRules {
				if windiag.RuleIsPrivateDomainAllow(x) {
					found = true
				}
			}
			if !found {
				return "", "", fmt.Errorf("missing rule %s", r.n)
			}
		}
		ra.stop()
		return "elevated: both distinct private/domain rules were present; removed only the two test rules created for ephemeral ports", "", nil
	})
}
