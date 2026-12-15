// Package store is the PostgreSQL layer.
package store

import (
	"context"
	"crypto/sha256"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dev-ducy/matchdayheat/api/internal/model"
)

//go:embed migrations/*.sql
var migrations embed.FS

type Store struct{ pool *pgxpool.Pool }

func Open(ctx context.Context, url string) (*Store, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return &Store{pool: pool}, nil
}

func (s *Store) Close()                         { s.pool.Close() }
func (s *Store) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }

// Migrate applies any migration files not yet recorded, in name order. An
// advisory lock stops two pods migrating at once.
func (s *Store) Migrate(ctx context.Context) error {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(7262001)`); err != nil {
		return err
	}
	defer conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(7262001)`)

	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		name text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return err
	}
	names, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	sort.Strings(names)
	for _, name := range names {
		var done bool
		if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE name=$1)`, name).Scan(&done); err != nil {
			return err
		}
		if done {
			continue
		}
		sql, err := migrations.ReadFile(name)
		if err != nil {
			return err
		}
		tx, err := conn.Begin(ctx)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, string(sql)); err != nil {
			tx.Rollback(ctx)
			return fmt.Errorf("migration %s: %w", name, err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO schema_migrations (name) VALUES ($1)`, name); err != nil {
			tx.Rollback(ctx)
			return err
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) UpsertLeagues(ctx context.Context, leagues []model.League) error {
	for _, l := range leagues {
		if _, err := s.pool.Exec(ctx, `
			INSERT INTO leagues (id, name, country, sort) VALUES ($1,$2,$3,$4)
			ON CONFLICT (id) DO UPDATE SET name=EXCLUDED.name, country=EXCLUDED.country, sort=EXCLUDED.sort`,
			l.ID, l.Name, l.Country, l.Sort); err != nil {
			return err
		}
	}
	return nil
}

const upsertTeam = `
	INSERT INTO teams (id, name, short_name, abbreviation, color, alt_color, crest_url)
	VALUES ($1,$2,$3,$4,$5,$6,$7)
	ON CONFLICT (id) DO UPDATE SET
		name=EXCLUDED.name, short_name=EXCLUDED.short_name, abbreviation=EXCLUDED.abbreviation,
		color=EXCLUDED.color, alt_color=EXCLUDED.alt_color,
		crest_url = CASE WHEN EXCLUDED.crest_url <> '' THEN EXCLUDED.crest_url ELSE teams.crest_url END,
		updated_at=now()
	WHERE (teams.name, teams.short_name, teams.abbreviation, teams.color, teams.alt_color)
		IS DISTINCT FROM (EXCLUDED.name, EXCLUDED.short_name, EXCLUDED.abbreviation, EXCLUDED.color, EXCLUDED.alt_color)
		OR (EXCLUDED.crest_url <> '' AND teams.crest_url <> EXCLUDED.crest_url)`

// FirstDetailAt decides when a match first seen as final at now should have
// its detail fetched.
type FirstDetailAt func(kickoff, now time.Time) time.Time

