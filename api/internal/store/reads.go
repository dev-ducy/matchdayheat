package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dev-ducy/matchdayheat/api/internal/model"
)

// ErrNotFound is returned when a requested row does not exist.
var ErrNotFound = errors.New("not found")

func (s *Store) Leagues(ctx context.Context) ([]model.League, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, name, country, sort FROM leagues WHERE enabled ORDER BY sort, id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (model.League, error) {
		var l model.League
		err := r.Scan(&l.ID, &l.Name, &l.Country, &l.Sort)
		return l, err
	})
}

// MatchView is a match with its teams and, if scored, its result under one
// weights version. It carries spoilers: the API layer decides what to release.
type MatchView struct {
	model.Match
	Attendance *int
	Scored     bool
	Verdict    string
	Total      float64
	Drama      *float64
	Quality    *float64
	Stakes     *float64
	Surprise   *float64
	Detail     []byte // JSON, score.Detail
	Ratings    RatingCounts
}

const matchViewSelect = `
	SELECT m.id, m.league_id, m.season, m.round, m.kickoff, m.status, m.status_detail,
	       m.home_score, m.away_score, m.home_pens, m.away_pens, m.venue, m.attendance,
	       h.id, h.name, h.short_name, h.abbreviation, h.color, h.alt_color,
	       a.id, a.name, a.short_name, a.abbreviation, a.color, a.alt_color,
	       s.match_id IS NOT NULL, COALESCE(s.verdict,''), COALESCE(s.total,0),
	       s.drama, s.quality, s.stakes, s.surprise, s.detail,
	       COALESCE(rt.mw,0), COALESCE(rt.wi,0), COALESCE(rt.bg,0), COALESCE(rt.sk,0)
	FROM matches m
	JOIN teams h ON h.id = m.home_team_id
	JOIN teams a ON a.id = m.away_team_id
	LEFT JOIN scores s ON s.match_id = m.id AND s.version = $1
	LEFT JOIN LATERAL (
		SELECT count(*) FILTER (WHERE verdict='must_watch') AS mw, count(*) FILTER (WHERE verdict='worth_it') AS wi,
		       count(*) FILTER (WHERE verdict='background') AS bg, count(*) FILTER (WHERE verdict='skip') AS sk
		FROM counted_ratings c WHERE c.match_id = m.id
	) rt ON true`

func scanMatchView(r pgx.CollectableRow) (MatchView, error) {
	var v MatchView
	err := r.Scan(&v.ID, &v.LeagueID, &v.Season, &v.Round, &v.Kickoff, &v.Status, &v.StatusDetail,
		&v.HomeScore, &v.AwayScore, &v.HomePens, &v.AwayPens, &v.Venue, &v.Attendance,
		&v.Home.ID, &v.Home.Name, &v.Home.ShortName, &v.Home.Abbrev, &v.Home.Color, &v.Home.AltColor,
		&v.Away.ID, &v.Away.Name, &v.Away.ShortName, &v.Away.Abbrev, &v.Away.Color, &v.Away.AltColor,
		&v.Scored, &v.Verdict, &v.Total, &v.Drama, &v.Quality, &v.Stakes, &v.Surprise, &v.Detail,
		&v.Ratings.MustWatch, &v.Ratings.WorthIt, &v.Ratings.Background, &v.Ratings.Skip)
	return v, err
}

// Matches lists a league's matches kicking off in [from, to).
func (s *Store) Matches(ctx context.Context, version, league string, from, to time.Time) ([]MatchView, error) {
	rows, err := s.pool.Query(ctx, matchViewSelect+`
		WHERE m.league_id=$2 AND m.kickoff >= $3 AND m.kickoff < $4
		ORDER BY m.kickoff, m.id`, version, league, from, to)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanMatchView)
}

func (s *Store) Match(ctx context.Context, version, id string) (*MatchView, error) {
	rows, err := s.pool.Query(ctx, matchViewSelect+` WHERE m.id=$2`, version, id)
	if err != nil {
		return nil, err
	}
	v, err := pgx.CollectExactlyOneRow(rows, scanMatchView)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &v, err
}

// Kickoffs lists a league's kickoff times in [from, to), for the calendar.
func (s *Store) Kickoffs(ctx context.Context, league string, from, to time.Time) ([]time.Time, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT kickoff FROM matches
		WHERE league_id=$1 AND kickoff >= $2 AND kickoff < $3 AND status NOT IN ('postponed','canceled')
		ORDER BY kickoff`, league, from, to)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[time.Time])
}

// Timeline returns a match's key events and stats, for the reveal.
func (s *Store) Timeline(ctx context.Context, id string) ([]model.Event, []model.Stat, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT seq, kind, period, clock_seconds, clock_display, side, player, shootout
		FROM match_events WHERE match_id=$1 AND kind NOT IN ('period','other') ORDER BY seq`, id)
	if err != nil {
		return nil, nil, err
	}
	events, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (model.Event, error) {
		var e model.Event
		err := r.Scan(&e.Seq, &e.Kind, &e.Period, &e.ClockSeconds, &e.ClockDisplay, &e.Side, &e.Player, &e.Shootout)
		return e, err
	})
	if err != nil {
		return nil, nil, err
	}
	rows, err = s.pool.Query(ctx, `SELECT side, name, value FROM match_stats WHERE match_id=$1 ORDER BY name, side`, id)
	if err != nil {
		return nil, nil, err
	}
	stats, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (model.Stat, error) {
		var st model.Stat
		err := r.Scan(&st.Side, &st.Name, &st.Value)
		return st, err
	})
	return events, stats, err
}

type Crest struct {
	Data        []byte
	ContentType string
	FetchedAt   time.Time
}

func (s *Store) Crest(ctx context.Context, teamID string) (*Crest, error) {
	var c Crest
	err := s.pool.QueryRow(ctx, `
		SELECT crest, crest_type, crest_fetched_at FROM teams WHERE id=$1 AND crest IS NOT NULL`, teamID).
		Scan(&c.Data, &c.ContentType, &c.FetchedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &c, err
}
