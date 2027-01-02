package sealedsecrets_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/zkingboos/verto/internal/sealedsecrets"
	"github.com/zkingboos/verto/internal/sealedsecrets/fakegithub"
)

const (
	ctPassword = "AgBy3i4OJSWKabcdefghijklmnopqrstuvwxyz0123456789+/AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=="
	ctUser     = "AgCzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz"
	ctNew      = "AgBNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEWNEW"
)

type staticToken string

func (s staticToken) Token(context.Context, string) (string, error) { return string(s), nil }

func live() sealedsecrets.Live {
	return sealedsecrets.Live{
		Name: "db", Namespace: "shop", Scope: sealedsecrets.ScopeStrict,
		Keys: map[string]string{"password": ctPassword, "username": ctUser},
	}
}

func newService(gh *fakegithub.Server) *sealedsecrets.Service {
	return &sealedsecrets.Service{GH: sealedsecrets.NewGitHub(gh.URL, staticToken("t"))}
}

func secretYAML() string {
	return "apiVersion: bitnami.com/v1alpha1\nkind: SealedSecret\nmetadata:\n  name: db\n  namespace: shop\nspec:\n  encryptedData:\n    password: " + ctPassword + "\n    username: " + ctUser + "\n"
}

// Any layout: plain manifest, multi-document file, JSON, a Helm values file
// and a Jinja template all hold the same ciphertext, and only that string changes.
func TestUpdateReplacesOnlyTheCiphertextInAnyLayout(t *testing.T) {
	layouts := map[string]string{
		"k8s/secret.yaml":        "# sealed by hand\n" + secretYAML(),
		"base/multi.yaml":        "apiVersion: v1\nkind: Service\nmetadata:\n  name: api\n---\n" + secretYAML() + "---\nkind: ConfigMap\n",
		"charts/app/values.yml":  "db:\n  sealedPassword: \"" + ctPassword + "\"   # rotate yearly\n",
		"ansible/secret.yaml.j2": "spec:\n  encryptedData:\n    password: '{{ sealed_prefix }}'\n    x: " + ctPassword + "\n",
		"json/secret.json":       "{\r\n  \"spec\": {\"encryptedData\": {\"password\": \"" + ctPassword + "\"}}\r\n}\r\n",
	}
	for path, content := range layouts {
		t.Run(path, func(t *testing.T) {
			gh := fakegithub.New()
			defer gh.Close()
			gh.AddRepo("acme/infra", map[string]string{path: content, "README.md": "hello\n"})
			svc := newService(gh)

			plans := svc.Plan(context.Background(), live(), "password", []string{"acme/infra"})
			if len(plans) != 1 || plans[0].Error != "" || len(plans[0].Matches) != 1 || plans[0].Matches[0].Path != path {
				t.Fatalf("plan = %+v", plans)
			}
			m := plans[0].Matches[0]
			res, err := svc.Apply(context.Background(), sealedsecrets.ApplyInput{
				Live: live(), Key: "password", Ciphertext: ctNew, Repo: "acme/infra",
				Targets: []sealedsecrets.Target{{Path: m.Path, BlobSHA: m.BlobSHA}},
				Actor:   "ana", Environment: "staging", CertFingerprint: strings.Repeat("ab", 32),
			})
			if err != nil {
				t.Fatal(err)
			}
			if res.Operation != sealedsecrets.OpUpdate || res.PR.Number != 1 || !strings.HasPrefix(res.Branch, "verto/sealedsecret-db-password-") {
				t.Fatalf("result = %+v", res)
			}
			// Only the ciphertext changed; formatting, comments and line endings are intact.
			want := strings.Replace(content, ctPassword, ctNew, -1)
			got, ok := gh.Branch("acme/infra", res.Branch)
			if !ok || got[path] != want {
				t.Fatalf("branch content:\n%q\nwant\n%q", got[path], want)
			}
			if !strings.Contains(got[path], ctUser) && strings.Contains(content, ctUser) {
				t.Error("another key was damaged")
			}
			// The default branch is untouched and no write ever targeted it.
			if gh.Files("acme/infra")[path] != content {
				t.Error("default branch content changed")
			}
			for _, w := range gh.WritesTo() {
				if w.Branch == "main" {
					t.Errorf("write to the default branch: %+v", w)
				}
			}
			pr, _ := gh.PullRequest("acme/infra", res.PR.Number)
			if pr.Base != "main" || pr.Head != res.Branch || !strings.Contains(pr.Body, "Verto never saw the value") ||
				!strings.Contains(pr.Body, "`shop/db`") || strings.Contains(pr.Body, ctNew) {
				t.Errorf("pr = %+v", pr)
			}
		})
	}
}

