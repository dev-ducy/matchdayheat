// Package provider defines what a match-data source must supply.
package provider

import (
	"context"

	"github.com/dev-ducy/matchdayheat/api/internal/model"
)

type Provider interface {
	Name() string
	// Fixtures returns the league's matches on one day.
	Fixtures(ctx context.Context, leagueID string, day model.Day) (*model.FixtureDay, error)
	// Detail returns a match's events, stats and commentary, plus the payload
	// to archive (already trimmed of parts we will never use).
	Detail(ctx context.Context, leagueID, matchID string) (*model.Detail, []byte, error)
	// Crest downloads a team crest from a URL this provider handed out.
	Crest(ctx context.Context, url string) (data []byte, contentType string, err error)
}
