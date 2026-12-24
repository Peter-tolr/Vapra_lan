package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"vapralan/internal/filename"
	"vapralan/internal/netguard"
	"vapralan/internal/sendpc"
	"vapralan/internal/sendproto"
	"vapralan/internal/sendsim"
)

type runningSend struct {
	cmd      *exec.Cmd
	stderr   *lockedBuffer
	uri      string
	host     string
	port     int
	token    string
	waitCh   chan error
	stopOnce sync.Once
}

func startSendExe(exe, workDir string, files []string, maxBytes int64) (*runningSend, error) {
	args := []string{"send", "-no-window", "-send-port", "0", "-max-file-bytes", strconv.FormatInt(maxBytes, 10), "-pc-name", "Vapra Send Acceptance"}
	for _, f := range files {
		args = append(args, "-send-file", f)
	}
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
		return nil, fmt.Errorf("start send exe: %w", err)
	}
	rs := &runningSend{cmd: cmd, stderr: &lockedBuffer{}, waitCh: make(chan error, 1)}
	go func() { rs.waitCh <- cmd.Wait() }()
	go func() {
		_, _ = io.Copy(rs.stderr, io.LimitReader(stderrPipe, 1<<20))
		_, _ = io.Copy(io.Discard, stderrPipe)
	}()
	type field struct{ key, value string }
	fields := make(chan field, 8)
	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 4096), 1<<20)
		for sc.Scan() {
			line := strings.TrimSuffix(sc.Text(), "\r")
			for _, key := range []string{"SEND_PAIR_URI=", "SEND_HOST=", "SEND_PORT="} {
				if strings.HasPrefix(line, key) {
					select {
					case fields <- field{strings.TrimSuffix(key, "="), strings.TrimPrefix(line, key)}:
					default:
					}
				}
			}
		}
	}()
	seen := map[string]bool{}
	timer := time.NewTimer(20 * time.Second)
	defer timer.Stop()
	for len(seen) < 3 {
		select {
		case f := <-fields:
			seen[f.key] = true
			switch f.key {
			case "SEND_PAIR_URI":
				rs.uri = f.value
			case "SEND_HOST":
				rs.host = f.value
			case "SEND_PORT":
				rs.port, _ = strconv.Atoi(f.value)
			}
		case err := <-rs.waitCh:
			return nil, fmt.Errorf("send exe exited before startup lines: %w; stderr=%s", err, rs.stderr.String())
		case <-timer.C:
			rs.stop()
			return nil, errors.New("timed out waiting for send startup lines")
		}
	}
	pair, err := sendpc.ParsePairURI(rs.uri)
	if err != nil || pair.Host != rs.host || pair.Port != rs.port {
		rs.stop()
		return nil, errors.New("send pairing URI machine lines do not match")
	}
	rs.token = pair.Token
	return rs, nil
}

