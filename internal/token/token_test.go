package token

import (
	"encoding/base64"
	"testing"
)

func TestGenerateAndEqual(t *testing.T) {
	a, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	b, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Fatal("two tokens equal")
	}
	raw, err := base64.RawURLEncoding.DecodeString(a)
	if err != nil || len(raw) != ByteLength {
		t.Fatalf("token decoded len=%d err=%v", len(raw), err)
	}
	if !Equal(a, a) {
		t.Fatal("same token not equal")
	}
	for _, bad := range []string{"", "x", a + "x", a[:len(a)-1]} {
		if Equal(a, bad) {
			t.Fatalf("bad token matched: %q", bad)
		}
	}
}