// UpsertFixtures stores everything the provider lists for a league on one
// day. A match seen as final for the first time is put on the detail queue.
func (s *Store) UpsertFixtures(ctx context.Context, league string, day model.Day, matches []model.Match, now time.Time, first FirstDetailAt) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	for _, m := range matches {
		for _, t := range []model.Team{m.Home, m.Away} {
			if _, err := tx.Exec(ctx, upsertTeam, t.ID, t.Name, t.ShortName, t.Abbrev, t.Color, t.AltColor, t.CrestURL); err != nil {
				return fmt.Errorf("team %s: %w", t.ID, err)
			}
		}
		var finalSeen, due *time.Time
		if m.Status == model.StatusFinal {
			d := first(m.Kickoff, now)
			finalSeen, due = &now, &d
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO matches (id, league_id, season, round, fixture_day, kickoff, status, status_detail,
				home_team_id, away_team_id, home_score, away_score, home_pens, away_pens, venue,
				final_seen_at, detail_due_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17)
			ON CONFLICT (id) DO UPDATE SET
				league_id=EXCLUDED.league_id, season=EXCLUDED.season,
				round = CASE WHEN EXCLUDED.round <> '' THEN EXCLUDED.round ELSE matches.round END,
				fixture_day=EXCLUDED.fixture_day, kickoff=EXCLUDED.kickoff,
				status=EXCLUDED.status, status_detail=EXCLUDED.status_detail,
				home_team_id=EXCLUDED.home_team_id, away_team_id=EXCLUDED.away_team_id,
				home_score=EXCLUDED.home_score, away_score=EXCLUDED.away_score,
				home_pens=EXCLUDED.home_pens, away_pens=EXCLUDED.away_pens,
				venue = CASE WHEN EXCLUDED.venue <> '' THEN EXCLUDED.venue ELSE matches.venue END,
				final_seen_at = COALESCE(matches.final_seen_at, EXCLUDED.final_seen_at),
				detail_due_at = CASE WHEN matches.final_seen_at IS NULL THEN EXCLUDED.detail_due_at ELSE matches.detail_due_at END,
				updated_at=now()`,
			m.ID, m.LeagueID, m.Season, m.Round, day.Time(), m.Kickoff, m.Status, m.StatusDetail,
			m.Home.ID, m.Away.ID, m.HomeScore, m.AwayScore, m.HomePens, m.AwayPens, m.Venue,
			finalSeen, due)
		if err != nil {
			return fmt.Errorf("match %s: %w", m.ID, err)
		}
	}
	// A match we hold for this day that the provider no longer lists has been
	// moved. We cannot know where to, so it is shown as postponed; when it
	// turns up under its new day, the upsert above restores it.
	ids := make([]string, 0, len(matches))
	for _, m := range matches {
		ids = append(ids, m.ID)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE matches SET status='postponed', status_detail='NOT_LISTED', updated_at=now()
		WHERE league_id=$1 AND fixture_day=$2 AND status='scheduled' AND id <> ALL($3)`,
		league, day.Time(), ids); err != nil {
		return fmt.Errorf("reconcile %s %s: %w", league, day, err)
	}
	return tx.Commit(ctx)
}

// QueuedMatch is a match whose detail is due.
type QueuedMatch struct {
	ID          string
	LeagueID    string
	Kickoff     time.Time
	FinalSeenAt time.Time
	Fetches     int
	Errors      int
}

func (s *Store) DueDetails(ctx context.Context, now time.Time, limit int) ([]QueuedMatch, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, league_id, kickoff, final_seen_at, detail_fetches, detail_errors
		FROM matches
		WHERE detail_due_at <= $1 AND final_seen_at IS NOT NULL
		ORDER BY detail_due_at, kickoff LIMIT $2`, now, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (QueuedMatch, error) {
		var q QueuedMatch
		err := r.Scan(&q.ID, &q.LeagueID, &q.Kickoff, &q.FinalSeenAt, &q.Fetches, &q.Errors)
		return q, err
	})
}

func (s *Store) CountDueDetails(ctx context.Context, now time.Time) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM matches WHERE detail_due_at <= $1 AND final_seen_at IS NOT NULL`, now).Scan(&n)
	return n, err
}

