package espn

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/dev-ducy/matchdayheat/api/internal/model"
)

// num accepts a JSON number or a numeric string; ESPN uses both for the same
// field depending on the endpoint.
type num struct {
	v  float64
	ok bool
}

func (n *num) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(strings.Trim(string(b), `"`))
	s = strings.TrimSuffix(s, "%")
	if s == "" || s == "null" {
		return nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return nil // unparseable means absent, not fatal
	}
	n.v, n.ok = f, true
	return nil
}

func (n num) intPtr() *int {
	if !n.ok {
		return nil
	}
	i := int(n.v)
	return &i
}

type jsStatus struct {
	Type struct {
		Name      string `json:"name"`
		State     string `json:"state"`
		Completed bool   `json:"completed"`
	} `json:"type"`
}

type jsTeam struct {
	ID               string `json:"id"`
	DisplayName      string `json:"displayName"`
	ShortDisplayName string `json:"shortDisplayName"`
	Abbreviation     string `json:"abbreviation"`
	Color            string `json:"color"`
	AlternateColor   string `json:"alternateColor"`
	Logo             string `json:"logo"`
	Logos            []struct {
		Href string `json:"href"`
	} `json:"logos"`
}

type jsCompetitor struct {
	ID            string `json:"id"`
	HomeAway      string `json:"homeAway"`
	Score         num    `json:"score"`
	ShootoutScore num    `json:"shootoutScore"`
	Team          jsTeam `json:"team"`
}

type jsCompetition struct {
	Date   string   `json:"date"`
	Status jsStatus `json:"status"`
	Venue  struct {
		FullName string `json:"fullName"`
	} `json:"venue"`
	Competitors []jsCompetitor `json:"competitors"`
}

type jsScoreboard struct {
	Leagues []struct {
		Season struct {
			EndDate string `json:"endDate"`
		} `json:"season"`
		Calendar json.RawMessage `json:"calendar"`
	} `json:"leagues"`
	Events []struct {
		ID     string `json:"id"`
		Date   string `json:"date"`
		Season struct {
			Year int    `json:"year"`
			Slug string `json:"slug"`
		} `json:"season"`
		Competitions []jsCompetition `json:"competitions"`
	} `json:"events"`
}

type jsClock struct {
	Value        num    `json:"value"`
	DisplayValue string `json:"displayValue"`
}

