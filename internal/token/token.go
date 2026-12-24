// Package token generates and compares the per-start capability token.
package token

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
)

const ByteLength = 32

func Generate() (string, error) {
	b := make([]byte, ByteLength)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("生成随机 token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func Equal(expected, got string) bool {
	return len(expected) == len(got) && subtle.ConstantTimeCompare([]byte(expected), []byte(got)) == 1
}
