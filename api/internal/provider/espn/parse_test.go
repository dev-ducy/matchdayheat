package espn

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/dev-ducy/matchdayheat/api/internal/model"
)

func load(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParseScoreboard(t *testing.T) {
	fd, err := parseScoreboard(load(t, "scoreboard.json"), "eng.1")
	if err != nil {
		t.Fatal(err)
	}
	if len(fd.Matches) != 2 {
		t.Fatalf("got %d matches, want 2", len(fd.Matches))
	}
	m := fd.Matches[0]
	if m.ID != "401878758" || m.LeagueID != "eng.1" || m.Season != 2026 {
		t.Errorf("identity wrong: %+v", m)
	}
	if m.Home.Name != "Leeds United" || m.Away.Name != "Tottenham Hotspur" {
		t.Errorf("teams wrong: %q v %q", m.Home.Name, m.Away.Name)
	}
	if m.Status != model.StatusFinal || m.HomeScore == nil || *m.HomeScore != 1 || *m.AwayScore != 0 {
		t.Errorf("result wrong: status=%s home=%v away=%v", m.Status, m.HomeScore, m.AwayScore)
	}
	if got := m.Kickoff.Format("2006-01-02T15:04Z"); got != "2026-11-07T12:30Z" {
		t.Errorf("kickoff = %s", got)
	}
	if !strings.HasPrefix(m.Home.CrestURL, "https://a.espncdn.com/") {
		t.Errorf("crest url = %q", m.Home.CrestURL)
	}
	if len(fd.Calendar) != 4 || fd.Calendar[0].String() != "2026-08-21" {
		t.Errorf("calendar = %v", fd.Calendar)
	}
	if fd.SeasonEnd.String() != "2027-06-01" {
		t.Errorf("season end = %s", fd.SeasonEnd)
	}
}

// Cup competitions publish a calendar of stages, not days. That must read as
// "unknown" so the caller falls back to checking every day.
func TestParseScoreboardCupCalendar(t *testing.T) {
	fd, err := parseScoreboard(load(t, "scoreboard_cup.json"), "uefa.champions")
	if err != nil {
		t.Fatal(err)
	}
	if len(fd.Calendar) != 0 {
		t.Errorf("calendar = %v, want empty", fd.Calendar)
	}
	if fd.SeasonEnd == (model.Day{}) {
		t.Error("season end missing")
	}
}

func TestParseSummary(t *testing.T) {
	d, err := parseSummary(load(t, "summary.json"), "eng.1")
	if err != nil {
		t.Fatal(err)
	}
	if d.Match.ID != "401878758" || d.Match.Status != model.StatusFinal {
		t.Errorf("match wrong: %+v", d.Match)
	}
	if d.Attendance == nil || *d.Attendance != 36924 {
		t.Errorf("attendance = %v", d.Attendance)
	}

	count := map[string]int{}
	for _, e := range d.Events {
		count[e.Kind]++
	}
	if count[model.KindGoal] != 1 {
		t.Errorf("goals = %d, want 1 (kinds: %v)", count[model.KindGoal], count)
	}
	for _, e := range d.Events {
		if e.Kind != model.KindGoal {
			continue
		}
		if e.Side != model.SideHome || e.Player != "Noah Okafor" || e.Period != 2 || e.ClockSeconds != 4712 || e.ClockDisplay != "79'" {
			t.Errorf("goal parsed wrong: %+v", e)
		}
	}
	if count[model.KindYellow] == 0 || count[model.KindSub] == 0 || count[model.KindPeriod] == 0 {
		t.Errorf("missing expected kinds: %v", count)
	}

	if len(d.Commentary) != 118 {
		t.Errorf("commentary = %d lines, want 118", len(d.Commentary))
	}
	ckinds := map[string]int{}
	sided := 0
	for _, c := range d.Commentary {
		ckinds[c.Kind]++
		if c.Side != "" {
			sided++
		}
		if c.Text == "" {
			t.Errorf("commentary line %d has no text", c.Seq)
		}
	}
	for _, k := range []string{model.KindShotOn, model.KindShotOff, model.KindShotBlocked, model.KindCorner, model.KindFoul, model.KindOffside} {
		if ckinds[k] == 0 {
			t.Errorf("no commentary of kind %s: %v", k, ckinds)
		}
	}
	if sided < len(d.Commentary)/2 {
		t.Errorf("only %d of %d commentary lines attributed to a side", sided, len(d.Commentary))
	}

	stats := map[string]float64{}
	for _, s := range d.Stats {
		stats[s.Side+"/"+s.Name] = s.Value
	}
	for _, k := range []string{"home/totalShots", "away/totalShots", "home/possessionPct", "away/shotsOnTarget", "home/saves"} {
		if _, ok := stats[k]; !ok {
			t.Errorf("stat %s missing", k)
		}
	}
	if p := stats["home/possessionPct"] + stats["away/possessionPct"]; p < 99 || p > 101 {
		t.Errorf("possession sums to %v", p)
	}

	if d.Odds == nil || d.Odds.Home != 180 || d.Odds.Draw != 235 || d.Odds.Away != 155 {
		t.Errorf("odds = %+v", d.Odds)
	}
}

func TestTrimSummary(t *testing.T) {
	out, err := trimSummary(load(t, "summary.json"))
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(out, &top); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"news", "standings", "odds"} {
		if _, ok := top[k]; ok {
			t.Errorf("%s should have been dropped", k)
		}
	}
	for _, k := range []string{"header", "keyEvents", "commentary", "boxscore", "pickcenter"} {
		if _, ok := top[k]; !ok {
			t.Errorf("%s should have been kept", k)
		}
	}
	// The archive must still parse to the same detail.
	if _, err := parseSummary(out, "eng.1"); err != nil {
		t.Errorf("trimmed payload no longer parses: %v", err)
	}
}

