package audit

import (
	"fmt"
	"testing"
	"time"
)

func TestLimiter(t *testing.T) {
	l, now := newLimiter(), time.Now()
	allowed := 0
	for range 100 {
		if l.allow("192.0.2.1", now) {
			allowed++
		}
	}
	if allowed != unverifiedPerMinuteAndIP {
		t.Errorf("one address: %d entries", allowed)
	}
	for i := range 1000 {
		if l.allow(fmt.Sprintf("2001:db8::%x", i), now) {
			allowed++
		}
	}
	if allowed != unverifiedPerMinute || len(l.perIP) > unverifiedPerMinute {
		t.Errorf("many addresses: %d entries, %d tracked", allowed, len(l.perIP))
	}
	if !l.allow("192.0.2.1", now.Add(time.Minute)) {
		t.Error("the window never reopens")
	}
}
