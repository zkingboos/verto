package deploy

import (
	"strings"
	"testing"
)

func TestNewToken(t *testing.T) {
	plain, hash, err := NewToken()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(plain, "vt_") {
		t.Errorf("plain missing vt_ prefix: %q", plain)
	}
	if len(plain) != len("vt_")+64 {
		t.Errorf("plain with odd length: %d", len(plain))
	}
	if hash != HashToken(plain) {
		t.Error("returned hash does not match HashToken(plain)")
	}
	if len(hash) != 64 {
		t.Errorf("sha256 hex hash should be 64 chars, got %d", len(hash))
	}
}

func TestHashTokenDeterministic(t *testing.T) {
	if HashToken("abc") != HashToken("abc") {
		t.Error("hash not deterministic")
	}
	if HashToken("abc") == HashToken("abd") {
		t.Error("trivial collision between distinct tokens")
	}
}
