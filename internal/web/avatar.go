package web

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/zkingboos/verto/internal/store"
)

// MaxAvatarBytes caps custom uploaded workspace avatars at 512 KB.
const MaxAvatarBytes = 512 * 1024

var allowedAvatarHosts = map[string]bool{
	"avatars.githubusercontent.com": true,
}

var allowedAvatarContentTypes = map[string]bool{
	"image/png":  true,
	"image/jpeg": true,
	"image/webp": true,
}

// ValidateAvatarURL validates an external workspace avatar URL.
// Empty string is allowed (no external avatar). Non-empty URLs must be HTTPS
// pointing to an allowlisted GitHub avatar host without embedded credentials.
func ValidateAvatarURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", errors.New("invalid avatar URL")
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return "", errors.New("avatar URL must use https")
	}
	if u.User != nil {
		return "", errors.New("avatar URL must not contain credentials")
	}
	host := strings.ToLower(u.Hostname())
	if !allowedAvatarHosts[host] {
		return "", errors.New("avatar URL host is not allowlisted")
	}
	if port := u.Port(); port != "" && port != "443" {
		return "", errors.New("avatar URL must use standard HTTPS port")
	}
	if u.Path == "" || u.Path == "/" {
		return "", errors.New("avatar URL must include a path")
	}
	return trimmed, nil
}

// ValidateAvatarImage sniffs magic bytes via http.DetectContentType and enforces
// the 512 KB size limit and strict PNG/JPEG/WebP allowlist (rejecting SVG/HTML).
func ValidateAvatarImage(data []byte) (string, error) {
	if len(data) == 0 {
		return "", errors.New("avatar image is empty")
	}
	if len(data) > MaxAvatarBytes {
		return "", fmt.Errorf("avatar image exceeds maximum size of %d KB", MaxAvatarBytes/1024)
	}
	ct := http.DetectContentType(data)
	if !allowedAvatarContentTypes[ct] {
		return "", errors.New("unsupported avatar image format (allowed: PNG, JPEG, WebP)")
	}
	return ct, nil
}

func readAvatarUpload(r *http.Request, field string) ([]byte, string, bool, error) {
	file, _, err := r.FormFile(field)
	if err != nil {
		if errors.Is(err, http.ErrMissingFile) {
			return nil, "", false, nil
		}
		return nil, "", false, fmt.Errorf("read avatar file: %w", err)
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, MaxAvatarBytes+1))
	if err != nil {
		return nil, "", true, fmt.Errorf("read avatar file: %w", err)
	}
	if len(data) == 0 {
		return nil, "", false, nil
	}
	ct, err := ValidateAvatarImage(data)
	if err != nil {
		return nil, "", true, err
	}
	return data, ct, true, nil
}

func decodeAvatarBase64(encoded string) ([]byte, string, error) {
	encoded = strings.TrimSpace(encoded)
	if encoded == "" {
		return nil, "", nil
	}
	// Limit base64 length before decoding to avoid oversized allocations.
	maxB64 := base64.StdEncoding.EncodedLen(MaxAvatarBytes) + 16
	if len(encoded) > maxB64 {
		return nil, "", fmt.Errorf("avatar image exceeds maximum size of %d KB", MaxAvatarBytes/1024)
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, "", errors.New("invalid encoded avatar image")
	}
	ct, err := ValidateAvatarImage(data)
	if err != nil {
		return nil, "", err
	}
	return data, ct, nil
}

// workspaceAvatarSrc returns the safe src URL for displaying a workspace's avatar,
// or "" if none is set.
func workspaceAvatarSrc(ws store.Workspace) string {
	if len(ws.AvatarData) > 0 && allowedAvatarContentTypes[ws.AvatarContentType] {
		return "/workspaces/" + url.PathEscape(ws.Name) + "/avatar"
	}
	if safe, err := ValidateAvatarURL(ws.AvatarUrl); err == nil && safe != "" {
		return safe
	}
	return ""
}
