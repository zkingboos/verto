package web

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/oullin/inertia-go/core/httpx"
	"github.com/zkingboos/verto/internal/store"
)

// ---- audit trail ----

const auditPageSize = 50

type AuditEntryView struct {
	ID           int64           `json:"id"`
	ActorType    string          `json:"actorType"`
	ActorName    string          `json:"actorName"`
	Method       string          `json:"method"`
	Path         string          `json:"path"`
	Action       string          `json:"action"`
	ResourceType string          `json:"resourceType"`
	ResourceID   string          `json:"resourceID"`
	Status       int32           `json:"status"`
	IP           string          `json:"ip"`
	UserAgent    string          `json:"userAgent"`
	Metadata     json.RawMessage `json:"metadata"`
	CreatedAt    string          `json:"createdAt"`
}

// parseStatusFilter turns "4xx" or "404" into a status range; anything else
// matches every status.
func parseStatusFilter(raw string) (lo, hi int32) {
	if len(raw) == 3 && strings.HasSuffix(raw, "xx") && raw[0] >= '1' && raw[0] <= '5' {
		lo = int32(raw[0]-'0') * 100
		return lo, lo + 99
	}
	if n, err := strconv.ParseInt(raw, 10, 32); err == nil && n >= 100 && n <= 599 {
		return int32(n), int32(n)
	}
	return 0, 999
}

func (h *Handler) auditPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	trim := func(key string) string {
		v := []rune(strings.TrimSpace(q.Get(key)))
		return string(v[:min(len(v), 200)])
	}
	actor, method, search, status := trim("actor"), strings.ToUpper(trim("method")), trim("q"), trim("status")
	lo, hi := parseStatusFilter(status)

	total, err := h.q.CountAuditLogs(r.Context(), store.CountAuditLogsParams{
		Actor: actor, Method: method, Search: search, StatusMin: lo, StatusMax: hi,
	})
	if err != nil {
		serverError(w, err)
		return
	}
	pages := max(1, int((total+auditPageSize-1)/auditPageSize))
	page, _ := strconv.Atoi(q.Get("page"))
	page = min(max(page, 1), pages)
	rows, err := h.q.ListAuditLogs(r.Context(), store.ListAuditLogsParams{
		Actor: actor, Method: method, Search: search, StatusMin: lo, StatusMax: hi,
		PageLimit: auditPageSize, PageOffset: int32((page - 1) * auditPageSize),
	})
	if err != nil {
		serverError(w, err)
		return
	}
	entries := make([]AuditEntryView, 0, len(rows))
	for _, e := range rows {
		entries = append(entries, AuditEntryView{
			ID: e.ID, ActorType: e.ActorType, ActorName: e.ActorName, Method: e.Method, Path: e.Path,
			Action: e.Action, ResourceType: e.ResourceType, ResourceID: e.ResourceID, Status: e.StatusCode,
			IP: e.Ip, UserAgent: e.UserAgent, Metadata: e.MetadataJson,
			CreatedAt: e.CreatedAt.Time.UTC().Format(time.RFC3339),
		})
	}
	h.renderPage(r, w, "AuditPage", "Audit log", "audit", false, httpx.Props{
		"entries": entries, "total": total, "page": page, "pages": pages,
		"filters": map[string]string{"actor": actor, "method": method, "q": search, "status": status},
	})
}
