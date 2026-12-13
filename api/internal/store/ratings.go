package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// RatingCounts is how many viewers gave a match each verdict, one per address.
type RatingCounts struct{ MustWatch, WorthIt, Background, Skip int }

func (c RatingCounts) Total() int { return c.MustWatch + c.WorthIt + c.Background + c.Skip }

// ErrTooMany is returned when one address has used up its browsers for a match.
var ErrTooMany = errors.New("too many ratings from this address")

// maxDevicesPerAddr bounds the rows one address can store for one match: room
// for a household, no room for a script inventing browser ids.
const maxDevicesPerAddr = 5

// RatingSalt is the secret mixed into address hashes, created with the schema.
func (s *Store) RatingSalt(ctx context.Context) ([]byte, error) {
	var v string
	err := s.pool.QueryRow(ctx, `SELECT value FROM settings WHERE key='rating_salt'`).Scan(&v)
	return []byte(v), err
}

// SaveRating records one browser's rating of a match, replacing its earlier
// one. addrHash may be nil when the caller's address is unknown.
func (s *Store) SaveRating(ctx context.Context, matchID, deviceID, verdict string, addrHash []byte) error {
	tag, err := s.pool.Exec(ctx, `
		INSERT INTO ratings (match_id, device_id, verdict, addr_hash)
		SELECT $1, $2::uuid, $3, $4::bytea
		WHERE $4::bytea IS NULL OR $5 > (
			SELECT count(*) FROM ratings WHERE match_id=$1 AND addr_hash=$4::bytea AND device_id<>$2::uuid)
		ON CONFLICT (match_id, device_id) DO UPDATE
			SET verdict=EXCLUDED.verdict, addr_hash=EXCLUDED.addr_hash, updated_at=now()`,
		matchID, deviceID, verdict, addrHash, maxDevicesPerAddr)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrTooMany
	}
	return err
}

// RatingCell is one cell of the model-against-viewers table, with the mean
// component scores of the matches in it.
type RatingCell struct {
	Model, Rated                     string
	N                                int
	Drama, Quality, Stakes, Surprise *float64
}

// RatingReport compares viewers' ratings with the verdicts of one weights
// version. It is the evidence for the next calibration.
func (s *Store) RatingReport(ctx context.Context, version string) ([]RatingCell, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT s.verdict, r.verdict, count(*), avg(s.drama), avg(s.quality), avg(s.stakes), avg(s.surprise)
		FROM counted_ratings r JOIN scores s ON s.match_id = r.match_id AND s.version = $1
		GROUP BY 1, 2 ORDER BY 1, 2`, version)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (RatingCell, error) {
		var c RatingCell
		err := r.Scan(&c.Model, &c.Rated, &c.N, &c.Drama, &c.Quality, &c.Stakes, &c.Surprise)
		return c, err
	})
}

// RatingVolume is the recent flow of ratings, for spotting a flood.
type RatingVolume struct {
	Total, LastHour, LastDay int
	BusiestLastHour          int // most ratings received by a single match
}

func (s *Store) RatingVolume(ctx context.Context) (RatingVolume, error) {
	var v RatingVolume
	err := s.pool.QueryRow(ctx, `
		SELECT count(*),
		       count(*) FILTER (WHERE updated_at > now() - interval '1 hour'),
		       count(*) FILTER (WHERE updated_at > now() - interval '1 day'),
		       COALESCE((SELECT max(n) FROM (
		           SELECT count(*) AS n FROM ratings WHERE updated_at > now() - interval '1 hour' GROUP BY match_id) x), 0)
		FROM ratings`).Scan(&v.Total, &v.LastHour, &v.LastDay, &v.BusiestLastHour)
	return v, err
}

// BusyMatch is a match with many recent ratings: stored rows, and how many of
// them count once addresses are collapsed.
type BusyMatch struct {
	ID, Home, Away string
	Rows, Counted  int
}

func (s *Store) BusiestRated(ctx context.Context, since time.Time, limit int) ([]BusyMatch, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT m.id, h.short_name, a.short_name, count(*),
		       (SELECT count(*) FROM counted_ratings c WHERE c.match_id = m.id)
		FROM ratings r JOIN matches m ON m.id = r.match_id
		JOIN teams h ON h.id = m.home_team_id JOIN teams a ON a.id = m.away_team_id
		WHERE r.updated_at >= $1
		GROUP BY m.id, h.short_name, a.short_name ORDER BY 4 DESC, m.id LIMIT $2`, since, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (BusyMatch, error) {
		var b BusyMatch
		err := r.Scan(&b.ID, &b.Home, &b.Away, &b.Rows, &b.Counted)
		return b, err
	})
}

// PurgeRatings deletes ratings for one match, or those made at or after a
// time, or both together. It refuses to delete everything.
func (s *Store) PurgeRatings(ctx context.Context, matchID string, since time.Time) (int64, error) {
	if matchID == "" && since.IsZero() {
		return 0, errors.New("purge needs a match or a time")
	}
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM ratings WHERE ($1 = '' OR match_id = $1) AND ($2::timestamptz IS NULL OR updated_at >= $2)`,
		matchID, nullTime(since))
	return tag.RowsAffected(), err
}

func nullTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}
