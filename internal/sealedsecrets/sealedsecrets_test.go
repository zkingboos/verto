package sealedsecrets

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"
)

func testKey(t *testing.T, bits int) (*rsa.PrivateKey, []byte) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, bits)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "sealed-secret"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return key, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

// open is the controller's side (kubeseal's HybridDecrypt).
func open(t *testing.T, key *rsa.PrivateKey, ct string, label []byte) ([]byte, error) {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(ct)
	if err != nil {
		return nil, err
	}
	n := int(binary.BigEndian.Uint16(raw))
	sessionKey, err := rsa.DecryptOAEP(sha256.New(), nil, key, raw[2:2+n], label)
	if err != nil {
		return nil, err
	}
	block, _ := aes.NewCipher(sessionKey)
	gcm, _ := cipher.NewGCM(block)
	return gcm.Open(nil, make([]byte, gcm.NonceSize()), raw[2+n:], nil)
}

func TestSealRoundTripsPerScope(t *testing.T) {
	key, certPEM := testKey(t, 2048)
	cert, err := ParseCert(certPEM)
	if err != nil {
		t.Fatal(err)
	}
	if cert.Fingerprint == "" || len(cert.SPKI) == 0 {
		t.Fatalf("cert = %+v", cert)
	}
	for _, tc := range []struct {
		scope     Scope
		wantLabel string
		other     []byte
	}{
		{ScopeStrict, "shop/db", Label(ScopeStrict, "shop", "other")},
		{ScopeNamespaceWide, "shop", Label(ScopeNamespaceWide, "elsewhere", "db")},
		{ScopeClusterWide, "", Label(ScopeStrict, "shop", "db")},
	} {
		label := Label(tc.scope, "shop", "db")
		if string(label) != tc.wantLabel {
			t.Errorf("%s label = %q, want %q", tc.scope, label, tc.wantLabel)
		}
		ct, err := Seal(nil, cert.Public, []byte("s3cret"), label)
		if err != nil {
			t.Fatal(err)
		}
		if err := ValidateCiphertext(ct, cert.Public); err != nil {
			t.Errorf("%s: valid ciphertext rejected: %v", tc.scope, err)
		}
		got, err := open(t, key, ct, label)
		if err != nil || string(got) != "s3cret" {
			t.Errorf("%s: open = %q, %v", tc.scope, got, err)
		}
		if _, err := open(t, key, ct, tc.other); err == nil {
			t.Errorf("%s: opened with the wrong label", tc.scope)
		}
		if strings.Contains(ct, "s3cret") {
			t.Errorf("%s: plaintext visible in ciphertext", tc.scope)
		}
	}
}

func TestScopeFromAnnotations(t *testing.T) {
	for _, tc := range []struct {
		in   map[string]string
		want Scope
	}{
		{nil, ScopeStrict},
		{map[string]string{AnnotationNamespaceWide: "true"}, ScopeNamespaceWide},
		{map[string]string{AnnotationClusterWide: "true"}, ScopeClusterWide},
		{map[string]string{AnnotationClusterWide: "true", AnnotationNamespaceWide: "true"}, ScopeClusterWide},
		{map[string]string{AnnotationClusterWide: "false"}, ScopeStrict},
	} {
		if got := ScopeFromAnnotations(tc.in); got != tc.want {
			t.Errorf("%v = %s, want %s", tc.in, got, tc.want)
		}
	}
}

