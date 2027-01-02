package sealedsecrets

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"sort"
	"strings"
)

// Live is the SealedSecret as it is in the cluster right now.
type Live struct {
	Name      string
	Namespace string
	Scope     Scope
	// Keys maps each key to its current ciphertext.
	Keys map[string]string
}

// Operation is what a change does to the key.
type Operation string

const (
	OpUpdate Operation = "update"
	OpAdd    Operation = "add"
)

// OperationFor decides update or add from the live keys.
func (l Live) OperationFor(key string) Operation {
	if _, ok := l.Keys[key]; ok {
		return OpUpdate
	}
	return OpAdd
}

// FileMatch is a repository file holding ciphertexts of the SealedSecret.
type FileMatch struct {
	Path    string   `json:"path"`
	BlobSHA string   `json:"blob_sha"`
	Lines   []int    `json:"lines"`
	Keys    []string `json:"keys"` // which live keys have their ciphertext here
}

// RepoPlan is what searching one repository found.
type RepoPlan struct {
	Repo          string `json:"repo"`
	Error         string `json:"error,omitempty"`
	DefaultBranch string `json:"default_branch,omitempty"`
	HeadSHA       string `json:"head_sha,omitempty"`
	// Matches: for an update, the files holding the key's current ciphertext;
	// for a new key, the files holding the SealedSecret's other keys.
	Matches []FileMatch `json:"matches"`
	// Skipped files were not searched (binary, too large, over the limits).
	Skipped   int  `json:"skipped"`
	Truncated bool `json:"truncated,omitempty"`
}

// Plan searches every allowed repository. A repository that cannot be read
// is reported in its own entry and never hides the others.
func (s *Service) Plan(ctx context.Context, live Live, key string, repos []string) []RepoPlan {
	var needles []string
	byNeedle := map[string][]string{}
	if op := live.OperationFor(key); op == OpUpdate {
		ct := live.Keys[key]
		needles = []string{ct}
		byNeedle[ct] = []string{key}
	} else {
		for k, ct := range live.Keys {
			needles = append(needles, ct)
			byNeedle[ct] = append(byNeedle[ct], k)
		}
	}
	sort.Strings(needles)
	out := make([]RepoPlan, 0, len(repos))
	for _, repo := range repos {
		rp := RepoPlan{Repo: repo, Matches: []FileMatch{}}
		if !ValidRepo(repo) {
			rp.Error = "invalid repository name"
			out = append(out, rp)
			continue
		}
		branch, err := s.GH.DefaultBranch(ctx, repo)
		if err != nil {
			rp.Error = err.Error()
			out = append(out, rp)
			continue
		}
		head, err := s.GH.BranchHead(ctx, repo, branch)
		if err != nil {
			rp.Error = err.Error()
			out = append(out, rp)
			continue
		}
		rp.DefaultBranch, rp.HeadSHA = branch, head
		if len(needles) == 0 {
			out = append(out, rp)
			continue
		}
		tgz, err := s.GH.Tarball(ctx, repo, head)
		if err != nil {
			rp.Error = err.Error()
			out = append(out, rp)
			continue
		}
		res, err := ScanTarball(tgz, needles, s.limits())
		_ = tgz.Close()
		if err != nil && !errors.Is(err, ErrScanTruncated) {
			rp.Error = err.Error()
			out = append(out, rp)
			continue
		}
		rp.Skipped, rp.Truncated = res.Skipped, res.Truncated
		for _, h := range res.Hits {
			m := FileMatch{Path: h.Path, BlobSHA: h.BlobSHA}
			keySet := map[string]bool{}
			for n, offs := range h.Offsets {
				for _, off := range offs {
					line, _ := LineOf(h.Content, off)
					m.Lines = append(m.Lines, line)
				}
				for _, k := range byNeedle[n] {
					keySet[k] = true
				}
			}
			sort.Ints(m.Lines)
			for k := range keySet {
				m.Keys = append(m.Keys, k)
			}
			sort.Strings(m.Keys)
			rp.Matches = append(rp.Matches, m)
		}
		out = append(out, rp)
	}
	return out
}