// SaveDetail replaces a match's events, commentary, stats and odds, archives
// the payload, and sets when (if ever) to fetch again.
func (s *Store) SaveDetail(ctx context.Context, provider string, d *model.Detail, raw []byte, now time.Time, nextDue *time.Time) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	id := d.Match.ID

	sum := sha256.Sum256(raw)
	if _, err := tx.Exec(ctx, `
		INSERT INTO raw_payloads (provider, kind, ref, sha256, fetched_at, body) VALUES ($1,'detail',$2,$3,$4,$5)
		ON CONFLICT (provider, kind, ref, sha256) DO NOTHING`, provider, id, sum[:], now, raw); err != nil {
		return fmt.Errorf("archive: %w", err)
	}

	for _, t := range []string{"match_events", "match_commentary", "match_stats", "match_odds"} {
		if _, err := tx.Exec(ctx, `DELETE FROM `+t+` WHERE match_id=$1`, id); err != nil {
			return err
		}
	}
	eventRows := func(evs []model.Event, shootout bool) [][]any {
		rows := make([][]any, 0, len(evs))
		for _, e := range evs {
			row := []any{id, e.Seq, e.Kind, e.RawType, e.Period, e.ClockSeconds, e.ClockDisplay, e.Side, e.Player, e.Text}
			if shootout {
				row = append(row, e.Shootout)
			}
			rows = append(rows, row)
		}
		return rows
	}
	cols := []string{"match_id", "seq", "kind", "raw_type", "period", "clock_seconds", "clock_display", "side", "player", "text"}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"match_events"}, append(cols[:len(cols):len(cols)], "shootout"), pgx.CopyFromRows(eventRows(d.Events, true))); err != nil {
		return fmt.Errorf("events: %w", err)
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"match_commentary"}, cols, pgx.CopyFromRows(eventRows(d.Commentary, false))); err != nil {
		return fmt.Errorf("commentary: %w", err)
	}
	statRows := make([][]any, 0, len(d.Stats))
	seen := map[string]bool{}
	for _, st := range d.Stats {
		if k := st.Side + "/" + st.Name; !seen[k] {
			seen[k] = true
			statRows = append(statRows, []any{id, st.Side, st.Name, st.Value})
		}
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"match_stats"}, []string{"match_id", "side", "name", "value"}, pgx.CopyFromRows(statRows)); err != nil {
		return fmt.Errorf("stats: %w", err)
	}
	if o := d.Odds; o != nil {
		if _, err := tx.Exec(ctx, `INSERT INTO match_odds (match_id, source, home_ml, draw_ml, away_ml, over_under) VALUES ($1,$2,$3,$4,$5,$6)`,
			id, o.Source, o.Home, o.Draw, o.Away, o.OverUnder); err != nil {
			return fmt.Errorf("odds: %w", err)
		}
	}

	m := d.Match
	tag, err := tx.Exec(ctx, `
		UPDATE matches SET
			status=$2, status_detail=$3, home_score=$4, away_score=$5, home_pens=$6, away_pens=$7,
			attendance=COALESCE($8, attendance),
			venue = CASE WHEN $9 <> '' THEN $9 ELSE venue END,
			detail_fetches=detail_fetches+1, detail_errors=0, detail_last_error=NULL,
			detail_fetched_at=$10, detail_due_at=$11, updated_at=now()
		WHERE id=$1`,
		id, m.Status, m.StatusDetail, m.HomeScore, m.AwayScore, m.HomePens, m.AwayPens, d.Attendance, m.Venue, now, nextDue)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("match %s not found", id)
	}
	return tx.Commit(ctx)
}

// FailDetail records a failed fetch and when to retry (nil to give up).
func (s *Store) FailDetail(ctx context.Context, id string, cause error, retryAt *time.Time) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE matches SET detail_errors=detail_errors+1, detail_last_error=$2, detail_due_at=$3, updated_at=now()
		WHERE id=$1`, id, cause.Error(), retryAt)
	return err
}

// ActiveDays returns, per league, the fixture days holding matches that are
// under way or about to be: not finished, and kicking off between from and to.
func (s *Store) ActiveDays(ctx context.Context, from, to time.Time) (map[string][]model.Day, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT league_id, fixture_day FROM matches
		WHERE status IN ('scheduled','live') AND kickoff BETWEEN $1 AND $2
		ORDER BY 1, 2`, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]model.Day{}
	for rows.Next() {
		var league string
		var day time.Time
		if err := rows.Scan(&league, &day); err != nil {
			return nil, err
		}
		out[league] = append(out[league], model.DayOf(day))
	}
	return out, rows.Err()
}

