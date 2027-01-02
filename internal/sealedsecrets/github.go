package sealedsecrets

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// TokenSource yields a GitHub bearer token for a repository ("owner/name").
// deploy.TokenSource (GitHub App installation tokens) satisfies it.
type TokenSource interface {
	Token(ctx context.Context, repo string) (string, error)
}

// GitHub is the small slice of the GitHub API needed to find a ciphertext
// and open a pull request. It never writes to a repository's default branch:
// every change goes to a new branch that only a pull request can merge.
type GitHub struct {
	api    string
	tokens TokenSource
	client *http.Client
}

// NewGitHub builds a client for the API at apiBase (default github.com).
func NewGitHub(apiBase string, tokens TokenSource) *GitHub {
	if apiBase == "" {
		apiBase = "https://api.github.com"
	}
	return &GitHub{
		api:    strings.TrimRight(apiBase, "/"),
		tokens: tokens,
		client: &http.Client{Timeout: 60 * time.Second},
	}
}

// Errors callers map to clear messages.
var (
	// ErrWritePermission: the GitHub App may read the repository but may not
	// create branches or pull requests there.
	ErrWritePermission = errors.New("the GitHub App is not allowed to write to this repository: grant it \"Contents: Read and write\" and \"Pull requests: Read and write\"")
	// ErrNotFound: the repository or file does not exist or is not visible.
	ErrNotFound = errors.New("not found on GitHub (check the repository name and that the GitHub App is installed on it)")
	// ErrFileChanged: the file changed between reading it and writing it.
	ErrFileChanged = errors.New("the file changed on GitHub in the meantime")
)

var repoPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// ValidRepo reports whether s looks like "owner/name".
func ValidRepo(s string) bool {
	if !repoPattern.MatchString(s) || strings.Contains(s, "..") {
		return false
	}
	owner, name, ok := strings.Cut(s, "/")
	return ok && owner != "." && name != "."
}

func escapePath(p string) string {
	parts := strings.Split(p, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return strings.Join(parts, "/")
}

// do sends one request. body is JSON-encoded when not nil. The response is
// returned with its body read (bounded); tokens never appear in errors.
func (g *GitHub) do(ctx context.Context, repo, method, endpoint string, body any, accept string) (int, []byte, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, g.api+endpoint, rd)
	if err != nil {
		return 0, nil, err
	}
	if accept == "" {
		accept = "application/vnd.github+json"
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if g.tokens != nil {
		tok, err := g.tokens.Token(ctx, repo)
		if err != nil {
			return 0, nil, fmt.Errorf("github authentication failed: %w", err)
		}
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return 0, nil, errors.New("github request failed")
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return 0, nil, errors.New("github response could not be read")
	}
	return resp.StatusCode, data, nil
}

// apiError turns a non-2xx response into an error.
func apiError(status int, body []byte, what string) error {
	var msg struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &msg)
	switch {
	case status == http.StatusNotFound:
		return fmt.Errorf("%s: %w", what, ErrNotFound)
	case status == http.StatusForbidden && strings.Contains(msg.Message, "not accessible by integration"),
		status == http.StatusForbidden && strings.Contains(strings.ToLower(msg.Message), "permission"):
		return fmt.Errorf("%s: %w", what, ErrWritePermission)
	case status == http.StatusConflict:
		return fmt.Errorf("%s: %w", what, ErrFileChanged)
	}
	if msg.Message == "" {
		return fmt.Errorf("%s: HTTP %d", what, status)
	}
	return fmt.Errorf("%s: HTTP %d: %s", what, status, strings.TrimSpace(msg.Message))
}

// DefaultBranch returns the repository's default branch.
func (g *GitHub) DefaultBranch(ctx context.Context, repo string) (string, error) {
	st, body, err := g.do(ctx, repo, http.MethodGet, "/repos/"+repo, nil, "")
	if err != nil {
		return "", err
	}
	if st != http.StatusOK {
		return "", apiError(st, body, "read repository "+repo)
	}
	var out struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.DefaultBranch == "" {
		return "", errors.New("read repository " + repo + ": no default branch")
	}
	return out.DefaultBranch, nil
}

// BranchHead returns the commit a branch points at.
func (g *GitHub) BranchHead(ctx context.Context, repo, branch string) (string, error) {
	st, body, err := g.do(ctx, repo, http.MethodGet, "/repos/"+repo+"/git/ref/heads/"+escapePath(branch), nil, "")
	if err != nil {
		return "", err
	}
	if st != http.StatusOK {
		return "", apiError(st, body, "read branch "+branch)
	}
	var out struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.Object.SHA == "" {
		return "", errors.New("read branch " + branch + ": no commit")
	}
	return out.Object.SHA, nil
}

// Tarball downloads the repository at a commit as a gzipped tar stream.
func (g *GitHub) Tarball(ctx context.Context, repo, sha string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.api+"/repos/"+repo+"/tarball/"+url.PathEscape(sha), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if g.tokens != nil {
		tok, err := g.tokens.Token(ctx, repo)
		if err != nil {
			return nil, fmt.Errorf("github authentication failed: %w", err)
		}
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
	}
	// The archive is served from another host after a redirect; Go drops the
	// Authorization header across hosts, so the token never leaves GitHub.
	client := &http.Client{Timeout: 5 * time.Minute, Transport: g.client.Transport}
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("github archive request failed")
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return nil, apiError(resp.StatusCode, body, "download repository "+repo)
	}
	return resp.Body, nil
}