// Service finds ciphertexts and opens pull requests.
type Service struct {
	GH     *GitHub
	Limits ScanLimits
}

func (s *Service) limits() ScanLimits {
	if s.Limits.MaxFileBytes > 0 {
		return s.Limits
	}
	return DefaultScanLimits
}

// Target is a file the operator chose to change.
type Target struct {
	Path string `json:"path"`
	// BlobSHA is the file's version the operator saw; empty for a file the
	// operator named without a search hit.
	BlobSHA string `json:"blob_sha"`
}

// Refusal is a reason the change was not made that the operator can act on.
type Refusal struct {
	Code    string
	Message string
}

func (r *Refusal) Error() string { return r.Message }

// Refusal codes.
const (
	CodeFileChanged  = "file_changed"
	CodeNotFound     = "ciphertext_not_found"
	CodeUnsafeInsert = "unsafe_insert"
	CodeNoTargets    = "no_targets"
	CodeBadRequest   = "bad_request"
	CodeAuth         = "github_permission"
)

func refuse(code, format string, args ...any) error {
	return &Refusal{Code: code, Message: fmt.Sprintf(format, args...)}
}

// ApplyInput describes the change to open.
type ApplyInput struct {
	Live       Live
	Key        string
	Ciphertext string // the browser-sealed value
	Repo       string
	Targets    []Target
	// Actor and Environment only appear in the pull request text.
	Actor       string
	Environment string
	// CertFingerprint identifies the controller key the value was sealed for.
	CertFingerprint string
}

// FileChange is one file of the pull request.
type FileChange struct {
	Path  string `json:"path"`
	Lines []int  `json:"lines"`
}

// ApplyResult is the opened pull request.
type ApplyResult struct {
	Operation  Operation
	PR         PullRequest
	Branch     string
	BaseBranch string
	Files      []FileChange
}

// Fingerprint is the SHA-256 (hex) Verto records instead of the ciphertext.
func Fingerprint(ciphertext string) string {
	sum := sha256.Sum256([]byte(ciphertext))
	return hex.EncodeToString(sum[:])
}

var nonBranchChars = regexp.MustCompile(`[^a-z0-9]+`)

func branchName(secret, key string) string {
	slug := strings.Trim(nonBranchChars.ReplaceAllString(strings.ToLower(secret+"-"+key), "-"), "-")
	if len(slug) > 48 {
		slug = strings.Trim(slug[:48], "-")
	}
	b := make([]byte, 3)
	_, _ = io.ReadFull(rand.Reader, b)
	return "verto/sealedsecret-" + slug + "-" + hex.EncodeToString(b)
}

// cleanTargetPath validates and normalizes a repository-relative file path.
// It rejects leading slashes (including "//"), any ".." segment, backslashes,
// null bytes, and empty/root paths before any GitHub API lookup or write.
func cleanTargetPath(raw string) (string, error) {
	if raw == "" || strings.HasPrefix(raw, "/") || strings.ContainsRune(raw, '\\') || strings.ContainsRune(raw, 0) {
		return "", refuse(CodeBadRequest, "invalid file path %q", raw)
	}
	for _, seg := range strings.Split(raw, "/") {
		if seg == ".." {
			return "", refuse(CodeBadRequest, "invalid file path %q", raw)
		}
	}
	p := path.Clean(raw)
	if p == "." || p == ".." || p == "" || strings.HasPrefix(p, "../") || strings.HasPrefix(p, "/") {
		return "", refuse(CodeBadRequest, "invalid file path %q", raw)
	}
	return p, nil
}