func TestKindOf(t *testing.T) {
	cases := []struct {
		slug, text string
		scoring    bool
		want       string
	}{
		{"goal", "", true, model.KindGoal},
		{"goal---header", "", true, model.KindGoal},
		{"own-goal", "", true, model.KindOwnGoal},
		{"penalty---scored", "", true, model.KindPenaltyGoal},
		{"penalty---missed", "", false, model.KindPenaltyMiss},
		{"penalty---saved", "", false, model.KindPenaltyMiss},
		{"yellow-card", "", false, model.KindYellow},
		{"red-card", "", false, model.KindRed},
		{"substitution", "", false, model.KindSub},
		{"var---goal-disallowed", "", false, model.KindVAR},
		{"shot-on-target", "Attempt saved.", false, model.KindShotOn},
		{"shot-off-target", "Attempt missed.", false, model.KindShotOff},
		{"shot-off-target", "Player hits the bar with a header.", false, model.KindWoodwork},
		{"shot-off-target", "Player hits the left post.", false, model.KindWoodwork},
		{"shot-blocked", "", false, model.KindShotBlocked},
		{"corner-awarded", "", false, model.KindCorner},
		{"handball", "", false, model.KindFoul},
		{"offside", "", false, model.KindOffside},
		{"halftime", "", false, model.KindPeriod},
		{"start-2nd-half", "", false, model.KindPeriod},
		{"goal-kick", "", false, model.KindOther},
		{"something-new", "", false, model.KindOther},
	}
	for _, c := range cases {
		if got := kindOf(c.slug, c.text, c.scoring); got != c.want {
			t.Errorf("kindOf(%q, %q, %v) = %s, want %s", c.slug, c.text, c.scoring, got, c.want)
		}
	}
}

func TestMapStatus(t *testing.T) {
	mk := func(name, state string, completed bool) jsStatus {
		var s jsStatus
		s.Type.Name, s.Type.State, s.Type.Completed = name, state, completed
		return s
	}
	cases := []struct {
		in   jsStatus
		want string
	}{
		{mk("STATUS_SCHEDULED", "pre", false), model.StatusScheduled},
		{mk("STATUS_FIRST_HALF", "in", false), model.StatusLive},
		{mk("STATUS_FULL_TIME", "post", true), model.StatusFinal},
		{mk("STATUS_FINAL_PEN", "post", true), model.StatusFinal},
		{mk("STATUS_POSTPONED", "post", false), model.StatusPostponed},
		{mk("STATUS_CANCELED", "post", false), model.StatusCanceled},
		{mk("STATUS_ABANDONED", "post", false), model.StatusCanceled},
	}
	for _, c := range cases {
		if got := mapStatus(c.in); got != c.want {
			t.Errorf("mapStatus(%s/%s) = %s, want %s", c.in.Type.Name, c.in.Type.State, got, c.want)
		}
	}
}

func TestScheduledMatchHasNoScore(t *testing.T) {
	body := []byte(`{"events":[{"id":"1","date":"2026-12-01T20:00Z","season":{"year":2026},"competitions":[{
		"date":"2026-12-01T20:00Z","status":{"type":{"name":"STATUS_SCHEDULED","state":"pre","completed":false}},
		"competitors":[{"homeAway":"home","score":"0","team":{"id":"10","displayName":"A"}},
		               {"homeAway":"away","score":"0","team":{"id":"20","displayName":"B"}}]}]}]}`)
	fd, err := parseScoreboard(body, "eng.1")
	if err != nil || len(fd.Matches) != 1 {
		t.Fatalf("parse: %v, %d matches", err, len(fd.Matches))
	}
	if m := fd.Matches[0]; m.HomeScore != nil || m.AwayScore != nil {
		t.Errorf("scheduled match carries a score: %v-%v", m.HomeScore, m.AwayScore)
	}
}
