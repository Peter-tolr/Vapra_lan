package remote

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"

	"github.com/coder/websocket"
)

const (
	handshakeMagic = "VPR1"
	roleAgent      = byte(1)
	rolePhone      = byte(2)
	handshakeSize  = 4 + 1 + 32 + 65 + 32 + 32
	maxWireMessage = 5 << 20
	recordAAD      = "vapralan-remote-record-v1"
)

var (
	readyMessage = []byte("vapralan-relay-ready-v1")
	aeadAAD      = []byte(recordAAD)
)

type secureConn struct {
	conn       *websocket.Conn
	send, recv cipher.AEAD
	sendSeq    uint64
	recvSeq    uint64
	writeMu    sync.Mutex
}

func handshakeTag(token string, role byte, room [32]byte, pub, nonce []byte) []byte {
	m := hmac.New(sha256.New, []byte(token))
	_, _ = m.Write([]byte(handshakeLabel))
	_, _ = m.Write([]byte{role})
	_, _ = m.Write(room[:])
	_, _ = m.Write(pub)
	_, _ = m.Write(nonce)
	return m.Sum(nil)
}

// newSecureConn performs the simultaneous two-message handshake. Both sides
// authenticate with the per-start token, agree a fresh P-256 ECDH key, and
// bind the complete transcript into the traffic keys. The relay sees only the
// public values and tag, never the token or the derived AES-GCM keys.
func newSecureConn(ctx context.Context, conn *websocket.Conn, role byte, room [32]byte, token string) (*secureConn, error) {
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("生成远程会话密钥: %w", err)
	}
	pub := priv.PublicKey().Bytes()
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("生成远程握手随机数: %w", err)
	}
	msg := make([]byte, handshakeSize)
	copy(msg[0:4], handshakeMagic)
	msg[4] = role
	copy(msg[5:37], room[:])
	copy(msg[37:102], pub)
	copy(msg[102:134], nonce)
	copy(msg[134:166], handshakeTag(token, role, room, pub, nonce))
	if err := conn.Write(ctx, websocket.MessageBinary, msg); err != nil {
		return nil, fmt.Errorf("发送远程握手: %w", err)
	}
	typ, peerMsg, err := conn.Read(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取远程握手: %w", err)
	}
	if typ != websocket.MessageBinary || len(peerMsg) != handshakeSize {
		return nil, errors.New("远程握手格式无效")
	}
	expectedRole := rolePhone
	if role == rolePhone {
		expectedRole = roleAgent
	}
	if string(peerMsg[0:4]) != handshakeMagic || peerMsg[4] != expectedRole {
		return nil, errors.New("远程握手角色或版本不匹配")
	}
	if subtle.ConstantTimeCompare(peerMsg[5:37], room[:]) != 1 {
		return nil, errors.New("远程握手房间不匹配")
	}
	peerPub := peerMsg[37:102]
	peerNonce := peerMsg[102:134]
	peerTag := peerMsg[134:166]
	if subtle.ConstantTimeCompare(peerTag, handshakeTag(token, expectedRole, room, peerPub, peerNonce)) != 1 {
		return nil, errors.New("远程握手认证失败：token 不匹配")
	}
	public, err := ecdh.P256().NewPublicKey(peerPub)
	if err != nil {
		return nil, errors.New("远程握手公钥无效")
	}
	shared, err := priv.ECDH(public)
	if err != nil {
		return nil, errors.New("远程握手密钥协商失败")
	}
	pcMsg, phoneMsg := msg, peerMsg
	if role == rolePhone {
		pcMsg, phoneMsg = peerMsg, msg
	}
	h := sha256.New()
	_, _ = h.Write(pcMsg)
	_, _ = h.Write(phoneMsg)
	salt := h.Sum(nil)
	keys, err := hkdf.Key(sha256.New, shared, salt, sessionInfo, 64)
	if err != nil {
		return nil, fmt.Errorf("派生远程会话密钥: %w", err)
	}
	agentToPhone, err := newGCM(keys[:32])
	if err != nil {
		return nil, err
	}
	phoneToAgent, err := newGCM(keys[32:])
	if err != nil {
		return nil, err
	}
	s := &secureConn{conn: conn}
	if role == roleAgent {
		s.send, s.recv = agentToPhone, phoneToAgent
	} else {
		s.send, s.recv = phoneToAgent, agentToPhone
	}
	return s, nil
}

func newGCM(key []byte) (cipher.AEAD, error) {
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("初始化远程会话加密: %w", err)
	}
	return cipher.NewGCM(b)
}

func recordNonce(seq uint64) [12]byte {
	var nonce [12]byte
	binary.BigEndian.PutUint64(nonce[4:], seq)
	return nonce
}

func (s *secureConn) writePlaintext(ctx context.Context, plaintext []byte) error {
	if len(plaintext) > maxWireMessage-32 {
		return errors.New("远程记录过大")
	}
	seq := s.sendSeq
	nonce := recordNonce(seq)
	sealed := s.send.Seal(nil, nonce[:], plaintext, aeadAAD)
	record := make([]byte, 8+len(sealed))
	binary.BigEndian.PutUint64(record[:8], seq)
	copy(record[8:], sealed)
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := s.conn.Write(ctx, websocket.MessageBinary, record); err != nil {
		return err
	}
	s.sendSeq++
	return nil
}

func (s *secureConn) readPlaintext(ctx context.Context) ([]byte, error) {
	typ, data, err := s.conn.Read(ctx)
	if err != nil {
		return nil, err
	}
	if typ != websocket.MessageBinary || len(data) < 8+16 {
		return nil, errors.New("远程加密记录格式无效")
	}
	seq := binary.BigEndian.Uint64(data[:8])
	if seq != s.recvSeq {
		return nil, errors.New("远程记录序号无效或连接被重放")
	}
	nonce := recordNonce(seq)
	plain, err := s.recv.Open(nil, nonce[:], data[8:], aeadAAD)
	if err != nil {
		return nil, errors.New("远程记录认证失败")
	}
	s.recvSeq++
	return plain, nil
}