// Apply re-reads every chosen file at the repository's current head, makes
// sure it is the version the operator saw, rewrites only the ciphertext (or
// inserts the new key where that is safe), then opens a pull request from a
// new branch. The default branch is never written to: if anything fails
// after the branch exists, the branch is removed again.
func (s *Service) Apply(ctx context.Context, in ApplyInput) (*ApplyResult, error) {
	if !ValidRepo(in.Repo) {
		return nil, refuse(CodeBadRequest, "invalid repository")
	}
	if err := ValidateObjectName(in.Live.Name); err != nil {
		return nil, refuse(CodeBadRequest, "%s", err.Error())
	}
	if err := ValidateNamespace(in.Live.Namespace); err != nil {
		return nil, refuse(CodeBadRequest, "%s", err.Error())
	}
	if err := ValidateKeyName(in.Key); err != nil {
		return nil, refuse(CodeBadRequest, "%s", err.Error())
	}
	if in.Ciphertext == "" {
		return nil, refuse(CodeBadRequest, "ciphertext is empty")
	}
	if len(in.Targets) == 0 {
		return nil, refuse(CodeNoTargets, "choose at least one file")
	}
	if len(in.Targets) > 20 {
		return nil, refuse(CodeBadRequest, "too many files selected")
	}
	op := in.Live.OperationFor(in.Key)
	base, err := s.GH.DefaultBranch(ctx, in.Repo)
	if err != nil {
		return nil, err
	}
	head, err := s.GH.BranchHead(ctx, in.Repo, base)
	if err != nil {
		return nil, err
	}

	type edit struct {
		path    string
		blobSHA string
		content []byte
		lines   []int
	}
	var edits []edit
	seen := map[string]bool{}
	for _, t := range in.Targets {
		p, err := cleanTargetPath(t.Path)
		if err != nil || seen[p] {
			return nil, refuse(CodeBadRequest, "invalid file path %q", t.Path)
		}
		seen[p] = true
		f, err := s.GH.GetFile(ctx, in.Repo, p, head)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return nil, refuse(CodeFileChanged, "%s no longer exists in %s: the repository changed, search again", p, in.Repo)
			}
			return nil, err
		}
		if t.BlobSHA != "" && t.BlobSHA != f.SHA {
			return nil, refuse(CodeFileChanged, "%s changed in %s since it was searched: search again", p, in.Repo)
		}
		var updated []byte
		var lines []int
		switch op {
		case OpUpdate:
			old := in.Live.Keys[in.Key]
			offs := FindAll(f.Content, old)
			if len(offs) == 0 {
				return nil, refuse(CodeNotFound, "the current ciphertext of %q is not in %s (the repository is out of sync with the cluster)", in.Key, p)
			}
			for _, off := range offs {
				l, _ := LineOf(f.Content, off)
				lines = append(lines, l)
			}
			updated = ReplaceAt(f.Content, offs, len(old), in.Ciphertext)
		default:
			updated, lines, err = insertNewKey(f.Content, in)
			if err != nil {
				return nil, err
			}
		}
		edits = append(edits, edit{p, f.SHA, updated, lines})
	}

	branch := branchName(in.Live.Name, in.Key)
	if err := s.GH.CreateBranch(ctx, in.Repo, branch, head); err != nil {
		return nil, err
	}
	cleanup := func() { _ = s.GH.DeleteBranch(context.WithoutCancel(ctx), in.Repo, branch) }

	verb := "Update"
	if op == OpAdd {
		verb = "Add"
	}
	msg := fmt.Sprintf("%s key %s of SealedSecret %s/%s", verb, in.Key, in.Live.Namespace, in.Live.Name)
	res := &ApplyResult{Operation: op, Branch: branch, BaseBranch: base}
	for _, e := range edits {
		if err := s.GH.PutFile(ctx, in.Repo, e.path, branch, msg, e.content, e.blobSHA); err != nil {
			cleanup()
			if errors.Is(err, ErrFileChanged) {
				return nil, refuse(CodeFileChanged, "%s changed in %s while the pull request was being prepared: try again", e.path, in.Repo)
			}
			return nil, err
		}
		res.Files = append(res.Files, FileChange{Path: e.path, Lines: e.lines})
	}
	pr, err := s.GH.CreatePullRequest(ctx, in.Repo, msg, branch, base, pullRequestBody(in, op, res.Files))
	if err != nil {
		cleanup()
		return nil, err
	}
	res.PR = pr
	return res, nil
}

