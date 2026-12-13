package ingest

import "time"

// A finished match is fetched up to three times, because providers correct
// stats for a while after full time: shortly after the whistle, a few hours
// later, and the next day. After that the match is frozen for good.
const (
	settleDelay  = 15 * time.Minute
	secondFetch  = 3 * time.Hour
	thirdFetch   = 24 * time.Hour
	oldMatchAge  = 26 * time.Hour
	maxErrors    = 8
	maxErrorWait = 6 * time.Hour
)

// FirstDetailAt is when to fetch detail for a match first seen final at now.
// A match that was already long over when we found it (backfill, or after an
// outage) has settled, so it is fetched straight away.
func FirstDetailAt(kickoff, now time.Time) time.Time {
	if now.Sub(kickoff) > oldMatchAge {
		return now
	}
	return now.Add(settleDelay)
}

// NextDetailAt is when to fetch again after the fetchesDone-th successful
// fetch, or nil to freeze the match.
func NextDetailAt(kickoff, finalSeen time.Time, fetchesDone int, now time.Time) *time.Time {
	if finalSeen.Sub(kickoff) > oldMatchAge {
		return nil
	}
	var stages []time.Duration
	switch fetchesDone {
	case 1:
		stages = []time.Duration{secondFetch, thirdFetch}
	case 2:
		stages = []time.Duration{thirdFetch}
	}
	// Skip stages whose time has already passed, so a late start does not
	// trigger back-to-back refetches of the same data.
	for _, d := range stages {
		if t := finalSeen.Add(d); t.After(now) {
			return &t
		}
	}
	return nil
}

// RetryAt is when to retry after the errors-th consecutive failure, or nil
// to give up on the match.
func RetryAt(errors int, now time.Time) *time.Time {
	if errors >= maxErrors {
		return nil
	}
	wait := 5 * time.Minute << uint(errors-1)
	if errors < 1 || wait > maxErrorWait {
		wait = maxErrorWait
	}
	t := now.Add(wait)
	return &t
}
