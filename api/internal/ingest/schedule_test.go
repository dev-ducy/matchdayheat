package ingest

import (
	"testing"
	"time"
)

var kickoff = time.Date(2026, 11, 7, 15, 0, 0, 0, time.UTC)

func TestFirstDetailAt(t *testing.T) {
	justOver := kickoff.Add(2 * time.Hour)
	if got := FirstDetailAt(kickoff, justOver); !got.Equal(justOver.Add(settleDelay)) {
		t.Errorf("fresh result fetched at %s, want settle delay", got)
	}
	monthLater := kickoff.AddDate(0, 1, 0)
	if got := FirstDetailAt(kickoff, monthLater); !got.Equal(monthLater) {
		t.Errorf("old result fetched at %s, want immediately", got)
	}
}

func TestNextDetailAt(t *testing.T) {
	final := kickoff.Add(2 * time.Hour)

	next := NextDetailAt(kickoff, final, 1, final.Add(settleDelay))
	if next == nil || !next.Equal(final.Add(secondFetch)) {
		t.Errorf("after 1st fetch: %v, want +3h", next)
	}
	next = NextDetailAt(kickoff, final, 2, final.Add(secondFetch))
	if next == nil || !next.Equal(final.Add(thirdFetch)) {
		t.Errorf("after 2nd fetch: %v, want +24h", next)
	}
	if next = NextDetailAt(kickoff, final, 3, final.Add(thirdFetch)); next != nil {
		t.Errorf("after 3rd fetch: %v, want frozen", next)
	}

	// First fetch ran late (ingest was down for 5 hours): skip the +3h stage.
	next = NextDetailAt(kickoff, final, 1, final.Add(5*time.Hour))
	if next == nil || !next.Equal(final.Add(thirdFetch)) {
		t.Errorf("late 1st fetch: %v, want +24h", next)
	}
	// Ran two days late: nothing left to wait for.
	if next = NextDetailAt(kickoff, final, 1, final.Add(48*time.Hour)); next != nil {
		t.Errorf("very late 1st fetch: %v, want frozen", next)
	}
	// Backfilled match, discovered long after it was played: one fetch only.
	if next = NextDetailAt(kickoff, kickoff.AddDate(0, 3, 0), 1, kickoff.AddDate(0, 3, 0)); next != nil {
		t.Errorf("backfilled match: %v, want frozen", next)
	}
}

func TestRetryAt(t *testing.T) {
	now := kickoff
	prev := time.Duration(0)
	for n := 1; n < maxErrors; n++ {
		at := RetryAt(n, now)
		if at == nil {
			t.Fatalf("gave up after %d errors, want %d", n, maxErrors)
		}
		wait := at.Sub(now)
		if wait < prev || wait > maxErrorWait {
			t.Errorf("error %d: wait %s (previous %s)", n, wait, prev)
		}
		prev = wait
	}
	if at := RetryAt(1, now); at.Sub(now) != 5*time.Minute {
		t.Errorf("first retry after %s, want 5m", at.Sub(now))
	}
	if RetryAt(maxErrors, now) != nil {
		t.Error("should give up at maxErrors")
	}
}