// insertNewKey adds the key to a file: anchored on an existing ciphertext of
// the same SealedSecret when the file has one, otherwise by reading the file
// as YAML. It returns the lines (in the new file) of the added entry.
func insertNewKey(content []byte, in ApplyInput) ([]byte, []int, error) {
	var lastErr error
	keys := make([]string, 0, len(in.Live.Keys))
	for k := range in.Live.Keys {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		ct := in.Live.Keys[k]
		offs := FindAll(content, ct)
		if len(offs) != 1 {
			continue
		}
		out, err := InsertKeyNextTo(content, offs[0], ct, in.Key, in.Ciphertext)
		if err == nil {
			return out, linesOf(out, in.Ciphertext), nil
		}
		lastErr = err
	}
	out, err := InsertKeyIntoSealedSecret(content, in.Live.Name, in.Live.Namespace, in.Key, in.Ciphertext)
	if err == nil {
		return out, linesOf(out, in.Ciphertext), nil
	}
	if lastErr == nil {
		lastErr = err
	}
	if errors.Is(lastErr, ErrUnsafeInsert) {
		return nil, nil, refuse(CodeUnsafeInsert, "%v", lastErr)
	}
	return nil, nil, lastErr
}

func linesOf(content []byte, needle string) []int {
	var out []int
	for _, off := range FindAll(content, needle) {
		l, _ := LineOf(content, off)
		out = append(out, l)
	}
	return out
}

func pullRequestBody(in ApplyInput, op Operation, files []FileChange) string {
	var b strings.Builder
	what := "changes the value of"
	if op == OpAdd {
		what = "adds"
	}
	fmt.Fprintf(&b, "Verto %s key `%s` of the SealedSecret `%s/%s`", what, in.Key, in.Live.Namespace, in.Live.Name)
	if in.Environment != "" {
		fmt.Fprintf(&b, " (environment `%s`)", in.Environment)
	}
	b.WriteString(".\n\n")
	if in.Actor != "" {
		fmt.Fprintf(&b, "Requested by `%s` in Verto.\n\n", in.Actor)
	}
	b.WriteString("**Files**\n\n")
	for _, f := range files {
		ls := make([]string, 0, len(f.Lines))
		for _, l := range f.Lines {
			ls = append(ls, fmt.Sprint(l))
		}
		fmt.Fprintf(&b, "- `%s` (line %s)\n", sanitizeInlineCode(f.Path), strings.Join(ls, ", "))
	}
	fmt.Fprintf(&b, "\nScope: `%s`. Sealed in the requester's browser with the controller's public certificate", in.Live.Scope)
	if in.CertFingerprint != "" {
		fmt.Fprintf(&b, " (key `%s`)", shortFingerprint(in.CertFingerprint))
	}
	b.WriteString(". Verto never saw the value, and only the ciphertext is in this diff.\n\n")
	b.WriteString("Merge it and deploy as usual: the controller decrypts the new value when the updated SealedSecret is applied. ")
	b.WriteString("Workloads that read the Secret as environment variables need a restart to pick it up; Verto can do that from the environment page once the change is live.\n")
	return b.String()
}

func shortFingerprint(f string) string {
	if len(f) > 12 {
		return f[:12]
	}
	return f
}

func sanitizeInlineCode(s string) string {
	s = strings.ReplaceAll(s, "`", "'")
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, "\n", " ")
	return s
}