func TestValidateCiphertextRejectsNonSealedValues(t *testing.T) {
	_, certPEM := testKey(t, 2048)
	cert, _ := ParseCert(certPEM)
	other, otherPEM := testKey(t, 3072)
	_ = other
	otherCert, _ := ParseCert(otherPEM)
	good, _ := Seal(nil, cert.Public, []byte("x"), Label(ScopeStrict, "a", "b"))
	emptyPlaintext, _ := Seal(nil, cert.Public, []byte{}, Label(ScopeStrict, "a", "b"))
	wrongKeySize, _ := Seal(nil, otherCert.Public, []byte("x"), nil)
	for name, in := range map[string]string{
		"empty":           "",
		"empty plaintext": emptyPlaintext,
		"plaintext":       "hunter2",
		"spaces":          "hunter 2 hunter 2",
		"newline":         good + "\n",
		"quoted":          `"` + good + `"`,
		"short":           base64.StdEncoding.EncodeToString([]byte{1, 0, 1, 2}),
		"wrong key":       wrongKeySize,
		"base64 junk":     "%%%%",
	} {
		if err := ValidateCiphertext(in, cert.Public); err == nil {
			t.Errorf("%s: accepted %q", name, in)
		}
	}
	if err := ValidateCiphertext(good, cert.Public); err != nil {
		t.Errorf("good ciphertext rejected: %v", err)
	}
}

func TestValidateNames(t *testing.T) {
	for _, k := range []string{"password", "DB_URL", "a.b-c_d", ".env"} {
		if err := ValidateKeyName(k); err != nil {
			t.Errorf("key %q: %v", k, err)
		}
	}
	for _, k := range []string{"", "a b", "a/b", "..", ".", "ü", "a:b", strings.Repeat("a", 254)} {
		if err := ValidateKeyName(k); err == nil {
			t.Errorf("key %q accepted", k)
		}
	}
	if ValidateNamespace("prod-1") != nil || ValidateNamespace("Prod") == nil || ValidateNamespace("") == nil {
		t.Error("namespace validation wrong")
	}
	if ValidateObjectName("db-creds.v1") != nil || ValidateObjectName("-x") == nil {
		t.Error("object name validation wrong")
	}
	for _, r := range []string{"./.", "a/.", "./b", "a/../b", "../b"} {
		if ValidRepo(r) {
			t.Errorf("ValidRepo(%q) = true, want false", r)
		}
	}
	if !ValidRepo("acme/infra") || !ValidRepo("acme/my-repo.v1") {
		t.Error("ValidRepo rejected valid repo")
	}
}

func TestInsertKeyNextToDoubleQuotedYAMLNoCommas(t *testing.T) {
	in := []byte("apiVersion: bitnami.com/v1alpha1\nkind: SealedSecret\nspec:\n  encryptedData:\n    \"password\": \"AgOLD\"\n")
	off := bytes.Index(in, []byte("AgOLD"))
	out, err := InsertKeyNextTo(in, off, "AgOLD", "token", "AgNEW")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if bytes.Contains(out, []byte(",")) {
		t.Fatalf("double-quoted YAML was corrupted with comma:\n%s", out)
	}
	want := "apiVersion: bitnami.com/v1alpha1\nkind: SealedSecret\nspec:\n  encryptedData:\n    \"password\": \"AgOLD\"\n    \"token\": \"AgNEW\"\n"
	if string(out) != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}

	// Inserting alphabetically before the existing double-quoted entry also omits commas.
	outBefore, err := InsertKeyNextTo(in, off, "AgOLD", "api_key", "AgAPI")
	if err != nil {
		t.Fatalf("unexpected error (before): %v", err)
	}
	if bytes.Contains(outBefore, []byte(",")) {
		t.Fatalf("double-quoted YAML (before) was corrupted with comma:\n%s", outBefore)
	}
	wantBefore := "apiVersion: bitnami.com/v1alpha1\nkind: SealedSecret\nspec:\n  encryptedData:\n    \"api_key\": \"AgAPI\"\n    \"password\": \"AgOLD\"\n"
	if string(outBefore) != wantBefore {
		t.Fatalf("got:\n%s\nwant:\n%s", outBefore, wantBefore)
	}
}

func TestInsertKeyNextToDuplicateAcrossComment(t *testing.T) {
	in := []byte("spec:\n  encryptedData:\n    alpha: AgA\n    # separator comment\n    beta: AgB\n")
	off := bytes.Index(in, []byte("AgA"))
	if _, err := InsertKeyNextTo(in, off, "AgA", "beta", "AgNEW"); !errors.Is(err, ErrUnsafeInsert) {
		t.Fatalf("expected ErrUnsafeInsert for duplicate key across comment, got: %v", err)
	}
}