func (r *runningSend) stop() {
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

type acceptanceSimFile struct {
	id, name, temp string
	size, received int64
	next           int
	f              *os.File
	h              hash.Hash
}

type acceptanceSimReceipt struct {
	id, name, path, sha256 string
	size                   int64
}

type acceptanceSendReceiver struct {
	client   *sendsim.Client
	dir      string
	cur      *acceptanceSimFile
	receipts []acceptanceSimReceipt
}

func (r *acceptanceSendReceiver) abort() {
	if r.cur != nil {
		_ = r.cur.f.Close()
		_ = os.Remove(r.cur.temp)
		r.cur = nil
	}
}

func sendUniqueName(dir, name string) (string, error) {
	if _, err := os.Lstat(filepath.Join(dir, name)); errors.Is(err, os.ErrNotExist) {
		return name, nil
	}
	i := strings.LastIndexByte(name, '.')
	for n := 1; n < 1000; n++ {
		cand := name
		if i > 0 {
			cand = name[:i] + fmt.Sprintf("(%d)", n) + name[i:]
		} else {
			cand = name + fmt.Sprintf("(%d)", n)
		}
		if _, err := os.Lstat(filepath.Join(dir, cand)); errors.Is(err, os.ErrNotExist) {
			return cand, nil
		}
	}
	return "", errors.New("could not allocate acceptance sim name")
}

func (r *acceptanceSendReceiver) handle(ev sendsim.Event) error {
	switch ev.Type {
	case "file_begin":
		if r.cur != nil {
			return errors.New("sim: overlapping file_begin")
		}
		name, ae := filename.Sanitize(ev.Begin.Name)
		if ae != nil || name != ev.Begin.Name || ev.Begin.Size < 0 {
			return errors.New("sim: invalid file name/size")
		}
		f, err := os.CreateTemp(r.dir, ".vapra-sim-part-*")
		if err != nil {
			return err
		}
		r.cur = &acceptanceSimFile{id: ev.Begin.ID, name: name, temp: f.Name(), size: ev.Begin.Size, f: f, h: sha256.New()}
	case "chunk":
		if r.cur == nil || ev.Chunk.ID != r.cur.id {
			return errors.New("sim: chunk for unexpected file")
		}
		want := int64(sendproto.ChunkSize)
		if rem := r.cur.size - r.cur.received; rem < want {
			want = rem
		}
		if ev.Chunk.Index != r.cur.next || int64(len(ev.Data)) != want {
			return errors.New("sim: chunk geometry mismatch")
		}
		if _, err := r.cur.f.Write(ev.Data); err != nil {
			return err
		}
		_, _ = r.cur.h.Write(ev.Data)
		r.cur.received += int64(len(ev.Data))
		r.cur.next++
	case "file_end":
		if r.cur == nil || ev.End.ID != r.cur.id {
			return errors.New("sim: file_end for unexpected file")
		}
		actual := hex.EncodeToString(r.cur.h.Sum(nil))
		if r.cur.received != r.cur.size || !strings.EqualFold(actual, ev.End.SHA256) {
			r.abort()
			return errors.New("sim: checksum/size mismatch for received file")
		}
		_ = r.cur.f.Close()
		name, err := sendUniqueName(r.dir, r.cur.name)
		if err != nil {
			return err
		}
		dest := filepath.Join(r.dir, name)
		if err := os.Rename(r.cur.temp, dest); err != nil {
			return err
		}
		r.receipts = append(r.receipts, acceptanceSimReceipt{id: r.cur.id, name: name, path: dest, sha256: actual, size: r.cur.size})
		id, size := r.cur.id, r.cur.size
		r.cur = nil
		if err := r.client.Ack(sendproto.FileAck{Type: "file_ack", ID: id, SavedName: name, SavedPath: dest, Size: size, SHA256: actual}); err != nil {
			return err
		}
	case "error":
		return fmt.Errorf("send server error %s: %s", ev.Error.Code, ev.Error.Message)
	case "cancel":
		return errors.New("unexpected cancel in acceptance send receiver")
	case "cancel_ack":
	default:
		return fmt.Errorf("unexpected sim event %q", ev.Type)
	}
	return nil
}

func (r *acceptanceSendReceiver) collect(client *sendsim.Client, timeout time.Duration, stop func() bool) error {
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for !stop() {
		rem := time.Until(deadline)
		if rem <= 0 {
			return errors.New("sim receiver timeout")
		}
		select {
		case ev, ok := <-client.Events():
			if !ok {
				return errors.New("sim phone disconnected: " + fmt.Sprint(client.ReadError()))
			}
			if err := r.handle(ev); err != nil {
				r.abort()
				return err
			}
		case <-ticker.C:
		case <-time.After(rem):
			return errors.New("sim receiver timed out")
		}
	}
	return nil
}

func runSendAcceptance(a *acceptanceRun, exe, tempRoot string) {
	a.check("send_real_phone_sim_queue", "真实 exe 发送模式：二维码配对、token/空 token 拒绝、单手机、多文件重名与零字节", func() (string, string, error) {
		work := filepath.Join(tempRoot, "send-basic-work")
		_ = os.MkdirAll(work, 0700)
		srcA := filepath.Join(tempRoot, "send-basic-a")
		srcB := filepath.Join(tempRoot, "send-basic-b")
		simDir := filepath.Join(tempRoot, "send-basic-phone")
		for _, d := range []string{srcA, srcB, simDir} {
			_ = os.MkdirAll(d, 0700)
		}
		chunkData := make([]byte, int(sendproto.ChunkSize)+137)
		for i := range chunkData {
			chunkData[i] = byte((i*17 + 3) % 251)
		}
		one := filepath.Join(srcA, "send-chunk-报告.bin")
		_ = os.WriteFile(one, chunkData, 0600)
		dup1 := filepath.Join(srcA, "send-duplicate.bin")
		_ = os.WriteFile(dup1, []byte("send duplicate first"), 0600)
		dup2 := filepath.Join(srcB, "send-duplicate.bin")
		_ = os.WriteFile(dup2, []byte("send duplicate second"), 0600)
		empty := filepath.Join(srcA, "send-empty.dat")
		_ = os.WriteFile(empty, nil, 0600)
		srb, err := startSendExe(exe, work, []string{one, dup1, dup2, empty}, 1<<30)
		if err != nil {
			return "", "", err
		}
		defer srb.stop()
		a.secret = append(a.secret, srb.token)
		if decoded, perr := base64.RawURLEncoding.DecodeString(srb.token); perr != nil || len(decoded) != 32 {
			return "", "", errors.New("send pairing token is not 256-bit")
		}
		pair, err := sendpc.ParsePairURI(srb.uri)
		hostAddr, aerr := netip.ParseAddr(pair.Host)
		if err != nil || aerr != nil || netguard.Classify(hostAddr) != "rfc1918" || pair.Token != srb.token || pair.Port != srb.port || pair.PCName == "" {
			return "", "", errors.New("send pairing URI fields invalid")
		}
		if !strings.Contains(srb.uri, "vapralan://pair?v=1&host=") {
			return "", "", errors.New("pair URI does not use the fixed v1 shape")
		}
		addr := "127.0.0.1:" + strconv.Itoa(srb.port)
		if _, derr := sendsim.Dial(addr, "", "wrong-empty"); !simRemoteCode(derr, "TOKEN_INVALID") {
			return "", "", fmt.Errorf("empty token was not rejected: %v", derr)
		}
		if _, derr := sendsim.Dial(addr, "not-the-token", "wrong"); !simRemoteCode(derr, "TOKEN_INVALID") {
			return "", "", fmt.Errorf("wrong token was not rejected: %v", derr)
		}
		client, err := sendsim.Dial(addr, srb.token, "Go simulated Android")
		if err != nil {
			return "", "", err
		}
		defer client.Close()
		if _, berr := sendsim.Dial(addr, srb.token, "second phone"); !simRemoteCode(berr, "PHONE_BUSY") {
			return "", "", fmt.Errorf("second phone was not rejected as busy: %v", berr)
		}
		r := &acceptanceSendReceiver{client: client, dir: simDir}
		if err := r.collect(client, 90*time.Second, func() bool { return len(r.receipts) == 4 }); err != nil {
			return "", "", err
		}
		wantNames := []string{"send-chunk-报告.bin", "send-duplicate.bin", "send-duplicate(1).bin", "send-empty.dat"}
		for i, w := range wantNames {
			if r.receipts[i].name != w {
				return "", "", fmt.Errorf("send receipt %d name=%q want %q", i, r.receipts[i].name, w)
			}
		}
		if got, err := os.ReadFile(r.receipts[0].path); err != nil || !bytes.Equal(got, chunkData) {
			return "", "", errors.New("send multi-chunk bytes differ")
		}
		if got, _ := os.ReadFile(r.receipts[1].path); string(got) != "send duplicate first" {
			return "", "", errors.New("duplicate first bytes differ")
		}
		if got, _ := os.ReadFile(r.receipts[2].path); string(got) != "send duplicate second" {
			return "", "", errors.New("duplicate second bytes differ")
		}
		if st, err := os.Stat(r.receipts[3].path); err != nil || st.Size() != 0 {
			return "", "", errors.New("send zero-byte file invalid")
		}
		if strings.Contains(srb.stderr.String(), srb.token) || strings.Contains(srb.stderr.String(), "not-the-token") {
			return "", "", errors.New("send stderr leaked a token")
		}
		return "real exe send -no-window emitted 256-bit pairing URI; empty/wrong token TOKEN_INVALID, second phone PHONE_BUSY; simulated phone received 4 files (multi-chunk, same-name duplicate, zero-byte) with byte equality; no token in stderr", "", nil
	})

	a.check("send_1gib_memory_phone_sim", "真实 exe 发送 1 GiB：模拟手机流式 SHA-256 一致，PC 与模拟端峰值工作集 <128 MiB", func() (string, string, error) {
		size := int64(1 << 30)
		work := filepath.Join(tempRoot, "send-large-work")
		_ = os.MkdirAll(work, 0700)
		large := filepath.Join(tempRoot, "send-source-1gib.bin")
		sum, err := makeLargeFile(large, size, 20261223)
		if err != nil {
			return "", "", err
		}
		simDir := filepath.Join(tempRoot, "send-large-phone")
		_ = os.MkdirAll(simDir, 0700)
		srb, err := startSendExe(exe, work, []string{large}, 1<<40)
		if err != nil {
			return "", "", err
		}
		defer srb.stop()
		a.secret = append(a.secret, srb.token)
		client, err := sendsim.Dial("127.0.0.1:"+strconv.Itoa(srb.port), srb.token, "Go simulated Android 1GiB")
		if err != nil {
			return "", "", err
		}
		defer client.Close()
		r := &acceptanceSendReceiver{client: client, dir: simDir}
		start := time.Now()
		if err := r.collect(client, 15*time.Minute, func() bool { return len(r.receipts) == 1 }); err != nil {
			return "", "", err
		}
		elapsed := time.Since(start)
		if len(r.receipts) != 1 || r.receipts[0].size != size || r.receipts[0].sha256 != sum {
			return "", "", errors.New("send 1GiB receipt/sha mismatch")
		}
		got, err := sha256File(r.receipts[0].path)
		if err != nil || got != sum {
			return "", "", errors.New("send 1GiB disk sha mismatch")
		}
		pcPeak, err := peakWorkingSetBytes(srb.cmd.Process.Pid)
		if err != nil {
			return "", "", err
		}
		phonePeak, err := peakWorkingSetBytes(os.Getpid())
		if err != nil {
			return "", "", err
		}
		const limit = uint64(128 << 20)
		if pcPeak > limit || phonePeak > limit {
			return "", "", fmt.Errorf("send peak working set PC=%d MiB sim=%d MiB limit=128 MiB", pcPeak>>20, phonePeak>>20)
		}
		_ = os.Remove(large)
		_ = os.Remove(r.receipts[0].path)
		return fmt.Sprintf("real exe 1 GiB=1073741824 bytes sent in %d ms; source/receipt/disk SHA-256 all %s; PC peak working set=%d MiB, simulated phone process peak=%d MiB (limit 128 MiB)", elapsed.Milliseconds(), sum, pcPeak>>20, phonePeak>>20), "", nil
	})
}

func simRemoteCode(err error, code string) bool {
	var re *sendsim.RemoteError
	return errors.As(err, &re) && re.Code == code
}
