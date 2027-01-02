// Package audit records mutating HTTP requests in the append-only audit_logs
// table. Ordinary reads are ignored; handlers opt sensitive ones in with Mark.
package audit

import (
	"context"
	"encoding/json"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/zkingboos/verto/internal/store"
)

// Actor types.
const (
	ActorUser        = "user"
	ActorOIDC        = "oidc"
	ActorDeployToken = "deploy_token"
	ActorSystem      = "system"
)

const (
	writeTimeout = 5 * time.Second
	maxListItems = 200
)

// Sink stores one entry; *store.Queries implements it.
type Sink interface {
	CreateAuditLog(ctx context.Context, arg store.CreateAuditLogParams) error
}

// DescribeFunc names a route: its action and the type of resource it acts on.
type DescribeFunc func(method, pattern string) (action, resourceType string)

// entry collects what handlers learn about the request while it runs.
type entry struct {
	actorType, actorID, actorName string
	action, resourceType          string
	resourceID                    string
	meta                          map[string]any
	marked, skipped               bool
	verified                      bool // the actor is known and has access here
}

type ctxKey struct{}

func from(ctx context.Context) *entry {
	if e, ok := ctx.Value(ctxKey{}).(*entry); ok {
		return e
	}
	return &entry{meta: map[string]any{}} // not audited: discard
}

// SetActor records who is acting. Call it as soon as the caller is known.
func SetActor(ctx context.Context, actorType, id, name string) {
	e := from(ctx)
	e.actorType, e.actorID, e.actorName, e.verified = actorType, id, name, true
}

// SetUnverifiedActor names a caller who proved an identity that has no access
// here (any GitHub workflow can mint an OIDC token). The entry is limited like
// an anonymous one.
func SetUnverifiedActor(ctx context.Context, actorType, id, name string) {
	SetActor(ctx, actorType, id, name)
	from(ctx).verified = false
}

// SetResource overrides the resource derived from the route parameters.
func SetResource(ctx context.Context, resourceType, id string) {
	e := from(ctx)
	e.resourceType, e.resourceID = resourceType, id
}

// SetRoute names a request that is rejected before it reaches its route.
func SetRoute(ctx context.Context, action, resourceType string, params *chi.Context) {
	e := from(ctx)
	e.action, e.resourceType, e.resourceID = action, resourceType, resourceID(params)
}

// AddMeta attaches a detail. Values are scrubbed, but callers must still
// never pass secrets.
func AddMeta(ctx context.Context, key, value string) { from(ctx).meta[key] = Scrub(value) }

// AddList attaches a list of details, each scrubbed like AddMeta.
func AddList(ctx context.Context, key string, values []string) {
	if len(values) == 0 {
		return
	}
	out := make([]string, 0, min(len(values), maxListItems))
	for _, v := range values[:min(len(values), maxListItems)] {
		out = append(out, Scrub(v))
	}
	from(ctx).meta[key] = out
}

// Mark records this request even though it only reads, for sensitive reads
// such as exports. An empty action keeps the route's own.
func Mark(ctx context.Context, action string) {
	e := from(ctx)
	e.marked = true
	if action != "" {
		e.action = action
	}
}

// Skip drops this request: it turned out to change nothing (idle agent
// long-polls).
func Skip(ctx context.Context) { from(ctx).skipped = true }

func mutating(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	}
	return false
}

// Middleware records every mutating request and every marked read. Install it
// on the root router so it sees the final route pattern, status and actor.
func Middleware(sink Sink, describe DescribeFunc) func(http.Handler) http.Handler {
	limit := newLimiter()
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			e := &entry{actorType: ActorSystem, actorName: "anonymous", meta: map[string]any{}}
			isMutation := mutating(r.Method)
			// Agent payloads (logs, cluster snapshots) are never inspected.
			if isMutation && !strings.HasPrefix(r.URL.Path, "/api/agent/") {
				if fields := requestFields(r); len(fields) > 0 {
					e.meta["fields"] = fields
				}
			}
			r = r.WithContext(context.WithValue(r.Context(), ctxKey{}, e))
			ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
			finished := false
			defer func() {
				if (!isMutation && !e.marked) || e.skipped {
					return
				}
				if !e.verified {
					if !limit.allow(ClientIP(r), time.Now()) {
						return
					}
					delete(e.meta, "fields") // names are chosen by the client too
				}
				status := ww.Status()
				if !finished { // panicking; net/http aborts the response
					status = http.StatusInternalServerError
				} else if status == 0 {
					status = http.StatusOK
				}
				write(r, sink, describe, e, status)
			}()
			next.ServeHTTP(ww, r)
			finished = true
		})
	}
}

func write(r *http.Request, sink Sink, describe DescribeFunc, e *entry, status int) {
	if rctx := chi.RouteContext(r.Context()); rctx != nil {
		action, resourceType := describe(r.Method, rctx.RoutePattern())
		if e.action == "" {
			e.action = action
		}
		if e.resourceType == "" {
			e.resourceType = resourceType
		}
		if e.resourceID == "" {
			e.resourceID = resourceID(rctx)
		}
	}
	meta, err := json.Marshal(e.meta)
	if err != nil {
		meta = []byte(`{}`)
	}
	// The entry must survive a client that disconnected early.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), writeTimeout)
	defer cancel()
	if err := sink.CreateAuditLog(ctx, store.CreateAuditLogParams{
		ActorType:    e.actorType,
		ActorID:      e.actorID,
		ActorName:    Scrub(e.actorName),
		Method:       r.Method,
		Path:         Scrub(r.URL.Path), // the query string is never logged
		Action:       e.action,
		ResourceType: e.resourceType,
		ResourceID:   Scrub(e.resourceID),
		StatusCode:   int32(status),
		Ip:           ClientIP(r),
		UserAgent:    Scrub(r.UserAgent()),
		MetadataJson: meta,
		Verified:     e.verified,
	}); err != nil {
		log.Printf("audit: record %s %s: %v", r.Method, e.action, err)
	}
}

// resourceID joins the route parameters ("acme/backend/staging").
func resourceID(rctx *chi.Context) string {
	var parts []string
	for i, k := range rctx.URLParams.Keys {
		if k != "*" && rctx.URLParams.Values[i] != "" {
			parts = append(parts, rctx.URLParams.Values[i])
		}
	}
	return strings.Join(parts, "/")
}

// ClientIP returns the peer address. Behind a reverse proxy (a loopback or
// private peer) it is the last X-Forwarded-For entry: the one that proxy
// appended itself, which the client cannot forge.
func ClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer, err := netip.ParseAddr(host)
	if err != nil {
		return ""
	}
	peer = peer.Unmap()
	if peer.IsLoopback() || peer.IsPrivate() {
		if values := r.Header.Values("X-Forwarded-For"); len(values) > 0 {
			hops := strings.Split(values[len(values)-1], ",")
			if fwd, err := netip.ParseAddr(strings.TrimSpace(hops[len(hops)-1])); err == nil {
				return fwd.Unmap().String()
			}
		}
	}
	return peer.String()
}
