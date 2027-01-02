package sealedsecrets

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha1" //nolint:gosec // git object ids are SHA-1, not a security use
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"
)

// isBase64Rune reports whether c can be part of a standard base64 token.
func isBase64Byte(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '+', c == '/':
		return true
	}
	return false
}

// FindAll returns the byte offsets where needle occurs in content as a whole
// token: a ciphertext embedded in a longer base64 string does not count, so
// replacing never cuts through another value. Formatting around the token
// (quotes, YAML, JSON, Helm/Jinja templates) is irrelevant.
func FindAll(content []byte, needle string) []int {
	if needle == "" {
		return nil
	}
	var out []int
	n := []byte(needle)
	for from := 0; from <= len(content)-len(n); {
		i := bytes.Index(content[from:], n)
		if i < 0 {
			break
		}
		at := from + i
		end := at + len(n)
		before := at == 0 || !isBase64Byte(content[at-1])
		after := end == len(content) || !(isBase64Byte(content[end]) || content[end] == '=')
		if before && after {
			out = append(out, at)
		}
		from = at + 1
	}
	return out
}

// LineOf returns the 1-based line and column of a byte offset.
func LineOf(content []byte, offset int) (line, col int) {
	if offset > len(content) {
		offset = len(content)
	}
	line = 1 + bytes.Count(content[:offset], []byte{'\n'})
	start := bytes.LastIndexByte(content[:offset], '\n') + 1
	return line, offset - start + 1
}

// ReplaceAt swaps the token of length len(old) at each offset for repl,
// leaving every other byte of the file untouched.
func ReplaceAt(content []byte, offsets []int, oldLen int, repl string) []byte {
	sorted := append([]int(nil), offsets...)
	sort.Ints(sorted)
	var out bytes.Buffer
	out.Grow(len(content) + len(offsets)*(len(repl)-oldLen+1))
	prev := 0
	for _, at := range sorted {
		out.Write(content[prev:at])
		out.WriteString(repl)
		prev = at + oldLen
	}
	out.Write(content[prev:])
	return out.Bytes()
}

// BlobSHA is the git blob id of content, which GitHub reports as a file's
// sha and requires back to update it (so a concurrent change is refused).
func BlobSHA(content []byte) string {
	h := sha1.New() //nolint:gosec // git object id
	fmt.Fprintf(h, "blob %d\x00", len(content))
	h.Write(content)
	return fmt.Sprintf("%x", h.Sum(nil))
}

// ScanLimits bounds a repository scan so an unexpectedly large repository
// cannot exhaust the central.
type ScanLimits struct {
	MaxFileBytes  int64 // files larger than this are not searched
	MaxTotalBytes int64 // stop after reading this much file data
	MaxFiles      int
}

// DefaultScanLimits suit manifests-sized text files in a normal repository.
var DefaultScanLimits = ScanLimits{MaxFileBytes: 4 << 20, MaxTotalBytes: 512 << 20, MaxFiles: 200000}

// FileHit is a repository file containing at least one needle.
type FileHit struct {
	Path    string
	Content []byte
	BlobSHA string
	// Offsets maps each needle to where it occurs in Content.
	Offsets map[string][]int
}

// ScanResult is what a repository scan found and what it could not look at.
type ScanResult struct {
	Hits []FileHit
	// Skipped counts files that were not searched (too large, binary, or
	// beyond the limits), so "not found" can say what it really means.
	Skipped   int
	Truncated bool
	Files     int
}

// ErrScanTruncated marks a scan that stopped at a limit; hits found before
// it are still returned in the ScanResult.
var ErrScanTruncated = errors.New("repository is too large to search completely")

// ScanTarball streams a gzipped git tarball (GitHub's archive format, whose
// entries sit below one top-level directory) and reports every regular text
// file containing one of the needles. Nothing is written to disk; only the
// files with hits are kept in memory.
func ScanTarball(r io.Reader, needles []string, lim ScanLimits) (ScanResult, error) {
	var res ScanResult
	if len(needles) == 0 {
		return res, errors.New("nothing to search for")
	}
	if lim.MaxFileBytes <= 0 {
		lim = DefaultScanLimits
	}
	gz, err := gzip.NewReader(r)
	if err != nil {
		return res, fmt.Errorf("read repository archive: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	var total int64
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return res, fmt.Errorf("read repository archive: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		res.Files++
		p := hdr.Name
		if i := strings.IndexByte(p, '/'); i >= 0 {
			p = p[i+1:]
		} else {
			continue
		}
		p = path.Clean(p)
		if p == "." || p == ".." || strings.HasPrefix(p, "../") || strings.HasPrefix(p, "/") {
			continue
		}
		if hdr.Size > lim.MaxFileBytes {
			res.Skipped++
			continue
		}
		if res.Files > lim.MaxFiles || total+hdr.Size > lim.MaxTotalBytes {
			res.Truncated = true
			res.Skipped++
			break
		}
		data, err := io.ReadAll(io.LimitReader(tr, lim.MaxFileBytes+1))
		if err != nil {
			return res, fmt.Errorf("read %s: %w", p, err)
		}
		total += int64(len(data))
		head := data
		if len(head) > 8000 {
			head = head[:8000]
		}
		if bytes.IndexByte(head, 0) >= 0 { // binary
			res.Skipped++
			continue
		}
		var hit *FileHit
		for _, n := range needles {
			offs := FindAll(data, n)
			if len(offs) == 0 {
				continue
			}
			if hit == nil {
				hit = &FileHit{Path: p, Content: data, BlobSHA: BlobSHA(data), Offsets: map[string][]int{}}
			}
			hit.Offsets[n] = offs
		}
		if hit != nil {
			res.Hits = append(res.Hits, *hit)
		}
	}
	sort.Slice(res.Hits, func(i, j int) bool { return res.Hits[i].Path < res.Hits[j].Path })
	if res.Truncated {
		return res, ErrScanTruncated
	}
	return res, nil
}