// File is a repository file at a commit.
type File struct {
	Content []byte
	// SHA is the git blob id GitHub needs back to update the file.
	SHA string
}

// GetFile reads a file at ref (a commit or branch).
func (g *GitHub) GetFile(ctx context.Context, repo, path, ref string) (File, error) {
	ep := "/repos/" + repo + "/contents/" + escapePath(path) + "?ref=" + url.QueryEscape(ref)
	st, body, err := g.do(ctx, repo, http.MethodGet, ep, nil, "application/vnd.github.raw+json")
	if err != nil {
		return File{}, err
	}
	if st != http.StatusOK {
		return File{}, apiError(st, body, "read "+path)
	}
	return File{Content: body, SHA: BlobSHA(body)}, nil
}

// CreateBranch creates refs/heads/name at sha. It refuses to touch an
// existing branch.
func (g *GitHub) CreateBranch(ctx context.Context, repo, name, sha string) error {
	st, body, err := g.do(ctx, repo, http.MethodPost, "/repos/"+repo+"/git/refs",
		map[string]string{"ref": "refs/heads/" + name, "sha": sha}, "")
	if err != nil {
		return err
	}
	if st != http.StatusCreated {
		return apiError(st, body, "create branch "+name)
	}
	return nil
}

// DeleteBranch removes a branch this package created (cleanup after a
// failure); the error is informational.
func (g *GitHub) DeleteBranch(ctx context.Context, repo, name string) error {
	st, body, err := g.do(ctx, repo, http.MethodDelete, "/repos/"+repo+"/git/refs/heads/"+escapePath(name), nil, "")
	if err != nil {
		return err
	}
	if st != http.StatusNoContent && st != http.StatusOK {
		return apiError(st, body, "delete branch "+name)
	}
	return nil
}

// PutFile commits new content for path on branch. blobSHA is the file's
// current blob id: GitHub refuses the write (409) when it no longer matches,
// which is what makes a concurrent change fail the PR instead of overwriting.
func (g *GitHub) PutFile(ctx context.Context, repo, path, branch, message string, content []byte, blobSHA string) error {
	st, body, err := g.do(ctx, repo, http.MethodPut, "/repos/"+repo+"/contents/"+escapePath(path), map[string]any{
		"message": message,
		"content": base64.StdEncoding.EncodeToString(content),
		"sha":     blobSHA,
		"branch":  branch,
	}, "")
	if err != nil {
		return err
	}
	if st != http.StatusOK && st != http.StatusCreated {
		return apiError(st, body, "commit "+path)
	}
	return nil
}

// PullRequest is the part of a pull request Verto tracks.
type PullRequest struct {
	Number   int
	URL      string
	State    string // open, closed
	Merged   bool
	MergedAt time.Time
	Title    string
}

type prJSON struct {
	Number   int    `json:"number"`
	HTMLURL  string `json:"html_url"`
	State    string `json:"state"`
	Merged   bool   `json:"merged"`
	MergedAt string `json:"merged_at"`
	Title    string `json:"title"`
}

func (p prJSON) pr() PullRequest {
	out := PullRequest{Number: p.Number, URL: p.HTMLURL, State: p.State, Merged: p.Merged || p.MergedAt != "", Title: p.Title}
	if t, err := time.Parse(time.RFC3339, p.MergedAt); err == nil {
		out.MergedAt = t
	}
	return out
}

// CreatePullRequest opens a PR from head into base.
func (g *GitHub) CreatePullRequest(ctx context.Context, repo, title, head, base, body string) (PullRequest, error) {
	if head == base {
		return PullRequest{}, errors.New("refusing to open a pull request from the base branch")
	}
	st, data, err := g.do(ctx, repo, http.MethodPost, "/repos/"+repo+"/pulls",
		map[string]any{"title": title, "head": head, "base": base, "body": body, "maintainer_can_modify": false}, "")
	if err != nil {
		return PullRequest{}, err
	}
	if st != http.StatusCreated {
		return PullRequest{}, apiError(st, data, "open pull request")
	}
	var out prJSON
	if err := json.Unmarshal(data, &out); err != nil || out.Number == 0 {
		return PullRequest{}, errors.New("open pull request: unexpected response")
	}
	return out.pr(), nil
}

// GetPullRequest reads a PR's current state.
func (g *GitHub) GetPullRequest(ctx context.Context, repo string, number int) (PullRequest, error) {
	st, data, err := g.do(ctx, repo, http.MethodGet, fmt.Sprintf("/repos/%s/pulls/%d", repo, number), nil, "")
	if err != nil {
		return PullRequest{}, err
	}
	if st != http.StatusOK {
		return PullRequest{}, apiError(st, data, "read pull request")
	}
	var out prJSON
	if err := json.Unmarshal(data, &out); err != nil {
		return PullRequest{}, errors.New("read pull request: unexpected response")
	}
	return out.pr(), nil
}