func TestNeedsYAMLQuotingFloatKeywords(t *testing.T) {
	for _, k := range []string{".inf", "-.inf", "+.inf", ".nan", ".NAN", ".Inf"} {
		if !needsYAMLQuoting(k) {
			t.Errorf("needsYAMLQuoting(%q) = false, want true", k)
		}
	}
}

const ct1 = "AgBy3i4OJSWKabcdefghijklmnopqrstuvwxyz0123456789+/AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=="
const ct2 = "AgCzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz"
const newCT = "AgBNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEW"

func TestFindAllHonoursTokenBoundaries(t *testing.T) {
	content := []byte("a: " + ct1 + "\nb: \"" + ct1 + "\"\nc: x" + ct1 + "\nd: " + ct1 + "y\ne: {{ \"" + ct1 + "\" }}\nf: k=" + ct1 + "\n")
	got := FindAll(content, ct1)
	// a, b, e (template) and f (after '=') count; c and d are inside longer tokens.
	if len(got) != 4 {
		t.Fatalf("occurrences = %d (%v), want 4", len(got), got)
	}
	line, col := LineOf(content, got[1])
	if line != 2 || col != 5 {
		t.Errorf("second occurrence at %d:%d", line, col)
	}
	out := ReplaceAt(content, got, len(ct1), newCT)
	if strings.Count(string(out), newCT) != 4 || strings.Count(string(out), ct1) != 2 {
		t.Errorf("replace result wrong:\n%s", out)
	}
	if FindAll(content, "") != nil || len(FindAll([]byte("short"), ct1)) != 0 {
		t.Error("empty/short search should find nothing")
	}
}

func TestBlobSHAMatchesGit(t *testing.T) {
	// `printf 'hello\n' | git hash-object --stdin`
	if got := BlobSHA([]byte("hello\n")); got != "ce013625030ba8dba906f756967f9e9ca394464a" {
		t.Errorf("BlobSHA = %s", got)
	}
}

