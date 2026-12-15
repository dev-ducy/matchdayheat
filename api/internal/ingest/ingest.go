// Package ingest keeps the local copy of match data current. It is the only
// part of the system that talks to a data provider.
package ingest

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/dev-ducy/matchdayheat/api/internal/model"
	"github.com/dev-ducy/matchdayheat/api/internal/provider"
	"github.com/dev-ducy/matchdayheat/api/internal/store"
)

type Config struct {
	Leagues       []model.League
	FixturesEvery time.Duration // how often to re-read the fixture window
	LivePollEvery time.Duration // how often to check matches in progress
	LookBackDays  int
	LookAheadDays int
	DetailBatch   int // details fetched per tick
	CrestBatch    int
	CrestMaxAge   time.Duration
}

type Ingester struct {
	st  *store.Store
	p   provider.Provider
	cfg Config
	log *slog.Logger
	m   *Metrics
	now func() time.Time

	// OnDetail, if set, runs after a match's detail is stored. Scoring hooks
	// in here; a failure is logged and does not undo the fetch.
	OnDetail func(ctx context.Context, matchID string) error
}

func New(st *store.Store, p provider.Provider, cfg Config, log *slog.Logger, m *Metrics) *Ingester {
	return &Ingester{st: st, p: p, cfg: cfg, log: log, m: m, now: time.Now}
}

