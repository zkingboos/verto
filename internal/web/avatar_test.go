package web

import (
	"bytes"
	"testing"
)

func TestValidateAvatarURL(t *testing.T) {
	valid := []string{
		"",
		"   ",
		"https://avatars.githubusercontent.com/u/12345?v=4",
		"https://avatars.githubusercontent.com/u/99",
	}
	for _, raw := range valid {
		if _, err := ValidateAvatarURL(raw); err != nil {
			t.Errorf("ValidateAvatarURL(%q) unexpected error: %v", raw, err)
		}
	}

	invalid := []string{
		"javascript:alert(1)",
		"JAVASCRIPT:alert(1)",
		"data:image/png;base64,AAAA",
		"http://avatars.githubusercontent.com/u/12345",
		"https://evil.example.com/avatar.png",
		"https://127.0.0.1/avatar.png",
		"https://user:pass@avatars.githubusercontent.com/u/12345",
		"https://avatars.githubusercontent.com:8443/u/12345",
		"https://avatars.githubusercontent.com/",
		"/etc/passwd",
	}
	for _, raw := range invalid {
		if _, err := ValidateAvatarURL(raw); err == nil {
			t.Errorf("ValidateAvatarURL(%q) expected error, got nil", raw)
		}
	}
}

func TestValidateAvatarImage(t *testing.T) {
	// Minimal valid headers for http.DetectContentType
	png := append([]byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}, make([]byte, 16)...)
	jpeg := append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, make([]byte, 16)...)
	webp := append([]byte("RIFF\x00\x00\x00\x00WEBPVP8 "), make([]byte, 16)...)

	cases := []struct {
		name string
		data []byte
		want string
	}{
		{"png", png, "image/png"},
		{"jpeg", jpeg, "image/jpeg"},
		{"webp", webp, "image/webp"},
	}
	for _, tc := range cases {
		ct, err := ValidateAvatarImage(tc.data)
		if err != nil {
			t.Errorf("%s: unexpected error: %v", tc.name, err)
		}
		if ct != tc.want {
			t.Errorf("%s: content-type = %q, want %q", tc.name, ct, tc.want)
		}
	}

	rejected := []struct {
		name string
		data []byte
	}{
		{"empty", nil},
		{"svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)},
		{"html", []byte(`<!doctype html><html><script>alert(1)</script></html>`)},
		{"text", []byte(`plain text`)},
		{"oversized", bytes.Repeat(png, (MaxAvatarBytes/len(png))+2)},
	}
	for _, tc := range rejected {
		if ct, err := ValidateAvatarImage(tc.data); err == nil {
			t.Errorf("%s: expected error, got content-type %q", tc.name, ct)
		}
	}
}