func tarball(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	write := func(name string, typ byte, body string) {
		if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: typ, Size: int64(len(body)), Mode: 0o644}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	write("owner-repo-abc123/", tar.TypeDir, "")
	for name, body := range files {
		write("owner-repo-abc123/"+name, tar.TypeReg, body)
	}
	write("owner-repo-abc123/link", tar.TypeSymlink, "")
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

func TestScanTarball(t *testing.T) {
	archive := tarball(t, map[string]string{
		"k8s/secret.yaml":     "encryptedData:\n  password: " + ct1 + "\n",
		"helm/values.yaml":    "sealed:\n  token: \"" + ct2 + "\"\n",
		"README.md":           "nothing here\n",
		"bin/blob":            "\x00\x01" + ct1,
		"big.txt":             strings.Repeat("a", 2000) + ct1,
		"deep/dir/copy.json":  `{"password": "` + ct1 + `"}`,
		"node_modules/x.json": "{}",
	})
	res, err := ScanTarball(bytes.NewReader(archive), []string{ct1, ct2}, ScanLimits{MaxFileBytes: 1000, MaxTotalBytes: 1 << 20, MaxFiles: 100})
	if err != nil {
		t.Fatal(err)
	}
	paths := []string{}
	for _, h := range res.Hits {
		paths = append(paths, h.Path)
	}
	if strings.Join(paths, ",") != "deep/dir/copy.json,helm/values.yaml,k8s/secret.yaml" {
		t.Fatalf("hits = %v", paths)
	}
	if res.Skipped != 2 { // binary + over the size limit
		t.Errorf("skipped = %d, want 2", res.Skipped)
	}
	for _, h := range res.Hits {
		if h.BlobSHA != BlobSHA(h.Content) {
			t.Errorf("%s blob sha mismatch", h.Path)
		}
	}

	res, err = ScanTarball(bytes.NewReader(archive), []string{ct1}, ScanLimits{MaxFileBytes: 1000, MaxTotalBytes: 100, MaxFiles: 100})
	if !errors.Is(err, ErrScanTruncated) || !res.Truncated {
		t.Errorf("total limit: err=%v truncated=%v", err, res.Truncated)
	}
	if _, err := ScanTarball(strings.NewReader("not gzip"), []string{ct1}, DefaultScanLimits); err == nil {
		t.Error("garbage archive accepted")
	}
}

func insertAfterFirst(t *testing.T, content, anchor, key string) (string, error) {
	t.Helper()
	offs := FindAll([]byte(content), anchor)
	if len(offs) == 0 {
		t.Fatal("anchor not found")
	}
	out, err := InsertKeyNextTo([]byte(content), offs[0], anchor, key, newCT)
	return string(out), err
}

func TestInsertKeyNextToYAML(t *testing.T) {
	doc := `# managed by hand
apiVersion: bitnami.com/v1alpha1
kind: SealedSecret
metadata:
  name: db
  namespace: shop
spec:
  encryptedData:
    password: ` + ct1 + `  # rotated in March
    username: "` + ct2 + `"
  template:
    metadata:
      name: db
---
apiVersion: v1
kind: Service
`
	// sorted siblings: alphabetical position, indentation and quoting kept
	got, err := insertAfterFirst(t, doc, ct2, "vault")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "    username: \""+ct2+"\"\n    vault: \""+newCT+"\"\n  template:") {
		t.Errorf("appended entry wrong:\n%s", got)
	}
	got2, err := insertAfterFirst(t, doc, ct1, "host")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got2, "  encryptedData:\n    host: "+newCT+"\n    password: "+ct1+"  # rotated in March\n") {
		t.Errorf("sorted insert wrong:\n%s", got2)
	}
	// everything else untouched
	if strings.Replace(got2, "    host: "+newCT+"\n", "", 1) != doc {
		t.Error("insert changed more than the new line")
	}
	// numeric-looking and boolean-looking keys get quoted
	got3, err := insertAfterFirst(t, doc, ct2, "true")
	if err != nil || !strings.Contains(got3, "    \"true\": \""+newCT+"\"\n    username:") {
		t.Errorf("special key not quoted (%v):\n%s", err, got3)
	}
	// duplicate key refused
	if _, err := insertAfterFirst(t, doc, ct2, "password"); !errors.Is(err, ErrUnsafeInsert) {
		t.Errorf("duplicate key err = %v", err)
	}
}

func TestInsertKeyNextToCRLFAndNoTrailingNewline(t *testing.T) {
	doc := "kind: SealedSecret\r\nspec:\r\n  encryptedData:\r\n    a: " + ct1 + "\r\n  template: {}\r\n"
	got, err := insertAfterFirst(t, doc, ct1, "b")
	if err != nil {
		t.Fatal(err)
	}
	if got != "kind: SealedSecret\r\nspec:\r\n  encryptedData:\r\n    a: "+ct1+"\r\n    b: "+newCT+"\r\n  template: {}\r\n" {
		t.Errorf("CRLF result:\n%q", got)
	}
	tail := "spec:\n  encryptedData:\n    a: " + ct1
	got, err = insertAfterFirst(t, tail, ct1, "b")
	if err != nil || got != tail+"\n    b: "+newCT {
		t.Errorf("no-trailing-newline result %q, %v", got, err)
	}
}

func TestInsertKeyNextToJSON(t *testing.T) {
	doc := "{\n  \"spec\": {\n    \"encryptedData\": {\n      \"a\": \"" + ct1 + "\",\n      \"c\": \"" + ct2 + "\"\n    }\n  }\n}\n"
	got, err := insertAfterFirst(t, doc, ct2, "d")
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"spec\": {\n    \"encryptedData\": {\n      \"a\": \"" + ct1 + "\",\n      \"c\": \"" + ct2 + "\",\n      \"d\": \"" + newCT + "\"\n    }\n  }\n}\n"
	if got != want {
		t.Errorf("JSON append:\n%s\nwant\n%s", got, want)
	}
	got, err = insertAfterFirst(t, doc, ct1, "b")
	if err != nil {
		t.Fatal(err)
	}
	want = "{\n  \"spec\": {\n    \"encryptedData\": {\n      \"a\": \"" + ct1 + "\",\n      \"b\": \"" + newCT + "\",\n      \"c\": \"" + ct2 + "\"\n    }\n  }\n}\n"
	if got != want {
		t.Errorf("JSON middle:\n%s\nwant\n%s", got, want)
	}
}

