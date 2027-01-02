package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
)

// JSONErrors converts plain-text error responses (http.Error, badRequest,
// serverError, http.NotFound) into {"error": "..."} JSON for requests issued
// by the Inertia client (X-Inertia header) or that ask for JSON, so the UI can
// show them as a toast instead of navigating to a plain-text page. Requests
// from plain browsers and other clients keep the original text response.
func JSONErrors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Inertia") == "" && !strings.Contains(r.Header.Get("Accept"), "application/json") {
			next.ServeHTTP(w, r)
			return
		}
		ew := &errorWriter{ResponseWriter: w}
		next.ServeHTTP(ew, r)
		ew.finish()
	})
}

type errorWriter struct {
	http.ResponseWriter
	status   int
	captured bool
	buf      bytes.Buffer
}

func (e *errorWriter) WriteHeader(status int) {
	if e.status != 0 {
		return
	}
	e.status = status
	ct := e.Header().Get("Content-Type")
	if status >= 400 && strings.HasPrefix(ct, "text/plain") {
		e.captured = true
		return
	}
	e.ResponseWriter.WriteHeader(status)
}

func (e *errorWriter) Write(b []byte) (int, error) {
	if e.status == 0 {
		e.WriteHeader(http.StatusOK)
	}
	if e.captured {
		return e.buf.Write(b)
	}
	return e.ResponseWriter.Write(b)
}

func (e *errorWriter) Flush() {
	if e.captured {
		return
	}
	if f, ok := e.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (e *errorWriter) Unwrap() http.ResponseWriter { return e.ResponseWriter }

func (e *errorWriter) finish() {
	if !e.captured {
		return
	}
	msg := strings.TrimSpace(e.buf.String())
	if msg == "" {
		msg = http.StatusText(e.status)
	}
	h := e.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Del("Content-Length")
	e.ResponseWriter.WriteHeader(e.status)
	_ = json.NewEncoder(e.ResponseWriter).Encode(map[string]string{"error": msg})
}