func TestUpdateRefusesWhenCiphertextIsNotInTheRepository(t *testing.T) {
	gh := fakegithub.New()
	defer gh.Close()
	gh.AddRepo("acme/infra", map[string]string{"k8s/secret.yaml": "kind: SealedSecret\nspec:\n  encryptedData:\n    password: AgOLDOLDOLD\n"})
	svc := newService(gh)
	plans := svc.Plan(context.Background(), live(), "password", []string{"acme/infra"})
	if len(plans[0].Matches) != 0 || plans[0].Error != "" {
		t.Fatalf("plan = %+v", plans[0])
	}
	_, err := svc.Apply(context.Background(), sealedsecrets.ApplyInput{
		Live: live(), Key: "password", Ciphertext: ctNew, Repo: "acme/infra",
		Targets: []sealedsecrets.Target{{Path: "k8s/secret.yaml"}},
	})
	var ref *sealedsecrets.Refusal
	if !errors.As(err, &ref) || ref.Code != sealedsecrets.CodeNotFound {
		t.Fatalf("err = %v", err)
	}
	if len(gh.Branches("acme/infra")) != 1 || len(gh.WritesTo()) != 0 {
		t.Errorf("a refused change must not touch GitHub: branches=%v writes=%v", gh.Branches("acme/infra"), gh.WritesTo())
	}
}

