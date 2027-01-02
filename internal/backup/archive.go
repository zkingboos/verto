// Package backup implements logical control-plane backups: a consistent
// snapshot of Verto's own tables in one portable file, scheduled uploads to
// S3-compatible storage and an all-or-nothing restore. It needs neither
// pg_dump nor WAL archiving.
//
// A plain archive is a regular .tar.gz:
//
//	VERTO-BACKUP           format marker, always the first entry
//	data/<table>.copy      rows in PostgreSQL COPY text format
//	manifest.json          schema version, columns, row counts and SHA-256 sums
//	manifest.sha256        SHA-256 of manifest.json
//
// With a passphrase the whole .tar.gz is sealed (see crypto.go).
package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

const (
	formatVersion = 1

	markerName      = "VERTO-BACKUP"
	markerContent   = "1\n"
	manifestName    = "manifest.json"
	manifestSumName = "manifest.sha256"

	maxManifestBytes = 1 << 20
	// maxExpandedBytes bounds how much an archive may decompress to. Data is
	// streamed, so this limits work rather than memory.
	maxExpandedBytes = 8 << 30
)

var (
	ErrInvalidArchive     = errors.New("invalid backup archive")
	ErrPassphraseRequired = errors.New("this backup is encrypted: a passphrase is required")
	ErrWrongPassphrase    = errors.New("wrong passphrase, or the encrypted backup is corrupted")
	ErrNewerSchema        = errors.New("backup was taken by a newer Verto version: upgrade this instance first")
)

// Manifest describes an archive's content.
type Manifest struct {
	FormatVersion int             `json:"format_version"`
	SchemaVersion int64           `json:"schema_version"`
	CreatedAt     time.Time       `json:"created_at"`
	Tables        []TableManifest `json:"tables"`
}

// TableManifest describes one data/<table>.copy entry.
type TableManifest struct {
	Name    string   `json:"name"`
	Columns []string `json:"columns"`
	Rows    int64    `json:"rows"`
	SHA256  string   `json:"sha256"`
}

func dataName(table string) string { return "data/" + table + ".copy" }

func sumHex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// archiveWriter builds a plain archive in memory.
type archiveWriter struct {
	buf      bytes.Buffer
	gz       *gzip.Writer
	tw       *tar.Writer
	manifest Manifest
}

func newArchiveWriter(schemaVersion int64, now time.Time) (*archiveWriter, error) {
	w := &archiveWriter{manifest: Manifest{
		FormatVersion: formatVersion, SchemaVersion: schemaVersion, CreatedAt: now.UTC(),
	}}
	w.gz = gzip.NewWriter(&w.buf)
	w.tw = tar.NewWriter(w.gz)
	return w, w.entry(markerName, []byte(markerContent))
}

func (w *archiveWriter) entry(name string, data []byte) error {
	if err := w.tw.WriteHeader(&tar.Header{
		Name: name, Mode: 0o600, Size: int64(len(data)), ModTime: w.manifest.CreatedAt.Truncate(time.Second),
	}); err != nil {
		return err
	}
	_, err := w.tw.Write(data)
	return err
}

func (w *archiveWriter) addTable(name string, columns []string, rows int64, data []byte) error {
	w.manifest.Tables = append(w.manifest.Tables, TableManifest{
		Name: name, Columns: columns, Rows: rows, SHA256: sumHex(data),
	})
	return w.entry(dataName(name), data)
}

