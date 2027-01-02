package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"testing"
	"time"
)

func sampleArchive(t *testing.T) []byte {
	t.Helper()
	w, err := newArchiveWriter(18, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := w.addTable("central_settings", []string{"key", "value"}, 1, []byte("vm_url\thttps://metrics.acme.example.com\n")); err != nil {
		t.Fatal(err)
	}
	data, err := w.finish()
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// rewriteEntry rebuilds a valid tar.gz with one entry's content replaced, so
// only Verto's own checksums can notice.
func rewriteEntry(t *testing.T, data []byte, name string, content []byte) []byte {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	gw := gzip.NewWriter(&out)
	tw := tar.NewWriter(gw)
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		if hdr.Name == name {
			body = content
			hdr.Size = int64(len(content))
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(tw.Close(), gw.Close()); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestArchiveRoundTrip(t *testing.T) {
	a, err := OpenArchive(sampleArchive(t), "")
	if err != nil {
		t.Fatal(err)
	}
	if a.Manifest.SchemaVersion != 18 || len(a.Manifest.Tables) != 1 || a.Manifest.Tables[0].Rows != 1 {
		t.Fatalf("unexpected manifest: %+v", a.Manifest)
	}
}

func TestOpenArchiveRejectsInvalidInput(t *testing.T) {
	good := sampleArchive(t)
	flipped := bytes.Clone(good)
	flipped[len(flipped)/2] ^= 0xff
	var plainGzip bytes.Buffer
	gw := gzip.NewWriter(&plainGzip)
	_, _ = gw.Write([]byte("hello"))
	_ = gw.Close()

	cases := map[string][]byte{
		"empty":                nil,
		"not an archive":       []byte("PK\x03\x04 something else"),
		"gzip without tar":     plainGzip.Bytes(),
		"truncated":            good[:len(good)/2],
		"flipped byte":         flipped,
		"table changed":        rewriteEntry(t, good, "data/central_settings.copy", []byte("vm_url\thttps://other.acme.example.com\n")),
		"manifest changed":     rewriteEntry(t, good, manifestName, []byte(`{"format_version":1,"schema_version":18}`)),
		"marker changed name":  append([]byte{0x1f, 0x8b}, good[10:]...),
		"truncated encryption": []byte(encMagic),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := OpenArchive(data, ""); !errors.Is(err, ErrInvalidArchive) {
				t.Fatalf("err = %v, want ErrInvalidArchive", err)
			}
		})
	}
}

func TestEncryption(t *testing.T) {
	plain := sampleArchive(t)
	const pass = "correct horse battery"
	sealed, err := Encrypt(plain, pass)
	if err != nil {
		t.Fatal(err)
	}
	if !IsEncrypted(sealed) || IsEncrypted(plain) {
		t.Fatal("magic header does not tell encrypted and plain archives apart")
	}
	if bytes.Contains(sealed, plain[:64]) {
		t.Fatal("ciphertext contains plaintext")
	}
	again, err := Encrypt(plain, pass)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(sealed, again) {
		t.Fatal("salt/nonce are reused between archives")
	}
	if _, err := OpenArchive(sealed, pass); err != nil {
		t.Fatalf("open with the right passphrase: %v", err)
	}
	if _, err := OpenArchive(sealed, ""); !errors.Is(err, ErrPassphraseRequired) {
		t.Fatalf("no passphrase: %v", err)
	}
	if _, err := OpenArchive(sealed, "wrong passphrase"); !errors.Is(err, ErrWrongPassphrase) {
		t.Fatalf("wrong passphrase: %v", err)
	}
	// Both the header (additional data) and the ciphertext are authenticated.
	for _, pos := range []int{len(encMagic) + 3, encHeaderLen - 1, encHeaderLen + 5, len(sealed) - 1} {
		tampered := bytes.Clone(sealed)
		tampered[pos] ^= 1
		if _, err := OpenArchive(tampered, pass); !errors.Is(err, ErrWrongPassphrase) {
			t.Fatalf("tampered byte %d: %v", pos, err)
		}
	}
}