func TestAmbiguousCiphertextListsEveryOccurrenceAndReplacesTheChosenOnes(t *testing.T) {
	gh := fakegithub.New()
	defer gh.Close()
	gh.AddRepo("acme/infra", map[string]string{
		"overlays/a/secret.yaml": secretYAML(),
		"overlays/b/secret.yaml": secretYAML(),
		"docs/example.md":        "password: " + ctPassword + "\n",
	})
	svc := newService(gh)
	plans := svc.Plan(context.Background(), live(), "password", []string{"acme/infra"})
	if len(plans[0].Matches) != 3 {
		t.Fatalf("matches = %+v", plans[0].Matches)
	}
	for _, m := range plans[0].Matches {
		if len(m.Lines) == 0 || m.BlobSHA == "" {
			t.Errorf("match without lines/sha: %+v", m)
		}
	}
	var targets []sealedsecrets.Target
	for _, m := range plans[0].Matches {
		if strings.HasPrefix(m.Path, "overlays/") {
			targets = append(targets, sealedsecrets.Target{Path: m.Path, BlobSHA: m.BlobSHA})
		}
	}
	res, err := svc.Apply(context.Background(), sealedsecrets.ApplyInput{
		Live: live(), Key: "password", Ciphertext: ctNew, Repo: "acme/infra", Targets: targets,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Files) != 2 {
		t.Fatalf("files = %+v", res.Files)
	}
	got, _ := gh.Branch("acme/infra", res.Branch)
	if strings.Contains(got["overlays/a/secret.yaml"], ctPassword) || strings.Contains(got["overlays/b/secret.yaml"], ctPassword) {
		t.Error("chosen occurrences not replaced")
	}
	if got["docs/example.md"] != "password: "+ctPassword+"\n" {
		t.Error("an occurrence that was not chosen was changed")
	}
	pr, _ := gh.PullRequest("acme/infra", res.PR.Number)
	for _, f := range res.Files {
		if !strings.Contains(pr.Body, f.Path) {
			t.Errorf("pr body does not list %s", f.Path)
		}
	}
}

func TestChangedFileFailsTheRequest(t *testing.T) {
	gh := fakegithub.New()
	defer gh.Close()
	gh.AddRepo("acme/infra", map[string]string{"s.yaml": secretYAML()})
	svc := newService(gh)
	plans := svc.Plan(context.Background(), live(), "password", []string{"acme/infra"})
	m := plans[0].Matches[0]
	// Someone pushes to the file after it was searched.
	gh.Commit("acme/infra", map[string]string{"s.yaml": secretYAML() + "# touched\n"})
	_, err := svc.Apply(context.Background(), sealedsecrets.ApplyInput{
		Live: live(), Key: "password", Ciphertext: ctNew, Repo: "acme/infra",
		Targets: []sealedsecrets.Target{{Path: m.Path, BlobSHA: m.BlobSHA}},
	})
	var ref *sealedsecrets.Refusal
	if !errors.As(err, &ref) || ref.Code != sealedsecrets.CodeFileChanged {
		t.Fatalf("err = %v", err)
	}
	if len(gh.Branches("acme/infra")) != 1 {
		t.Error("a branch was left behind")
	}
}

func TestNoWritePermissionLeavesNothingBehind(t *testing.T) {
	gh := fakegithub.New()
	defer gh.Close()
	gh.AddRepo("acme/infra", map[string]string{"s.yaml": secretYAML()})
	gh.ReadOnly = true
	svc := newService(gh)
	plans := svc.Plan(context.Background(), live(), "password", []string{"acme/infra"})
	m := plans[0].Matches[0]
	_, err := svc.Apply(context.Background(), sealedsecrets.ApplyInput{
		Live: live(), Key: "password", Ciphertext: ctNew, Repo: "acme/infra",
		Targets: []sealedsecrets.Target{{Path: m.Path, BlobSHA: m.BlobSHA}},
	})
	if !errors.Is(err, sealedsecrets.ErrWritePermission) {
		t.Fatalf("err = %v", err)
	}
	if len(gh.Branches("acme/infra")) != 1 {
		t.Error("branch created despite the failure")
	}
}

func TestAddKeyInsertsWhenSafeAndRefusesOtherwise(t *testing.T) {
	gh := fakegithub.New()
	defer gh.Close()
	gh.AddRepo("acme/infra", map[string]string{
		"k8s/secret.yaml": secretYAML(),
		"helm/values.yml": "sealed:\n  password: " + ctPassword + "\n",
	})
	svc := newService(gh)
	plans := svc.Plan(context.Background(), live(), "token", []string{"acme/infra"})
	if len(plans[0].Matches) != 2 {
		t.Fatalf("matches = %+v", plans[0].Matches)
	}
	in := sealedsecrets.ApplyInput{Live: live(), Key: "token", Ciphertext: ctNew, Repo: "acme/infra"}

	// The manifest: the key is added next to its siblings.
	in.Targets = []sealedsecrets.Target{{Path: "k8s/secret.yaml"}}
	res, err := svc.Apply(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := gh.Branch("acme/infra", res.Branch)
	want := "    password: " + ctPassword + "\n    token: " + ctNew + "\n    username: " + ctUser + "\n"
	if !strings.Contains(got["k8s/secret.yaml"], want) || res.Operation != sealedsecrets.OpAdd {
		t.Errorf("manifest:\n%s", got["k8s/secret.yaml"])
	}

	// A values file is not a manifest: refuse instead of guessing.
	in.Targets = []sealedsecrets.Target{{Path: "helm/values.yml"}}
	_, err = svc.Apply(context.Background(), in)
	var ref *sealedsecrets.Refusal
	if !errors.As(err, &ref) || ref.Code != sealedsecrets.CodeUnsafeInsert {
		t.Fatalf("err = %v", err)
	}
	if n := len(gh.Branches("acme/infra")); n != 2 { // main + the first PR only
		t.Errorf("branches = %v", gh.Branches("acme/infra"))
	}
}

func TestAddKeyToAFileTheOperatorPicksWithoutAnAnchor(t *testing.T) {
	gh := fakegithub.New()
	defer gh.Close()
	file := "kind: SealedSecret\nmetadata:\n  name: db\n  namespace: shop\nspec:\n  encryptedData:\n    old: AgOLD\n"
	gh.AddRepo("acme/infra", map[string]string{"anywhere/db.yaml": file})
	svc := newService(gh)
	l := live()
	in := sealedsecrets.ApplyInput{Live: l, Key: "token", Ciphertext: ctNew, Repo: "acme/infra", Targets: []sealedsecrets.Target{{Path: "anywhere/db.yaml"}}}
	res, err := svc.Apply(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := gh.Branch("acme/infra", res.Branch)
	if got["anywhere/db.yaml"] != file+"    token: "+ctNew+"\n" {
		t.Errorf("file:\n%s", got["anywhere/db.yaml"])
	}
}

func TestPlanReportsUnreadableReposWithoutHidingOthers(t *testing.T) {
	gh := fakegithub.New()
	defer gh.Close()
	gh.AddRepo("acme/infra", map[string]string{"s.yaml": secretYAML()})
	svc := newService(gh)
	plans := svc.Plan(context.Background(), live(), "password", []string{"acme/missing", "acme/infra", "not a repo"})
	if plans[0].Error == "" || plans[1].Error != "" || len(plans[1].Matches) != 1 || plans[2].Error == "" {
		t.Fatalf("plans = %+v", plans)
	}
}

func TestRejectsBadInput(t *testing.T) {
	gh := fakegithub.New()
	defer gh.Close()
	gh.AddRepo("acme/infra", map[string]string{"s.yaml": secretYAML()})
	svc := newService(gh)
	for name, in := range map[string]sealedsecrets.ApplyInput{
		"no targets":        {Live: live(), Key: "password", Ciphertext: ctNew, Repo: "acme/infra"},
		"bad repo":          {Live: live(), Key: "password", Ciphertext: ctNew, Repo: "../x", Targets: []sealedsecrets.Target{{Path: "s.yaml"}}},
		"dot repo owner":    {Live: live(), Key: "password", Ciphertext: ctNew, Repo: "./infra", Targets: []sealedsecrets.Target{{Path: "s.yaml"}}},
		"dot repo name":     {Live: live(), Key: "password", Ciphertext: ctNew, Repo: "acme/.", Targets: []sealedsecrets.Target{{Path: "s.yaml"}}},
		"dot dot repo":      {Live: live(), Key: "password", Ciphertext: ctNew, Repo: "./.", Targets: []sealedsecrets.Target{{Path: "s.yaml"}}},
		"path traversal":    {Live: live(), Key: "password", Ciphertext: ctNew, Repo: "acme/infra", Targets: []sealedsecrets.Target{{Path: "../etc/passwd"}}},
		"bare dotdot":       {Live: live(), Key: "password", Ciphertext: ctNew, Repo: "acme/infra", Targets: []sealedsecrets.Target{{Path: ".."}}},
		"nested dotdot":     {Live: live(), Key: "password", Ciphertext: ctNew, Repo: "acme/infra", Targets: []sealedsecrets.Target{{Path: "a/../.."}}},
		"mid dotdot":        {Live: live(), Key: "password", Ciphertext: ctNew, Repo: "acme/infra", Targets: []sealedsecrets.Target{{Path: "k8s/../secret.yaml"}}},
		"leading slash":     {Live: live(), Key: "password", Ciphertext: ctNew, Repo: "acme/infra", Targets: []sealedsecrets.Target{{Path: "/k8s/secret.yaml"}}},
		"leading doublesl":  {Live: live(), Key: "password", Ciphertext: ctNew, Repo: "acme/infra", Targets: []sealedsecrets.Target{{Path: "//k8s/secret.yaml"}}},
		"leading triplesl":  {Live: live(), Key: "password", Ciphertext: ctNew, Repo: "acme/infra", Targets: []sealedsecrets.Target{{Path: "///../etc/passwd"}}},
		"backslash path":    {Live: live(), Key: "password", Ciphertext: ctNew, Repo: "acme/infra", Targets: []sealedsecrets.Target{{Path: `k8s\secret.yaml`}}},
		"null byte path":    {Live: live(), Key: "password", Ciphertext: ctNew, Repo: "acme/infra", Targets: []sealedsecrets.Target{{Path: "k8s/\x00secret.yaml"}}},
		"empty path":        {Live: live(), Key: "password", Ciphertext: ctNew, Repo: "acme/infra", Targets: []sealedsecrets.Target{{Path: ""}}},
		"dot path":          {Live: live(), Key: "password", Ciphertext: ctNew, Repo: "acme/infra", Targets: []sealedsecrets.Target{{Path: "."}}},
		"duplicate path":    {Live: live(), Key: "password", Ciphertext: ctNew, Repo: "acme/infra", Targets: []sealedsecrets.Target{{Path: "s.yaml"}, {Path: "./s.yaml"}}},
		"empty ciphertext":  {Live: live(), Key: "password", Ciphertext: "", Repo: "acme/infra", Targets: []sealedsecrets.Target{{Path: "s.yaml"}}},
		"invalid key":       {Live: live(), Key: "bad key", Ciphertext: ctNew, Repo: "acme/infra", Targets: []sealedsecrets.Target{{Path: "s.yaml"}}},
		"invalid live name": {Live: sealedsecrets.Live{Name: "BAD", Namespace: "shop", Keys: map[string]string{"password": "ct"}}, Key: "password", Ciphertext: ctNew, Repo: "acme/infra", Targets: []sealedsecrets.Target{{Path: "s.yaml"}}},
		"invalid namespace": {Live: sealedsecrets.Live{Name: "db", Namespace: "BAD", Keys: map[string]string{"password": "ct"}}, Key: "password", Ciphertext: ctNew, Repo: "acme/infra", Targets: []sealedsecrets.Target{{Path: "s.yaml"}}},
	} {
		if _, err := svc.Apply(context.Background(), in); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if len(gh.WritesTo()) != 0 {
		t.Errorf("writes = %v", gh.WritesTo())
	}
}