// LastRun returns when a periodic job last ran; zero time if never.
func (s *Store) LastRun(ctx context.Context, key string) (time.Time, error) {
	var t time.Time
	err := s.pool.QueryRow(ctx, `SELECT ran_at FROM ingest_state WHERE key=$1`, key).Scan(&t)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, nil
	}
	return t, err
}

func (s *Store) MarkRun(ctx context.Context, key string, at time.Time) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO ingest_state (key, ran_at) VALUES ($1,$2)
		ON CONFLICT (key) DO UPDATE SET ran_at=EXCLUDED.ran_at`, key, at)
	return err
}

type CrestJob struct {
	TeamID string
	URL    string
}

// CrestsWanted lists teams with no cached crest, or a stale one, that have
// not been tried since retryBefore.
func (s *Store) CrestsWanted(ctx context.Context, staleBefore, retryBefore time.Time, limit int) ([]CrestJob, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, crest_url FROM teams
		WHERE crest_url <> ''
		  AND (crest IS NULL OR crest_fetched_at < $1)
		  AND (crest_attempted_at IS NULL OR crest_attempted_at < $2)
		ORDER BY crest_attempted_at NULLS FIRST LIMIT $3`, staleBefore, retryBefore, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (CrestJob, error) {
		var j CrestJob
		err := r.Scan(&j.TeamID, &j.URL)
		return j, err
	})
}

