// Package remote implements the opt-in encrypted relay transport. The relay
// forwards opaque WebSocket messages; endpoints authenticate with the upload
// token and use an ephemeral ECDH session for end-to-end AES-GCM records.
package remote

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"

	"vapralan/internal/upload"
)

const (
	roomLabel      = "vapralan-remote-room-v1\x00"
	sessionInfo    = "vapralan-remote-session-v1"
	handshakeLabel = "vapralan-remote-handshake-v1"
	maxCAFileBytes = 4 << 20
)

// RoomBytes derives the opaque relay room identifier from the ephemeral token.
func RoomBytes(token string) [32]byte {
	h := sha256.New()
	_, _ = h.Write([]byte(roomLabel))
	_, _ = h.Write([]byte(token))
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// RoomHex returns the public routing identifier. It is derived from, not equal
// to, the token and contains no token bytes.
func RoomHex(token string) string {
	r := RoomBytes(token)
	return hex.EncodeToString(r[:])
}

// NormalizeRelay accepts only an https origin (optionally with one trailing
// slash). Plain http/ws is deliberately rejected; there is no insecure fallback.
func NormalizeRelay(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("尚未配置远程中继地址")
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" || u.Hostname() == "" {
		return "", errors.New("远程中继地址必须是有效的 https:// 地址；不支持明文 http 或 ws")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") || u.Opaque != "" {
		return "", errors.New("远程中继地址只能包含 https:// 和主机（可带端口），不能包含路径、查询、账号或片段")
	}
	return "https://" + u.Host, nil
}

// Target is a validated, configured relay endpoint and per-process capability.
type Target struct {
	RelayURL string
	Token    string
	Room     [32]byte
	CAFile   string
	tls      *tls.Config
}

// NewTarget validates https relay configuration and, when supplied, loads a
// private CA PEM file. The default system trust store is used without CAFile.
func NewTarget(rawRelay, token, caFile string) (*Target, error) {
	if token == "" {
		return nil, errors.New("远程模式缺少本次启动 token")
	}
	relay, err := NormalizeRelay(rawRelay)
	if err != nil {
		return nil, err
	}
	cfg, err := buildTLSConfig(caFile)
	if err != nil {
		return nil, err
	}
	return &Target{RelayURL: relay, Token: token, Room: RoomBytes(token), CAFile: caFile, tls: cfg}, nil
}

func buildTLSConfig(caFile string) (*tls.Config, error) {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if strings.TrimSpace(caFile) == "" {
		return cfg, nil
	}
	f, err := os.Open(caFile)
	if err != nil {
		return nil, fmt.Errorf("无法读取远程中继 CA 证书: %w", err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		return nil, errors.New("远程中继 CA 路径必须是一个证书文件")
	}
	pemBytes, err := io.ReadAll(io.LimitReader(f, maxCAFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("读取远程中继 CA 证书失败: %w", err)
	}
	if len(pemBytes) > maxCAFileBytes {
		return nil, errors.New("远程中继 CA 证书文件过大")
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(pemBytes) {
		return nil, errors.New("远程中继 CA 证书无法解析（需要有效的 PEM 证书）")
	}
	cfg.RootCAs = pool
	return cfg, nil
}

// RoomHex returns the configured routing identifier without exposing the token.
func (t *Target) RoomHex() string {
	return hex.EncodeToString(t.Room[:])
}

// RemoteURL is the phone-facing capability URL. The token lives only in the
// fragment, which browsers do not send in HTTP requests to the relay.
func (t *Target) RemoteURL(maxBytes int64) string {
	u, _ := url.Parse(t.RelayURL)
	u.Path = "/remote/" + t.RoomHex()
	q := u.Query()
	q.Set("max", strconv.FormatInt(maxBytes, 10))
	q.Set("chunk", strconv.FormatInt(upload.ChunkSize, 10))
	u.RawQuery = q.Encode()
	u.Fragment = "token=" + t.Token
	return u.String()
}

func relayPath(rawRelay, path string) (string, error) {
	relay, err := NormalizeRelay(rawRelay)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(relay)
	if err != nil {
		return "", err
	}
	u.Scheme = "wss"
	u.Path = path
	return u.String(), nil
}
