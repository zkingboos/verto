// Package fakegithub is an in-memory GitHub API for tests: repositories with
// a default branch, tarball downloads, the contents API with its blob-sha
// precondition, branch creation and pull requests. It records every write so
// tests can assert what Verto did and did not do.
package fakegithub

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha1" //nolint:gosec // git blob ids
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Server is the fake. Construct it with New and stop it with Close.
type Server struct {
	*httptest.Server

	mu    sync.Mutex
	Repos map[string]*Repo
	// Token, when set, must be presented as a bearer token.
	Token string
	// ReadOnly makes every write answer 403 "Resource not accessible by integration".
	ReadOnly bool
	Writes   []Write
	nextPR   int
	seq      int
}

func (s *Server) newSHA() string {
	s.seq++
	return fmt.Sprintf("%040x", s.seq)
}

// Write is one mutating request Verto made.
type Write struct {
	Method, Repo, Path, Branch string
}

// Repo is one repository.
type Repo struct {
	Default  string
	Branches map[string]*Commit // branch -> head
	PRs      map[int]*PR
}

// Commit is a snapshot of files.
type Commit struct {
	SHA   string
	Files map[string]string
}

// PR is a pull request.
type PR struct {
	Number       int
	Title, Body  string
	Head, Base   string
	State        string
	Merged       bool
	MergedAt     string
	HeadFiles    map[string]string
	CommitsCount int
}

func blobSHA(content string) string {
	h := sha1.New() //nolint:gosec
	fmt.Fprintf(h, "blob %d\x00%s", len(content), content)
	return fmt.Sprintf("%x", h.Sum(nil))
}

// New starts the fake.
func New() *Server {
	s := &Server{Repos: map[string]*Repo{}, nextPR: 1}
	s.Server = httptest.NewServer(http.HandlerFunc(s.handle))
	return s
}

// AddRepo creates repo ("owner/name") whose default branch "main" holds files.
func (s *Server) AddRepo(name string, files map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Repos[name] = &Repo{
		Default:  "main",
		Branches: map[string]*Commit{"main": {SHA: s.newSHA(), Files: copyFiles(files)}},
		PRs:      map[int]*PR{},
	}
}

// Commit replaces the files of the default branch (a push by someone else).
func (s *Server) Commit(repo string, files map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.Repos[repo]
	r.Branches[r.Default] = &Commit{SHA: s.newSHA(), Files: copyFiles(files)}
}

// Files returns a copy of the default branch's files.
func (s *Server) Files(repo string) map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.Repos[repo]
	return copyFiles(r.Branches[r.Default].Files)
}

// Branch returns a copy of a branch's files and whether it exists.
func (s *Server) Branch(repo, branch string) (map[string]string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.Repos[repo].Branches[branch]
	if !ok {
		return nil, false
	}
	return copyFiles(c.Files), true
}

// Branches lists branch names.
func (s *Server) Branches(repo string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for b := range s.Repos[repo].Branches {
		out = append(out, b)
	}
	sort.Strings(out)
	return out
}

// PullRequest returns a copy of a PR.
func (s *Server) PullRequest(repo string, n int) (PR, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.Repos[repo].PRs[n]
	if !ok {
		return PR{}, false
	}
	return *p, true
}

// Merge merges a pull request into its base branch, as a person would.
func (s *Server) Merge(repo string, n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.Repos[repo]
	p := r.PRs[n]
	head := r.Branches[p.Head]
	r.Branches[p.Base] = &Commit{SHA: s.newSHA(), Files: copyFiles(head.Files)}
	p.State, p.Merged, p.MergedAt = "closed", true, time.Now().UTC().Format(time.RFC3339)
}

// Close a PR without merging.
func (s *Server) ClosePR(repo string, n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Repos[repo].PRs[n].State = "closed"
}

// WritesTo returns recorded writes.
func (s *Server) WritesTo() []Write {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Write(nil), s.Writes...)
}

