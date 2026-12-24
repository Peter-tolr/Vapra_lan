package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"
)

type runningRelay struct {
	cmd      *exec.Cmd
	stderr   *lockedBuffer
	url      string
	caFile   string
	certSHA  string
	waitCh   chan error
	stopOnce sync.Once
}

func startRelay(exe, workDir, certDir string) (*runningRelay, error) {
	cmd := exec.Command(exe, "relay", "-listen", "127.0.0.1:0", "-dev-cert-out", certDir)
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
		return nil, err
	}
	r := &runningRelay{cmd: cmd, stderr: &lockedBuffer{}, waitCh: make(chan error, 1)}
	go func() { r.waitCh <- cmd.Wait() }()
	go func() { _ = copyLimited(r.stderr, stderrPipe) }()
	type field struct{ key, value string }
	fields := make(chan field, 6)
	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 4096), 1<<20)
		for sc.Scan() {
			line := strings.TrimSuffix(sc.Text(), "\r")
			for _, key := range []string{"RELAY_URL=", "RELAY_CA_FILE=", "RELAY_CERT_SHA256="} {
				if strings.HasPrefix(line, key) {
					select {
					case fields <- field{key: strings.TrimSuffix(key, "="), value: strings.TrimPrefix(line, key)}:
					default:
					}
				}
			}
		}
	}()
	seen := map[string]bool{}
	timer := time.NewTimer(20 * time.Second)
	defer timer.Stop()
	for !(seen["RELAY_URL"] && seen["RELAY_CA_FILE"] && seen["RELAY_CERT_SHA256"]) {
		select {
		case f := <-fields:
			seen[f.key] = true
			switch f.key {
			case "RELAY_URL":
				r.url = f.value
			case "RELAY_CA_FILE":
				r.caFile = f.value
			case "RELAY_CERT_SHA256":
				r.certSHA = f.value
			}
		case err := <-r.waitCh:
			return nil, fmt.Errorf("relay exited before startup lines: %w; stderr=%s", err, r.stderr.String())
		case <-timer.C:
			r.stop()
			return nil, errors.New("timed out waiting for relay startup lines")
		}
	}
	if r.url == "" || r.caFile == "" {
		r.stop()
		return nil, errors.New("relay startup fields incomplete")
	}
	return r, nil
}

func (r *runningRelay) stop() {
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

func copyLimited(dst io.Writer, src io.Reader) error {
	_, err := io.Copy(dst, io.LimitReader(src, 32<<10))
	_, _ = io.Copy(io.Discard, src)
	return err
}
