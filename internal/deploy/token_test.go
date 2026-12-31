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
		t.Errorf("plain sem prefixo vt_: %q", plain)
	}
	if len(plain) != len("vt_")+64 {
		t.Errorf("plain com tamanho estranho: %d", len(plain))
	}
	if hash != HashToken(plain) {
		t.Error("hash retornado não confere com HashToken(plain)")
	}
	if len(hash) != 64 {
		t.Errorf("hash sha256 hex deveria ter 64 chars, tem %d", len(hash))
	}
}

func TestHashTokenDeterministic(t *testing.T) {
	if HashToken("abc") != HashToken("abc") {
		t.Error("hash não determinístico")
	}
	if HashToken("abc") == HashToken("abd") {
		t.Error("colisão óbvia entre tokens distintos")
	}
}
