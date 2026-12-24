package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type runningServer struct {
	cmd       *exec.Cmd
	stdout    io.ReadCloser
	stderr    *lockedBuffer
	uploadURL string
	localURL  string
	uploadDir string
	token     string
	waitCh    chan error
	stopOnce  sync.Once
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.b.Len() < 512<<10 {
		_, _ = b.b.Write(p)
	}
	return len(p), nil
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func envWith(extra []string) []string {
	env := os.Environ()
	for _, e := range extra {
		key := e
		if i := strings.IndexByte(e, '='); i >= 0 {
			key = e[:i]
		}
		out := env[:0]
		for _, old := range env {
			if !strings.HasPrefix(old, key+"=") {
				out = append(out, old)
			}
		}
		env = append(out, e)
	}
	return env
}

func extractToken(localURL string) (string, error) {
	u, err := url.Parse(localURL)
	if err != nil {
		return "", errors.New("invalid local URL")
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) != 2 || parts[0] != "local" || parts[1] == "" {
		return "", errors.New("local URL shape invalid")
	}
	return parts[1], nil
}

func startServer(exe, workDir, uploadDir string, maxBytes int64, extraEnv []string) (*runningServer, error) {
	return startServerWithArgs(exe, workDir, uploadDir, maxBytes, extraEnv)
}

// startServerWithArgs adds extra production flags after the normal LAN test
// arguments. Remote-mode acceptance uses this without changing the LAN setup.
func startServerWithArgs(exe, workDir, uploadDir string, maxBytes int64, extraEnv []string, extraArgs ...string) (*runningServer, error) {
	args := []string{
		"-dir", uploadDir, "-port", "0", "-no-open",
		"-max-file-bytes", strconv.FormatInt(maxBytes, 10),
	}
	args = append(args, extraArgs...)
	cmd := exec.Command(exe, args...)
	cmd.Dir = workDir
	cmd.Env = envWith(extraEnv)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start executable: %w", err)
	}
	rs := &runningServer{cmd: cmd, stdout: stdout, stderr: &lockedBuffer{}, waitCh: make(chan error, 1)}
	go func() { rs.waitCh <- cmd.Wait() }()
	go func() {
		limited := io.LimitReader(stderrPipe, 1<<20)
		_, _ = io.Copy(rs.stderr, limited)
		_, _ = io.Copy(io.Discard, stderrPipe)
	}()
	type field struct{ key, value string }
	fields := make(chan field, 8)
	scanDone := make(chan error, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 4096), 1<<20)
		for sc.Scan() {
			line := strings.TrimSuffix(sc.Text(), "\r")
			for _, key := range []string{"UPLOAD_URL=", "LOCAL_URL=", "UPLOAD_DIR="} {
				if strings.HasPrefix(line, key) {
					select {
					case fields <- field{key: strings.TrimSuffix(key, "="), value: strings.TrimPrefix(line, key)}:
					default:
					}
				}
			}
			// All remaining stdout, including the terminal QR, is drained without retaining it.
		}
		scanDone <- sc.Err()
	}()
	seen := map[string]bool{}
	timer := time.NewTimer(20 * time.Second)
	defer timer.Stop()
	for len(seen) < 3 {
		select {
		case f := <-fields:
			if seen[f.key] {
				continue
			}
			seen[f.key] = true
			switch f.key {
			case "UPLOAD_URL":
				rs.uploadURL = f.value
			case "LOCAL_URL":
				rs.localURL = f.value
			case "UPLOAD_DIR":
				rs.uploadDir = f.value
			}
		case err := <-rs.waitCh:
			rs.stopOnce.Do(func() {})
			return nil, fmt.Errorf("server exited before startup lines: %w; stderr=%s", err, rs.stderr.String())
		case <-timer.C:
			rs.stop()
			return nil, errors.New("timed out waiting for startup lines")
		}
	}
	if rs.localURL == "" || rs.uploadDir == "" {
		rs.stop()
		return nil, errors.New("startup machine lines incomplete")
	}
	tok, err := extractToken(rs.localURL)
	if err != nil {
		rs.stop()
		return nil, err
	}
	rs.token = tok
	// No goroutine reads scanDone, but the scanner goroutine exits when stdout closes.
	_ = scanDone
	return rs, nil
}

func (r *runningServer) stop() {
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

func copyExecutable(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return nil
}

func originOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}
