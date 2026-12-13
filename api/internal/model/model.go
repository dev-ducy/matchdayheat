// Package model holds the provider-neutral types the rest of the service
// works with. Nothing outside internal/provider should see a provider's JSON.
package model

import "time"

// Match status values.
const (
	StatusScheduled = "scheduled"
	StatusLive      = "live"
	StatusFinal     = "final"
	StatusPostponed = "postponed"
	StatusCanceled  = "canceled"
)

// Event kinds. RawType on Event keeps the provider's own label so kinds can
// be re-derived if this mapping changes.
const (
	KindGoal        = "goal"
	KindOwnGoal     = "own_goal"
	KindPenaltyGoal = "penalty_goal"
	KindPenaltyMiss = "penalty_miss"
	KindYellow      = "yellow"
	KindRed         = "red"
	KindSub         = "sub"
	KindVAR         = "var"
	KindPeriod      = "period"
	KindShotOn      = "shot_on"
	KindShotOff     = "shot_off"
	KindShotBlocked = "shot_blocked"
	KindWoodwork    = "woodwork"
	KindCorner      = "corner"
	KindFoul        = "foul"
	KindOffside     = "offside"
	KindOther       = "other"
)

const (
	SideHome = "home"
	SideAway = "away"
)

type League struct {
	ID      string
	Name    string
	Country string
	Sort    int
}

type Team struct {
	ID        string
	Name      string
	ShortName string
	Abbrev    string
	Color     string
	AltColor  string
	CrestURL  string
}

type Match struct {
	ID           string
	LeagueID     string
	Season       int
	Round        string
	Kickoff      time.Time
	Status       string
	StatusDetail string
	Home         Team
	Away         Team
	HomeScore    *int
	AwayScore    *int
	HomePens     *int
	AwayPens     *int
	Venue        string
}

// Day is a calendar date as the provider buckets fixtures (no time zone).
type Day struct {
	Year  int
	Month time.Month
	Day   int
}

func DayOf(t time.Time) Day {
	y, m, d := t.Date()
	return Day{y, m, d}
}

func (d Day) Time() time.Time { return time.Date(d.Year, d.Month, d.Day, 0, 0, 0, 0, time.UTC) }
func (d Day) String() string  { return d.Time().Format("2006-01-02") }
func (d Day) Compact() string { return d.Time().Format("20060102") }
func (d Day) AddDays(n int) Day {
	return DayOf(d.Time().AddDate(0, 0, n))
}
func (d Day) Before(o Day) bool { return d.Time().Before(o.Time()) }
func (d Day) After(o Day) bool  { return d.Time().After(o.Time()) }

// FixtureDay is one day's fixtures for a league, plus what the provider told
// us about the surrounding season.
type FixtureDay struct {
	Matches []Match
	// Calendar lists the days in the season that have fixtures, when the
	// provider supplies it. Empty means unknown, not "no fixtures".
	Calendar []Day
	// SeasonEnd is the last day of the season the requested day falls in.
	// Zero when unknown.
	SeasonEnd Day
}

type Event struct {
	Seq          int
	Kind         string
	RawType      string
	Period       int
	ClockSeconds int
	ClockDisplay string
	Side         string
	Player       string
	Text         string
	Shootout     bool
}

type Stat struct {
	Side  string
	Name  string
	Value float64
}

// Odds are pre-match American moneylines.
type Odds struct {
	Source    string
	Home      float64
	Draw      float64
	Away      float64
	OverUnder *float64
}

// Detail is everything known about a finished match beyond the fixture row.
type Detail struct {
	Match      Match
	Attendance *int
	Events     []Event
	Commentary []Event
	Stats      []Stat
	Odds       *Odds
}