// SaveCrest stores a crest; nil data records a failed attempt and keeps any
// crest already cached.
func (s *Store) SaveCrest(ctx context.Context, teamID string, data []byte, contentType string, now time.Time) error {
	if data == nil {
		_, err := s.pool.Exec(ctx, `UPDATE teams SET crest_attempted_at=$2 WHERE id=$1`, teamID, now)
		return err
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE teams SET crest=$2, crest_type=$3, crest_fetched_at=$4, crest_attempted_at=$4 WHERE id=$1`,
		teamID, data, contentType, now)
	return err
}

// MatchData is everything stored about one match that scoring reads.
type MatchData struct {
	ID         string
	LeagueID   string
	Season     int
	Round      string
	Kickoff    time.Time
	HomeTeamID string
	AwayTeamID string
	HomeScore  int
	AwayScore  int
	Shootout   bool
	HasDetail  bool
	Events     []model.Event // goals, cards and penalties only
	VARs       int
	Woodwork   int
	Stats      []model.Stat
	Odds       *model.Odds
	// Prior are the league's earlier results that season, for the table.
	Prior []PriorResult
	// Teams is how many sides play in this league season.
	Teams int
}

type PriorResult struct {
	HomeTeamID, AwayTeamID string
	HomeScore, AwayScore   int
}

// FinalMatchIDs lists finished matches that have a result and fetched
// detail, oldest first. Without detail there is nothing to score from.
func (s *Store) FinalMatchIDs(ctx context.Context) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id FROM matches
		WHERE status='final' AND home_score IS NOT NULL AND away_score IS NOT NULL
		  AND detail_fetched_at IS NOT NULL
		ORDER BY kickoff, id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// LoadMatchData reads one finished match for scoring.
func (s *Store) LoadMatchData(ctx context.Context, id string) (*MatchData, error) {
	d := &MatchData{ID: id}
	var homePens *int
	err := s.pool.QueryRow(ctx, `
		SELECT league_id, season, round, kickoff, home_team_id, away_team_id,
		       home_score, away_score, home_pens, detail_fetched_at IS NOT NULL
		FROM matches WHERE id=$1 AND status='final' AND home_score IS NOT NULL AND away_score IS NOT NULL`, id).
		Scan(&d.LeagueID, &d.Season, &d.Round, &d.Kickoff, &d.HomeTeamID, &d.AwayTeamID,
			&d.HomeScore, &d.AwayScore, &homePens, &d.HasDetail)
	if err != nil {
		return nil, err
	}
	d.Shootout = homePens != nil

	rows, err := s.pool.Query(ctx, `
		SELECT kind, raw_type, period, clock_seconds, clock_display, side, shootout
		FROM match_events
		WHERE match_id=$1 AND kind IN ('goal','own_goal','penalty_goal','penalty_miss','red')
		ORDER BY seq`, id)
	if err != nil {
		return nil, err
	}
	if d.Events, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (model.Event, error) {
		var e model.Event
		err := r.Scan(&e.Kind, &e.RawType, &e.Period, &e.ClockSeconds, &e.ClockDisplay, &e.Side, &e.Shootout)
		return e, err
	}); err != nil {
		return nil, err
	}

	if err := s.pool.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE kind='var'), count(*) FILTER (WHERE kind='woodwork')
		FROM match_commentary WHERE match_id=$1`, id).Scan(&d.VARs, &d.Woodwork); err != nil {
		return nil, err
	}

	rows, err = s.pool.Query(ctx, `SELECT side, name, value FROM match_stats WHERE match_id=$1`, id)
	if err != nil {
		return nil, err
	}
	if d.Stats, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (model.Stat, error) {
		var st model.Stat
		err := r.Scan(&st.Side, &st.Name, &st.Value)
		return st, err
	}); err != nil {
		return nil, err
	}

	var o model.Odds
	err = s.pool.QueryRow(ctx, `SELECT source, home_ml, draw_ml, away_ml, over_under FROM match_odds WHERE match_id=$1`, id).
		Scan(&o.Source, &o.Home, &o.Draw, &o.Away, &o.OverUnder)
	switch {
	case err == nil:
		d.Odds = &o
	case !errors.Is(err, pgx.ErrNoRows):
		return nil, err
	}

	rows, err = s.pool.Query(ctx, `
		SELECT home_team_id, away_team_id, home_score, away_score FROM matches
		WHERE league_id=$1 AND season=$2 AND status='final' AND kickoff < $3
		  AND home_score IS NOT NULL AND away_score IS NOT NULL`, d.LeagueID, d.Season, d.Kickoff)
	if err != nil {
		return nil, err
	}
	if d.Prior, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (PriorResult, error) {
		var p PriorResult
		err := r.Scan(&p.HomeTeamID, &p.AwayTeamID, &p.HomeScore, &p.AwayScore)
		return p, err
	}); err != nil {
		return nil, err
	}

	err = s.pool.QueryRow(ctx, `
		SELECT count(*) FROM (
			SELECT home_team_id FROM matches WHERE league_id=$1 AND season=$2
			UNION SELECT away_team_id FROM matches WHERE league_id=$1 AND season=$2) t`,
		d.LeagueID, d.Season).Scan(&d.Teams)
	return d, err
}

// ScoreRow is a stored score. Nil components could not be computed.
type ScoreRow struct {
	MatchID                          string
	Version                          string
	Drama, Quality, Stakes, Surprise *float64
	Total                            float64
	Verdict                          string
	Detail                           []byte // JSON
}

func (s *Store) SaveScore(ctx context.Context, r ScoreRow) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO scores (match_id, version, drama, quality, stakes, surprise, total, verdict, detail, computed_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,now())
		ON CONFLICT (match_id, version) DO UPDATE SET
			drama=EXCLUDED.drama, quality=EXCLUDED.quality, stakes=EXCLUDED.stakes, surprise=EXCLUDED.surprise,
			total=EXCLUDED.total, verdict=EXCLUDED.verdict, detail=EXCLUDED.detail, computed_at=now()`,
		r.MatchID, r.Version, r.Drama, r.Quality, r.Stakes, r.Surprise, r.Total, r.Verdict, r.Detail)
	return err
}