type jsPlay struct {
	Type struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"type"`
	Text   string `json:"text"`
	Period struct {
		Number int `json:"number"`
	} `json:"period"`
	Clock jsClock `json:"clock"`
	Team  struct {
		ID          string `json:"id"`
		DisplayName string `json:"displayName"`
	} `json:"team"`
	Participants []struct {
		Athlete struct {
			DisplayName string `json:"displayName"`
		} `json:"athlete"`
	} `json:"participants"`
	ScoringPlay bool `json:"scoringPlay"`
	Shootout    bool `json:"shootout"`
}

type jsOdds struct {
	Provider struct {
		Name string `json:"name"`
	} `json:"provider"`
	OverUnder    num `json:"overUnder"`
	HomeTeamOdds struct {
		MoneyLine num `json:"moneyLine"`
	} `json:"homeTeamOdds"`
	AwayTeamOdds struct {
		MoneyLine num `json:"moneyLine"`
	} `json:"awayTeamOdds"`
	DrawOdds struct {
		MoneyLine num `json:"moneyLine"`
	} `json:"drawOdds"`
}

type jsSummary struct {
	Header struct {
		ID     string `json:"id"`
		Season struct {
			Year int `json:"year"`
		} `json:"season"`
		Competitions []jsCompetition `json:"competitions"`
	} `json:"header"`
	GameInfo struct {
		Venue struct {
			FullName string `json:"fullName"`
		} `json:"venue"`
		Attendance num `json:"attendance"`
	} `json:"gameInfo"`
	KeyEvents  []jsPlay `json:"keyEvents"`
	Commentary []struct {
		Sequence num     `json:"sequence"`
		Time     jsClock `json:"time"`
		Text     string  `json:"text"`
		Play     *jsPlay `json:"play"`
	} `json:"commentary"`
	Boxscore struct {
		Teams []struct {
			Team struct {
				ID string `json:"id"`
			} `json:"team"`
			Statistics []struct {
				Name         string `json:"name"`
				DisplayValue num    `json:"displayValue"`
			} `json:"statistics"`
		} `json:"teams"`
	} `json:"boxscore"`
	Pickcenter []jsOdds `json:"pickcenter"`
	Odds       []jsOdds `json:"odds"`
}

func parseTime(s string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04Z07:00"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

func mapStatus(s jsStatus) string {
	name := strings.ToUpper(s.Type.Name)
	switch {
	case strings.Contains(name, "POSTPONED"), strings.Contains(name, "DELAYED") && s.Type.State == "pre":
		return model.StatusPostponed
	case strings.Contains(name, "CANCEL"), strings.Contains(name, "ABANDON"):
		return model.StatusCanceled
	case s.Type.State == "post" && s.Type.Completed:
		return model.StatusFinal
	case s.Type.State == "in":
		return model.StatusLive
	case s.Type.State == "post":
		// Over but not completed: suspended or awarded. Not a result we score.
		return model.StatusCanceled
	}
	return model.StatusScheduled
}

func toTeam(t jsTeam) model.Team {
	crest := t.Logo
	if crest == "" && len(t.Logos) > 0 {
		crest = t.Logos[0].Href
	}
	short := t.ShortDisplayName
	if short == "" {
		short = t.DisplayName
	}
	return model.Team{
		ID: t.ID, Name: t.DisplayName, ShortName: short, Abbrev: t.Abbreviation,
		Color: strings.ToLower(t.Color), AltColor: strings.ToLower(t.AlternateColor), CrestURL: crest,
	}
}

// toMatch builds a Match from a competition. ok is false when the payload
// lacks what we need to identify the fixture.
func toMatch(id, leagueID string, season int, round, fallbackDate string, c jsCompetition) (model.Match, bool) {
	var home, away *jsCompetitor
	for i := range c.Competitors {
		switch c.Competitors[i].HomeAway {
		case "home":
			home = &c.Competitors[i]
		case "away":
			away = &c.Competitors[i]
		}
	}
	date := c.Date
	if date == "" {
		date = fallbackDate
	}
	kickoff, ok := parseTime(date)
	if id == "" || home == nil || away == nil || !ok || home.Team.ID == "" || away.Team.ID == "" {
		return model.Match{}, false
	}
	m := model.Match{
		ID: id, LeagueID: leagueID, Season: season, Round: round, Kickoff: kickoff,
		Status: mapStatus(c.Status), StatusDetail: c.Status.Type.Name,
		Home: toTeam(home.Team), Away: toTeam(away.Team), Venue: c.Venue.FullName,
	}
	// A scheduled match reports "0"-"0"; only trust scores once play started.
	if m.Status == model.StatusLive || m.Status == model.StatusFinal {
		m.HomeScore, m.AwayScore = home.Score.intPtr(), away.Score.intPtr()
		if strings.Contains(strings.ToUpper(m.StatusDetail), "PEN") {
			m.HomePens, m.AwayPens = home.ShootoutScore.intPtr(), away.ShootoutScore.intPtr()
		}
	}
	return m, true
}

func parseScoreboard(body []byte, leagueID string) (*model.FixtureDay, error) {
	var sb jsScoreboard
	if err := json.Unmarshal(body, &sb); err != nil {
		return nil, fmt.Errorf("espn: scoreboard: %w", err)
	}
	out := &model.FixtureDay{}
	if len(sb.Leagues) > 0 {
		if t, ok := parseTime(sb.Leagues[0].Season.EndDate); ok {
			out.SeasonEnd = model.DayOf(t)
		}
		// Domestic leagues send a list of date strings. Cups send a list of
		// stage objects, which we treat as "calendar unknown".
		var days []string
		if json.Unmarshal(sb.Leagues[0].Calendar, &days) == nil {
			for _, s := range days {
				if t, ok := parseTime(s); ok {
					out.Calendar = append(out.Calendar, model.DayOf(t))
				}
			}
		}
	}
	for _, e := range sb.Events {
		if len(e.Competitions) == 0 {
			continue
		}
		if m, ok := toMatch(e.ID, leagueID, e.Season.Year, e.Season.Slug, e.Date, e.Competitions[0]); ok {
			out.Matches = append(out.Matches, m)
		}
	}
	return out, nil
}

// kindOf maps ESPN's play type to our event kinds. Order matters: the more
// specific labels are tested first.
func kindOf(slug, text string, scoring bool) string {
	s := strings.ToLower(slug)
	t := strings.ToLower(text)
	has := func(sub string) bool { return strings.Contains(s, sub) }
	switch {
	case strings.HasPrefix(s, "var"), has("video-review"):
		return model.KindVAR
	case has("own-goal"):
		return model.KindOwnGoal
	case has("penalty"):
		switch {
		case has("scored"), scoring:
			return model.KindPenaltyGoal
		case has("missed"), has("saved"):
			return model.KindPenaltyMiss
		}
		return model.KindOther
	case has("red-card"):
		return model.KindRed
	case has("yellow-card"):
		return model.KindYellow
	case has("substitution"):
		return model.KindSub
	case has("woodwork"),
		has("shot") && strings.Contains(t, "hits the") && (strings.Contains(t, "bar") || strings.Contains(t, "post")):
		return model.KindWoodwork
	case has("shot-on-target"), has("save"):
		return model.KindShotOn
	case has("shot-off-target"):
		return model.KindShotOff
	case has("shot-blocked"):
		return model.KindShotBlocked
	case has("goal-kick"):
		return model.KindOther
	case has("goal"), scoring:
		return model.KindGoal
	case has("corner"):
		return model.KindCorner
	case has("foul"), has("handball"):
		return model.KindFoul
	case has("offside"):
		return model.KindOffside
	case s == "kickoff", s == "halftime", strings.HasPrefix(s, "start-"), strings.HasPrefix(s, "end-"):
		return model.KindPeriod
	}
	return model.KindOther
}

func toEvent(seq int, p jsPlay, fallbackText string, fallbackClock jsClock, m model.Match) model.Event {
	clock := p.Clock
	if !clock.Value.ok && clock.DisplayValue == "" {
		clock = fallbackClock
	}
	text := p.Text
	if text == "" {
		text = fallbackText
	}
	e := model.Event{
		Seq: seq, RawType: p.Type.Type, Period: p.Period.Number,
		ClockSeconds: int(clock.Value.v), ClockDisplay: clock.DisplayValue,
		Text: text, Shootout: p.Shootout,
		Kind: kindOf(p.Type.Type, text, p.ScoringPlay),
	}
	if e.RawType == "" {
		e.RawType = p.Type.Text
	}
	switch {
	case p.Team.ID != "" && p.Team.ID == m.Home.ID, p.Team.ID == "" && p.Team.DisplayName != "" && p.Team.DisplayName == m.Home.Name:
		e.Side = model.SideHome
	case p.Team.ID != "" && p.Team.ID == m.Away.ID, p.Team.ID == "" && p.Team.DisplayName != "" && p.Team.DisplayName == m.Away.Name:
		e.Side = model.SideAway
	}
	if len(p.Participants) > 0 {
		e.Player = p.Participants[0].Athlete.DisplayName
	}
	return e
}

func parseSummary(body []byte, leagueID string) (*model.Detail, error) {
	var s jsSummary
	if err := json.Unmarshal(body, &s); err != nil {
		return nil, fmt.Errorf("espn: summary: %w", err)
	}
	if len(s.Header.Competitions) == 0 {
		return nil, fmt.Errorf("espn: summary has no competition")
	}
	m, ok := toMatch(s.Header.ID, leagueID, s.Header.Season.Year, "", "", s.Header.Competitions[0])
	if !ok {
		return nil, fmt.Errorf("espn: summary %q is missing teams or kickoff", s.Header.ID)
	}
	if m.Venue == "" {
		m.Venue = s.GameInfo.Venue.FullName
	}
	d := &model.Detail{Match: m, Attendance: s.GameInfo.Attendance.intPtr()}

	for i, p := range s.KeyEvents {
		d.Events = append(d.Events, toEvent(i, p, "", jsClock{}, m))
	}
	for i, c := range s.Commentary {
		var p jsPlay
		if c.Play != nil {
			p = *c.Play
		}
		d.Commentary = append(d.Commentary, toEvent(i, p, c.Text, c.Time, m))
	}
	for _, t := range s.Boxscore.Teams {
		side := ""
		switch t.Team.ID {
		case m.Home.ID:
			side = model.SideHome
		case m.Away.ID:
			side = model.SideAway
		default:
			continue
		}
		for _, st := range t.Statistics {
			if st.Name != "" && st.DisplayValue.ok {
				d.Stats = append(d.Stats, model.Stat{Side: side, Name: st.Name, Value: st.DisplayValue.v})
			}
		}
	}
	for _, o := range append(s.Pickcenter, s.Odds...) {
		if o.HomeTeamOdds.MoneyLine.ok && o.AwayTeamOdds.MoneyLine.ok && o.DrawOdds.MoneyLine.ok {
			odds := &model.Odds{
				Source: o.Provider.Name,
				Home:   o.HomeTeamOdds.MoneyLine.v, Draw: o.DrawOdds.MoneyLine.v, Away: o.AwayTeamOdds.MoneyLine.v,
			}
			if o.OverUnder.ok {
				ou := o.OverUnder.v
				odds.OverUnder = &ou
			}
			d.Odds = odds
			break
		}
	}
	return d, nil
}

// dropKeys are parts of a summary we never score from and can rebuild or do
// without: editorial content, and tables derivable from our own match rows.
var dropKeys = []string{
	"news", "article", "videos", "broadcasts", "standings",
	"lastFiveGames", "seasonseries", "leaders", "meta",
}

// trimSummary returns the payload to archive.
func trimSummary(body []byte) ([]byte, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(body, &top); err != nil {
		return nil, fmt.Errorf("espn: summary: %w", err)
	}
	for _, k := range dropKeys {
		delete(top, k)
	}
	// "odds" repeats "pickcenter" with sportsbook links attached.
	if pc := bytes.TrimSpace(top["pickcenter"]); len(pc) > 2 {
		delete(top, "odds")
	}
	out, err := json.Marshal(top)
	if err != nil {
		return nil, err
	}
	// PostgreSQL's jsonb rejects the NUL escape.
	return bytes.ReplaceAll(out, []byte(`\u0000`), nil), nil
}