func (w *archiveWriter) finish() ([]byte, error) {
	raw, err := json.MarshalIndent(w.manifest, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := w.entry(manifestName, raw); err != nil {
		return nil, err
	}
	if err := w.entry(manifestSumName, []byte(sumHex(raw)+"\n")); err != nil {
		return nil, err
	}
	if err := w.tw.Close(); err != nil {
		return nil, err
	}
	if err := w.gz.Close(); err != nil {
		return nil, err
	}
	return w.buf.Bytes(), nil
}

// Archive is a decrypted archive whose structure and checksums were verified.
type Archive struct {
	Manifest Manifest
	payload  []byte
}

// OpenArchive decrypts (when needed) and fully verifies data. Nothing has to
// touch the database before this succeeds.
func OpenArchive(data []byte, passphrase string) (*Archive, error) {
	if IsEncrypted(data) {
		plain, err := Decrypt(data, passphrase)
		if err != nil {
			return nil, err
		}
		data = plain
	}
	a := &Archive{payload: data}
	if err := a.verify(); err != nil {
		if errors.Is(err, ErrNewerSchema) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %w", ErrInvalidArchive, err)
	}
	return a, nil
}

func (a *Archive) verify() error {
	type entry struct{ name, sum string }
	var (
		data        []entry
		manifestRaw []byte
		manifestSum string
	)
	err := a.walk(func(name string, r io.Reader) error {
		if manifestSum != "" {
			return fmt.Errorf("unexpected entry %q", name)
		}
		switch {
		case name == manifestName || name == manifestSumName:
			raw, err := io.ReadAll(io.LimitReader(r, maxManifestBytes+1))
			if err != nil {
				return err
			}
			if len(raw) > maxManifestBytes {
				return fmt.Errorf("%s is too large", name)
			}
			if name == manifestName && manifestRaw == nil {
				manifestRaw = raw
				return nil
			}
			if name == manifestSumName && manifestRaw != nil {
				if manifestSum = strings.TrimSpace(string(raw)); manifestSum == "" {
					return errors.New("empty manifest checksum")
				}
				return nil
			}
			return fmt.Errorf("unexpected entry %q", name)
		case manifestRaw == nil:
			h := sha256.New()
			if _, err := io.Copy(h, r); err != nil {
				return err
			}
			data = append(data, entry{name, hex.EncodeToString(h.Sum(nil))})
			return nil
		default:
			return fmt.Errorf("unexpected entry %q", name)
		}
	})
	if err != nil {
		return err
	}
	if manifestRaw == nil || manifestSum == "" {
		return errors.New("manifest is missing")
	}
	if sumHex(manifestRaw) != manifestSum {
		return errors.New("manifest checksum mismatch")
	}
	if err := json.Unmarshal(manifestRaw, &a.Manifest); err != nil {
		return fmt.Errorf("decode manifest: %w", err)
	}
	if a.Manifest.FormatVersion > formatVersion {
		return ErrNewerSchema
	}
	if a.Manifest.FormatVersion != formatVersion || a.Manifest.SchemaVersion <= 0 {
		return errors.New("unsupported manifest version")
	}
	if len(data) != len(a.Manifest.Tables) {
		return errors.New("manifest does not match the archive content")
	}
	for i, t := range a.Manifest.Tables {
		if data[i].name != dataName(t.Name) {
			return errors.New("manifest does not match the archive content")
		}
		if data[i].sum != t.SHA256 {
			return fmt.Errorf("checksum mismatch in table %q", t.Name)
		}
	}
	return nil
}

// walk streams every entry after the format marker.
func (a *Archive) walk(fn func(name string, r io.Reader) error) error {
	gz, err := gzip.NewReader(bytes.NewReader(a.payload))
	if err != nil {
		return errors.New("not a Verto backup file")
	}
	defer gz.Close()
	gz.Multistream(false)
	limited := &io.LimitedReader{R: gz, N: maxExpandedBytes}
	tr := tar.NewReader(limited)
	for first := true; ; first = false {
		hdr, err := tr.Next()
		if err == io.EOF && !first {
			break
		}
		if first {
			if err != nil || hdr.Name != markerName {
				return errors.New("not a Verto backup file")
			}
			continue
		}
		if err != nil {
			return fmt.Errorf("read archive: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			return fmt.Errorf("unexpected entry type for %q", hdr.Name)
		}
		if err := fn(hdr.Name, tr); err != nil {
			return err
		}
	}
	// Drain the padding so gzip verifies its own trailing checksum.
	if _, err := io.Copy(io.Discard, limited); err != nil {
		return fmt.Errorf("read archive: %w", err)
	}
	if limited.N <= 0 {
		return errors.New("archive expands beyond the allowed size")
	}
	return nil
}