// Run ticks until ctx is cancelled.
func (in *Ingester) Run(ctx context.Context, every time.Duration) error {
	if err := in.st.UpsertLeagues(ctx, in.cfg.Leagues); err != nil {
		return err
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		in.Tick(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

// Tick does one round of whatever is due. Failures are logged and retried on
// a later tick; one league failing does not stop the others.
func (in *Ingester) Tick(ctx context.Context) {
	now := in.now().UTC()
	today := model.DayOf(now)

	for _, l := range in.cfg.Leagues {
		if ctx.Err() != nil {
			return
		}
		key := "fixtures:" + l.ID
		if !in.due(ctx, key, in.cfg.FixturesEvery, now) {
			continue
		}
		n, err := in.SyncFixtures(ctx, l.ID, today.AddDays(-in.cfg.LookBackDays), today.AddDays(in.cfg.LookAheadDays))
		if err != nil {
			in.log.Error("fixture sync failed", "league", l.ID, "err", err)
			continue
		}
		in.log.Info("fixtures synced", "league", l.ID, "matches", n)
		in.mark(ctx, key, now)
	}

	// Matches under way or about to start: watch for full time.
	active, err := in.st.ActiveDays(ctx, now.Add(-4*time.Hour), now.Add(15*time.Minute))
	if err != nil {
		in.log.Error("active days query failed", "err", err)
	}
	for league, days := range active {
		key := "live:" + league
		if ctx.Err() != nil || !in.due(ctx, key, in.cfg.LivePollEvery, now) {
			continue
		}
		ok := true
		for _, d := range days {
			if _, _, err := in.syncDay(ctx, league, d); err != nil {
				in.log.Error("live poll failed", "league", league, "day", d.String(), "err", err)
				ok = false
			}
		}
		if ok {
			in.mark(ctx, key, now)
		}
	}

	if _, err := in.ProcessDetails(ctx, in.cfg.DetailBatch); err != nil {
		in.log.Error("detail queue failed", "err", err)
	}
	if _, err := in.FetchCrests(ctx, in.cfg.CrestBatch); err != nil {
		in.log.Error("crest fetch failed", "err", err)
	}
	in.m.tick(in.now())
}

func (in *Ingester) due(ctx context.Context, key string, every time.Duration, now time.Time) bool {
	last, err := in.st.LastRun(ctx, key)
	if err != nil {
		in.log.Error("ingest state read failed", "key", key, "err", err)
		return false
	}
	return now.Sub(last) >= every
}

func (in *Ingester) mark(ctx context.Context, key string, now time.Time) {
	if err := in.st.MarkRun(ctx, key, now); err != nil {
		in.log.Error("ingest state write failed", "key", key, "err", err)
	}
}

func (in *Ingester) syncDay(ctx context.Context, league string, day model.Day) (*model.FixtureDay, int, error) {
	fd, err := in.p.Fixtures(ctx, league, day)
	if err != nil {
		return nil, 0, err
	}
	if err := in.st.UpsertFixtures(ctx, league, day, fd.Matches, in.now().UTC(), FirstDetailAt); err != nil {
		return nil, 0, err
	}
	return fd, len(fd.Matches), nil
}

// SyncFixtures stores every fixture for a league between two days inclusive.
// Where the provider publishes a season calendar, only days with fixtures are
// requested; otherwise every day is.
func (in *Ingester) SyncFixtures(ctx context.Context, league string, from, to model.Day) (int, error) {
	total := 0
	for cursor := from; !cursor.After(to); {
		fd, n, err := in.syncDay(ctx, league, cursor)
		if err != nil {
			return total, fmt.Errorf("%s %s: %w", league, cursor, err)
		}
		total += n

		// A calendar only covers the season the cursor is in, so stop this
		// leg at season end and start the next leg with a fresh calendar.
		end := to
		if se := fd.SeasonEnd; se != (model.Day{}) && se.Before(to) && !se.Before(cursor) {
			end = se
		}
		var days []model.Day
		if len(fd.Calendar) > 0 {
			seen := map[model.Day]bool{cursor: true}
			for _, d := range fd.Calendar {
				if d.After(cursor) && !d.After(end) && !seen[d] {
					seen[d] = true
					days = append(days, d)
				}
			}
		} else {
			for d := cursor.AddDays(1); !d.After(end); d = d.AddDays(1) {
				days = append(days, d)
			}
		}
		for _, d := range days {
			if _, n, err = in.syncDay(ctx, league, d); err != nil {
				return total, fmt.Errorf("%s %s: %w", league, d, err)
			}
			total += n
		}
		cursor = end.AddDays(1)
	}
	return total, nil
}

// ProcessDetails fetches detail for up to limit queued matches and reports
// how many succeeded.
func (in *Ingester) ProcessDetails(ctx context.Context, limit int) (int, error) {
	queue, err := in.st.DueDetails(ctx, in.now().UTC(), limit)
	if err != nil {
		return 0, err
	}
	done := 0
	for _, q := range queue {
		if ctx.Err() != nil {
			return done, ctx.Err()
		}
		err := in.fetchDetail(ctx, q)
		in.m.detail(err)
		if err == nil {
			done++
			continue
		}
		if ctx.Err() != nil {
			return done, ctx.Err()
		}
		retry := RetryAt(q.Errors+1, in.now().UTC())
		in.log.Warn("detail fetch failed", "match", q.ID, "errors", q.Errors+1, "gave_up", retry == nil, "err", err)
		if ferr := in.st.FailDetail(ctx, q.ID, err, retry); ferr != nil {
			return done, ferr
		}
	}
	return done, nil
}

func (in *Ingester) fetchDetail(ctx context.Context, q store.QueuedMatch) error {
	d, raw, err := in.p.Detail(ctx, q.LeagueID, q.ID)
	if err != nil {
		return err
	}
	if d.Match.ID != q.ID {
		return fmt.Errorf("asked for match %s, provider returned %s", q.ID, d.Match.ID)
	}
	now := in.now().UTC()
	if err := in.st.SaveDetail(ctx, in.p.Name(), d, raw, now, NextDetailAt(q.Kickoff, q.FinalSeenAt, q.Fetches+1, now)); err != nil {
		return err
	}
	if in.OnDetail != nil {
		if err := in.OnDetail(ctx, q.ID); err != nil {
			in.log.Error("post-detail hook failed", "match", q.ID, "err", err)
		}
	}
	return nil
}

// FetchCrests caches crests for teams that lack one or whose copy is stale.
func (in *Ingester) FetchCrests(ctx context.Context, limit int) (int, error) {
	now := in.now().UTC()
	jobs, err := in.st.CrestsWanted(ctx, now.Add(-in.cfg.CrestMaxAge), now.Add(-24*time.Hour), limit)
	if err != nil {
		return 0, err
	}
	done := 0
	for _, j := range jobs {
		if ctx.Err() != nil {
			return done, ctx.Err()
		}
		data, ctype, err := in.p.Crest(ctx, j.URL)
		if err != nil {
			in.log.Warn("crest fetch failed", "team", j.TeamID, "err", err)
			data = nil
		} else {
			done++
		}
		if err := in.st.SaveCrest(ctx, j.TeamID, data, ctype, in.now().UTC()); err != nil {
			return done, err
		}
	}
	return len(jobs), nil
}

// Backfill loads fixtures between two days for every league, then drains the
// detail queue and fetches crests. It is safe to interrupt and re-run.
func (in *Ingester) Backfill(ctx context.Context, from, to model.Day) error {
	if err := in.st.UpsertLeagues(ctx, in.cfg.Leagues); err != nil {
		return err
	}
	for _, l := range in.cfg.Leagues {
		n, err := in.SyncFixtures(ctx, l.ID, from, to)
		if err != nil {
			return err
		}
		in.log.Info("fixtures backfilled", "league", l.ID, "matches", n)
	}
	for {
		left, err := in.st.CountDueDetails(ctx, in.now().UTC())
		if err != nil {
			return err
		}
		if left == 0 {
			break
		}
		done, err := in.ProcessDetails(ctx, 50)
		if err != nil {
			return err
		}
		in.log.Info("details backfilled", "batch_ok", done, "remaining_before_batch", left)
	}
	for {
		n, err := in.FetchCrests(ctx, 50)
		if err != nil {
			return err
		}
		if n == 0 {
			break
		}
		in.log.Info("crests fetched", "attempted", n)
	}
	return nil
}