func copyFiles(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) handle(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Token != "" && r.Header.Get("Authorization") != "Bearer "+s.Token {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"message": "Bad credentials"})
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if len(parts) < 3 || parts[0] != "repos" {
		http.NotFound(w, r)
		return
	}
	name := parts[1] + "/" + parts[2]
	repo, ok := s.Repos[name]
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
		return
	}
	rest := parts[3:]
	write := func(path, branch string) bool {
		s.Writes = append(s.Writes, Write{r.Method, name, path, branch})
		if s.ReadOnly {
			writeJSON(w, http.StatusForbidden, map[string]string{"message": "Resource not accessible by integration"})
			return false
		}
		return true
	}
	switch {
	case len(rest) == 0 && r.Method == http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]string{"default_branch": repo.Default})

	case len(rest) == 4 && rest[0] == "git" && rest[1] == "ref" && rest[2] == "heads":
		br, ok := repo.Branches[rest[3]]
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"object": map[string]string{"sha": br.SHA}})

	case len(rest) == 2 && rest[0] == "tarball" && r.Method == http.MethodGet:
		for _, c := range repo.Branches {
			if c.SHA == rest[1] {
				w.Header().Set("Content-Type", "application/x-gzip")
				_, _ = w.Write(tarball(name, c))
				return
			}
		}
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})

	case len(rest) >= 2 && rest[0] == "contents":
		path := strings.Join(rest[1:], "/")
		switch r.Method {
		case http.MethodGet:
			c := s.commitFor(repo, r.URL.Query().Get("ref"))
			content, ok := "", false
			if c != nil {
				content, ok = c.Files[path]
			}
			if !ok {
				writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
				return
			}
			_, _ = w.Write([]byte(content))
		case http.MethodPut:
			var body struct {
				Message, Content, SHA, Branch string
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if !write(path, body.Branch) {
				return
			}
			br, ok := repo.Branches[body.Branch]
			if !ok || body.Branch == repo.Default {
				writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"message": "branch not writable in this fake"})
				return
			}
			cur, exists := br.Files[path]
			if exists && body.SHA != blobSHA(cur) {
				writeJSON(w, http.StatusConflict, map[string]string{"message": path + " does not match " + body.SHA})
				return
			}
			raw, _ := base64.StdEncoding.DecodeString(body.Content)
			br.Files[path] = string(raw)
			br.SHA = s.newSHA()
			writeJSON(w, http.StatusOK, map[string]any{"content": map[string]string{"path": path}})
		}

	case len(rest) == 2 && rest[0] == "git" && rest[1] == "refs" && r.Method == http.MethodPost:
		var body struct{ Ref, SHA string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		name := strings.TrimPrefix(body.Ref, "refs/heads/")
		if !write("", name) {
			return
		}
		if _, exists := repo.Branches[name]; exists {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"message": "Reference already exists"})
			return
		}
		var from *Commit
		for _, c := range repo.Branches {
			if c.SHA == body.SHA {
				from = c
			}
		}
		if from == nil {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"message": "Object does not exist"})
			return
		}
		repo.Branches[name] = &Commit{SHA: from.SHA, Files: copyFiles(from.Files)}
		writeJSON(w, http.StatusCreated, map[string]string{"ref": body.Ref})

	case len(rest) >= 4 && rest[0] == "git" && rest[1] == "refs" && rest[2] == "heads" && r.Method == http.MethodDelete:
		name := strings.Join(rest[3:], "/")
		if !write("", name) {
			return
		}
		if name == repo.Default {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"message": "default branch"})
			return
		}
		delete(repo.Branches, name)
		w.WriteHeader(http.StatusNoContent)

	case len(rest) == 1 && rest[0] == "pulls" && r.Method == http.MethodPost:
		var body struct{ Title, Head, Base, Body string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		if !write("", body.Head) {
			return
		}
		if _, ok := repo.Branches[body.Head]; !ok {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"message": "head branch missing"})
			return
		}
		n := s.nextPR
		s.nextPR++
		pr := &PR{Number: n, Title: body.Title, Body: body.Body, Head: body.Head, Base: body.Base, State: "open"}
		repo.PRs[n] = pr
		writeJSON(w, http.StatusCreated, s.prJSON(name, pr))

	case len(rest) == 2 && rest[0] == "pulls" && r.Method == http.MethodGet:
		n, _ := strconv.Atoi(rest[1])
		pr, ok := repo.PRs[n]
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
			return
		}
		writeJSON(w, http.StatusOK, s.prJSON(name, pr))

	default:
		http.NotFound(w, r)
	}
}

func (s *Server) prJSON(repo string, p *PR) map[string]any {
	return map[string]any{
		"number": p.Number, "html_url": fmt.Sprintf("https://github.example/%s/pull/%d", repo, p.Number),
		"state": p.State, "merged": p.Merged, "merged_at": nilIfEmpty(p.MergedAt), "title": p.Title,
	}
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (s *Server) commitFor(repo *Repo, ref string) *Commit {
	if c, ok := repo.Branches[ref]; ok {
		return c
	}
	for _, c := range repo.Branches {
		if c.SHA == ref {
			return c
		}
	}
	return nil
}

func tarball(repo string, c *Commit) []byte {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	root := strings.ReplaceAll(repo, "/", "-") + "-" + c.SHA[:7] + "/"
	names := make([]string, 0, len(c.Files))
	for n := range c.Files {
		names = append(names, n)
	}
	sort.Strings(names)
	_ = tw.WriteHeader(&tar.Header{Name: root, Typeflag: tar.TypeDir, Mode: 0o755})
	for _, n := range names {
		body := c.Files[n]
		_ = tw.WriteHeader(&tar.Header{Name: root + n, Typeflag: tar.TypeReg, Size: int64(len(body)), Mode: 0o644})
		_, _ = tw.Write([]byte(body))
	}
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}
