package sealedsecrets_test

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zkingboos/verto/internal/sealedsecrets"
)

// TestRealControllerAcceptsVertoSealedValues proves the sealing format
// against a real Bitnami sealed-secrets controller: values sealed by this
// package AND by the browser code (frontend/src/lib/seal.js, run with Bun)
// are unsealed into the right Secret for every scope, a value sealed for a
// different name is rejected, and changing or adding a key reaches the
// Secret. It needs a throwaway cluster running the controller, so it only
// runs when VERTO_E2E_KUBECONFIG and VERTO_E2E_CERT_FILE are set (see
// scripts/sealedsecrets-e2e.sh).
func TestRealControllerAcceptsVertoSealedValues(t *testing.T) {
	kubeconfig := os.Getenv("VERTO_E2E_KUBECONFIG")
	certFile := os.Getenv("VERTO_E2E_CERT_FILE")
	if kubeconfig == "" || certFile == "" {
		t.Skip("set VERTO_E2E_KUBECONFIG and VERTO_E2E_CERT_FILE to run against a real sealed-secrets controller")
	}
	certPEM, err := os.ReadFile(certFile)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := sealedsecrets.ParseCert(certPEM)
	if err != nil {
		t.Fatal(err)
	}
	spki := base64.StdEncoding.EncodeToString(cert.SPKI)
	bun, _ := exec.LookPath("bun")

	kubectl := func(stdin string, args ...string) (string, error) {
		cmd := exec.Command("kubectl", append([]string{"--kubeconfig", kubeconfig}, args...)...)
		if stdin != "" {
			cmd.Stdin = strings.NewReader(stdin)
		}
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		err := cmd.Run()
		return strings.TrimSpace(out.String()), err
	}
	jsSeal := func(label, plaintext string) string {
		t.Helper()
		script := filepath.Join(t.TempDir(), "seal.mjs")
		src := fmt.Sprintf(`import { sealValue } from %q;
console.log(await sealValue({ spki: process.argv[2], label: process.argv[3], plaintext: process.argv[4] }));`,
			mustAbs(t, "../../frontend/src/lib/seal.js"))
		if err := os.WriteFile(script, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command(bun, script, spki, label, plaintext).CombinedOutput()
		if err != nil {
			t.Fatalf("browser sealing: %v\n%s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	manifest := func(name, ns string, scope sealedsecrets.Scope, data map[string]string) string {
		var b strings.Builder
		b.WriteString("apiVersion: bitnami.com/v1alpha1\nkind: SealedSecret\nmetadata:\n  name: " + name + "\n  namespace: " + ns + "\n")
		switch scope {
		case sealedsecrets.ScopeClusterWide:
			b.WriteString("  annotations:\n    " + sealedsecrets.AnnotationClusterWide + ": \"true\"\n")
		case sealedsecrets.ScopeNamespaceWide:
			b.WriteString("  annotations:\n    " + sealedsecrets.AnnotationNamespaceWide + ": \"true\"\n")
		}
		b.WriteString("spec:\n  encryptedData:\n")
		for k, v := range data {
			b.WriteString("    " + k + ": " + v + "\n")
		}
		b.WriteString("  template:\n    metadata:\n      name: " + name + "\n")
		return b.String()
	}
	secretValue := func(ns, name, key string) (string, bool) {
		out, err := kubectl("", "get", "secret", "-n", ns, name, "-o", "jsonpath={.data."+strings.ReplaceAll(key, ".", "\\.")+"}")
		if err != nil || out == "" {
			return "", false
		}
		raw, _ := base64.StdEncoding.DecodeString(out)
		return string(raw), true
	}
	waitValue := func(ns, name, key, want string) {
		t.Helper()
		var got string
		for i := 0; i < 40; i++ {
			if v, ok := secretValue(ns, name, key); ok {
				got = v
				if v == want {
					return
				}
			}
			time.Sleep(500 * time.Millisecond)
		}
		status, _ := kubectl("", "get", "sealedsecret", "-n", ns, name, "-o", "jsonpath={.status.conditions}")
		t.Fatalf("secret %s/%s key %s = %q, want %q (SealedSecret status: %s)", ns, name, key, got, want, status)
	}

	suffix := make([]byte, 3)
	_, _ = rand.Read(suffix)
	ns := "verto-e2e-" + hex.EncodeToString(suffix)
	if out, err := kubectl("", "create", "namespace", ns); err != nil {
		t.Fatalf("create namespace: %v %s", err, out)
	}
	t.Cleanup(func() { _, _ = kubectl("", "delete", "namespace", ns, "--wait=false") })

	for _, scope := range []sealedsecrets.Scope{sealedsecrets.ScopeStrict, sealedsecrets.ScopeNamespaceWide, sealedsecrets.ScopeClusterWide} {
		name := "db-" + strings.ReplaceAll(string(scope), "-", "")
		label := string(sealedsecrets.Label(scope, ns, name))
		for _, sealer := range []string{"go", "browser"} {
			if sealer == "browser" && bun == "" {
				t.Log("bun not found: skipping browser sealing")
				continue
			}
			sname := name + "-" + sealer
			slabel := string(sealedsecrets.Label(scope, ns, sname))
			seal := func(v string) string {
				if sealer == "go" {
					ct, err := sealedsecrets.Seal(nil, cert.Public, []byte(v), []byte(slabel))
					if err != nil {
						t.Fatal(err)
					}
					return ct
				}
				return jsSeal(slabel, v)
			}
			t.Run(string(scope)+"/"+sealer, func(t *testing.T) {
				first := "s3cr\net ünï ✓ " + sealer
				ct1 := seal(first)
				if err := sealedsecrets.ValidateCiphertext(ct1, cert.Public); err != nil {
					t.Fatalf("validator rejects a value the controller will accept: %v", err)
				}
				if out, err := kubectl(manifest(sname, ns, scope, map[string]string{"password": ct1}), "apply", "-f", "-"); err != nil {
					t.Fatalf("apply: %v %s", err, out)
				}
				waitValue(ns, sname, "password", first)

				// Change the key: a new ciphertext replaces the old string.
				second := "rotated-" + sealer
				ct2 := seal(second)
				if out, err := kubectl(manifest(sname, ns, scope, map[string]string{"password": ct2}), "apply", "-f", "-"); err != nil {
					t.Fatalf("apply update: %v %s", err, out)
				}
				waitValue(ns, sname, "password", second)

				// Add a key: the existing one keeps its ciphertext.
				ct3 := seal("added-" + sealer)
				if out, err := kubectl(manifest(sname, ns, scope, map[string]string{"password": ct2, "token": ct3}), "apply", "-f", "-"); err != nil {
					t.Fatalf("apply add: %v %s", err, out)
				}
				waitValue(ns, sname, "token", "added-"+sealer)
				waitValue(ns, sname, "password", second)
				_ = label
			})
		}
	}

	t.Run("a value sealed for another name is rejected", func(t *testing.T) {
		wrong, err := sealedsecrets.Seal(nil, cert.Public, []byte("nope"), sealedsecrets.Label(sealedsecrets.ScopeStrict, ns, "someone-else"))
		if err != nil {
			t.Fatal(err)
		}
		if out, err := kubectl(manifest("mismatch", ns, sealedsecrets.ScopeStrict, map[string]string{"password": wrong}), "apply", "-f", "-"); err != nil {
			t.Fatalf("apply: %v %s", err, out)
		}
		time.Sleep(4 * time.Second)
		if v, ok := secretValue(ns, "mismatch", "password"); ok {
			t.Fatalf("the controller unsealed a value bound to another name: %q", v)
		}
		synced, _ := kubectl("", "get", "sealedsecret", "-n", ns, "mismatch", "-o", `jsonpath={.status.conditions[?(@.type=="Synced")].status}`)
		if synced == "True" {
			t.Errorf("Synced = %s for a value the controller cannot open", synced)
		}
	})
}

func mustAbs(t *testing.T, rel string) string {
	t.Helper()
	abs, err := filepath.Abs(rel)
	if err != nil {
		t.Fatal(err)
	}
	return abs
}
