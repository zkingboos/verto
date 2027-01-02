package audit

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/zkingboos/verto/internal/store"
)

// Entries per minute and replica from callers without access: enough to notice
// an attack, too few to fill the table.
const (
	unverifiedPerMinute      = 60
	unverifiedPerMinuteAndIP = 10
)

// limiter counts unverified entries in one-minute windows. perIP never holds
// more than unverifiedPerMinute addresses.
type limiter struct {
	mu     sync.Mutex
	start  time.Time
	total  int
	perIP  map[string]int
	warned bool
}

func newLimiter() *limiter { return &limiter{perIP: map[string]int{}} }

func (l *limiter) allow(ip string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now.Sub(l.start) >= time.Minute {
		l.start, l.total, l.perIP, l.warned = now, 0, map[string]int{}, false
	}
	if l.total >= unverifiedPerMinute || l.perIP[ip] >= unverifiedPerMinuteAndIP {
		if !l.warned {
			l.warned = true
			log.Printf("audit: too many unauthenticated requests (latest from %s); further ones are not recorded for up to a minute", ip)
		}
		return false
	}
	l.total++
	l.perIP[ip]++
	return true
}

const (
	// unverifiedRetentionDays caps how long unauthenticated entries are kept.
	unverifiedRetentionDays = 30
	pruneBatch              = 5000
)

// Prune deletes expired entries. days <= 0 keeps verified entries forever.
func Prune(ctx context.Context, q *store.Queries, days int, now time.Time) error {
	short, verifiedBefore := unverifiedRetentionDays, time.Time{}
	if days > 0 {
		short, verifiedBefore = min(short, days), now.AddDate(0, 0, -days)
	}
	for {
		n, err := q.DeleteExpiredAuditLogs(ctx, store.DeleteExpiredAuditLogsParams{
			UnverifiedBefore: pgtype.Timestamptz{Time: now.AddDate(0, 0, -short), Valid: true},
			VerifiedBefore:   pgtype.Timestamptz{Time: verifiedBefore, Valid: true},
			BatchSize:        pruneBatch,
		})
		if err != nil {
			return fmt.Errorf("prune audit log: %w", err)
		}
		if n < pruneBatch {
			return nil
		}
	}
}