func TestInsertKeyNextToRefusesUnsafeFiles(t *testing.T) {
	for name, doc := range map[string]string{
		"values file, not encryptedData": "sealed:\n  token: " + ct1 + "\n",
		"helm template":                  "spec:\n  encryptedData:\n    {{ .Values.k }}: " + ct1 + "\n",
		"flow style":                     "spec:\n  encryptedData: {a: " + ct1 + "}\n",
		"folded value":                   "spec:\n  encryptedData:\n    a: >-\n      " + ct1 + "\n",
		"multi line plain":               "spec:\n  encryptedData:\n    a: " + ct1 + "\n      continued\n",
		"compact json":                   `{"spec":{"encryptedData":{"a":"` + ct1 + `"}}}`,
		"stringData":                     "stringData:\n  a: " + ct1 + "\n",
	} {
		if _, err := insertAfterFirst(t, doc, ct1, "new"); !errors.Is(err, ErrUnsafeInsert) {
			t.Errorf("%s: err = %v, want ErrUnsafeInsert", name, err)
		}
	}
	if _, err := InsertKeyNextTo([]byte("a: b\n"), 0, ct1, "k", newCT); !errors.Is(err, ErrUnsafeInsert) {
		t.Errorf("moved anchor err = %v", err)
	}
	if _, err := insertAfterFirst(t, "spec:\n  encryptedData:\n    a: "+ct1+"\n", ct1, "bad key"); err == nil {
		t.Error("invalid key accepted")
	}
}

func TestInsertKeyIntoSealedSecretByName(t *testing.T) {
	doc := `apiVersion: bitnami.com/v1alpha1
kind: SealedSecret
metadata:
  name: other
  namespace: shop
spec:
  encryptedData:
    x: ` + ct2 + `
---
apiVersion: bitnami.com/v1alpha1
kind: SealedSecret
metadata:
  name: db
  namespace: shop
spec:
  encryptedData:
    password: '` + ct1 + `'
`
	got, err := InsertKeyIntoSealedSecret([]byte(doc), "db", "shop", "username", newCT)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != doc+"    username: '"+newCT+"'\n" {
		t.Errorf("result:\n%s", got)
	}
	for _, tc := range []struct{ name, ns string }{{"missing", "shop"}, {"db", "other-ns"}} {
		if _, err := InsertKeyIntoSealedSecret([]byte(doc), tc.name, tc.ns, "k", newCT); !errors.Is(err, ErrUnsafeInsert) {
			t.Errorf("%v: err = %v", tc, err)
		}
	}
	if _, err := InsertKeyIntoSealedSecret([]byte("spec: {{ nope"), "db", "shop", "k", newCT); !errors.Is(err, ErrUnsafeInsert) {
		t.Errorf("template err = %v", err)
	}
	twice := doc + "---\n" + doc[strings.Index(doc, "apiVersion: bitnami.com/v1alpha1\nkind: SealedSecret\nmetadata:\n  name: db"):]
	if _, err := InsertKeyIntoSealedSecret([]byte(twice), "db", "shop", "k", newCT); !errors.Is(err, ErrUnsafeInsert) {
		t.Errorf("duplicate doc err = %v", err)
	}
	flow := "kind: SealedSecret\nmetadata: {name: db}\nspec:\n  encryptedData: {}\n"
	if _, err := InsertKeyIntoSealedSecret([]byte(flow), "db", "", "k", newCT); !errors.Is(err, ErrUnsafeInsert) {
		t.Errorf("empty mapping err = %v", err)
	}
}
