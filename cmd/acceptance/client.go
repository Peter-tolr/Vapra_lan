package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptrace"
	"os"
	"strconv"
	"time"
)

type initResponse struct {
	UploadID    string `json:"uploadId"`
	ChunkSize   int64  `json:"chunkSize"`
	TotalChunks int    `json:"totalChunks"`
	Name        string `json:"name"`
}

type receipt struct {
	SavedName string `json:"savedName"`
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
}

type apiError struct {
	Status  int
	Code    string
	Message string
	Details map[string]any
}

func (e *apiError) Error() string {
	return fmt.Sprintf("HTTP %d, error=%s", e.Status, e.Code)
}

type errorEnvelope struct {
	Error   string         `json:"error"`
	Message string         `json:"message"`
	Details map[string]any `json:"details"`
}

func newClient() *http.Client {
	return &http.Client{Transport: &http.Transport{
		Proxy: nil, MaxIdleConns: 8, IdleConnTimeout: 30 * time.Second, ResponseHeaderTimeout: 30 * time.Second,
	}}
}

func responseError(resp *http.Response) error {
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var env errorEnvelope
	_ = json.Unmarshal(b, &env)
	if env.Error == "" {
		env.Error = fmt.Sprintf("HTTP_%d", resp.StatusCode)
	}
	if env.Details == nil {
		env.Details = map[string]any{}
	}
	return &apiError{Status: resp.StatusCode, Code: env.Error, Message: env.Message, Details: env.Details}
}

func callJSON(ctx context.Context, client *http.Client, method, rawURL string, body []byte, out any) error {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, rd)
	if err != nil {
		return fmt.Errorf("build request failed")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("HTTP transport error")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return responseError(resp)
	}
	defer resp.Body.Close()
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("read response failed")
	}
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("response JSON invalid")
	}
	return nil
}

func getBytes(ctx context.Context, client *http.Client, rawURL string, max int64) ([]byte, int, http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", rawURL, nil)
	if err != nil {
		return nil, 0, nil, fmt.Errorf("build GET failed")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, nil, fmt.Errorf("HTTP transport error")
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return nil, resp.StatusCode, resp.Header, fmt.Errorf("read response failed")
	}
	if int64(len(b)) > max {
		return nil, resp.StatusCode, resp.Header, fmt.Errorf("response too large")
	}
	return b, resp.StatusCode, resp.Header, nil
}

// getBytesTimed measures time to first response byte and total body time without following redirects.
func getBytesTimed(ctx context.Context, client *http.Client, rawURL string, max int64) (body []byte, status int, header http.Header, firstByte, total time.Duration, err error) {
	copyClient := *client
	copyClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	start := time.Now()
	var first time.Time
	trace := &httptrace.ClientTrace{GotFirstResponseByte: func() { first = time.Now() }}
	req, reqErr := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), "GET", rawURL, nil)
	if reqErr != nil {
		return nil, 0, nil, 0, 0, fmt.Errorf("build GET failed")
	}
	resp, reqErr := copyClient.Do(req)
	if reqErr != nil {
		return nil, 0, nil, 0, time.Since(start), fmt.Errorf("HTTP transport error")
	}
	defer resp.Body.Close()
	body, reqErr = io.ReadAll(io.LimitReader(resp.Body, max+1))
	total = time.Since(start)
	if first.IsZero() {
		firstByte = total
	} else {
		firstByte = first.Sub(start)
	}
	if reqErr != nil {
		return nil, resp.StatusCode, resp.Header, firstByte, total, fmt.Errorf("read response failed")
	}
	if int64(len(body)) > max {
		return nil, resp.StatusCode, resp.Header, firstByte, total, fmt.Errorf("response too large")
	}
	return body, resp.StatusCode, resp.Header, firstByte, total, nil
}

func initUpload(ctx context.Context, client *http.Client, base, name string, size int64) (initResponse, error) {
	var out initResponse
	body := mustJSON(map[string]any{"name": name, "size": size})
	err := callJSON(ctx, client, "POST", base+"/api/uploads", body, &out)
	return out, err
}

func putAllChunks(ctx context.Context, client *http.Client, base string, init initResponse, src io.ReaderAt) error {
	for i := 0; i < init.TotalChunks; i++ {
		want := init.ChunkSize
		if i == init.TotalChunks-1 {
			want = int64(0)
			// total size is passed through the reader only; the caller's init was computed from it.
		}
		_ = want
		part := sectionForChunk(src, init.ChunkSize, i)
		want = partSize(src, init.ChunkSize, i)
		req, err := http.NewRequestWithContext(ctx, "PUT",
			base+"/api/uploads/"+init.UploadID+"/chunks/"+strconv.Itoa(i), part)
		if err != nil {
			return fmt.Errorf("build chunk request failed")
		}
		req.ContentLength = want
		req.Header.Set("Content-Type", "application/octet-stream")
		resp, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("chunk %d: HTTP transport error", i)
		}
		if resp.StatusCode != 200 {
			return fmt.Errorf("chunk %d: %w", i, responseError(resp))
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
	return nil
}

func sectionForChunk(src io.ReaderAt, chunkSize int64, index int) *io.SectionReader {
	start := int64(index) * chunkSize
	return io.NewSectionReader(src, start, chunkSize)
}

func partSize(src io.ReaderAt, chunkSize int64, index int) int64 {
	if s, ok := src.(*os.File); ok {
		if st, err := s.Stat(); err == nil {
			return min(chunkSize, st.Size()-int64(index)*chunkSize)
		}
	}
	if s, ok := src.(*bytes.Reader); ok {
		return min(chunkSize, int64(s.Len())-int64(index)*chunkSize)
	}
	return chunkSize
}

func completeUpload(ctx context.Context, client *http.Client, base, id, digest string) (receipt, error) {
	var rc receipt
	body := mustJSON(map[string]string{"sha256": digest})
	err := callJSON(ctx, client, "POST", base+"/api/uploads/"+id+"/complete", body, &rc)
	return rc, err
}

func uploadBytes(ctx context.Context, client *http.Client, base, name string, data []byte) (receipt, error) {
	init, err := initUpload(ctx, client, base, name, int64(len(data)))
	if err != nil {
		return receipt{}, err
	}
	src := bytes.NewReader(data)
	if err := putAllChunks(ctx, client, base, init, src); err != nil {
		return receipt{}, err
	}
	sum := sha256.Sum256(data)
	return completeUpload(ctx, client, base, init.UploadID, hex.EncodeToString(sum[:]))
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func sha256Bytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func makeLargeFile(path string, size int64, seed int64) (string, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	buf := make([]byte, 1<<20)
	rng := rand.New(rand.NewSource(seed))
	remain := size
	for remain > 0 {
		n := int64(len(buf))
		if remain < n {
			n = remain
		}
		if _, err := io.ReadFull(rng, buf[:n]); err != nil {
			_ = f.Close()
			return "", err
		}
		if _, err := f.Write(buf[:n]); err != nil {
			_ = f.Close()
			return "", err
		}
		if _, err := h.Write(buf[:n]); err != nil {
			_ = f.Close()
			return "", err
		}
		remain -= n
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func asAPIError(err error) (*apiError, bool) {
	var ae *apiError
	ok := errors.As(err, &ae)
	return ae, ok
}
