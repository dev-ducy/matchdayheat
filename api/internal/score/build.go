package score

import (
	"context"
	"encoding/json"
	"math"
	"sort"
	"strings"

	"github.com/dev-ducy/matchdayheat/api/internal/model"
	"github.com/dev-ducy/matchdayheat/api/internal/store"
)

// cupStakes rates knockout rounds by how much rides on them. A round label
// matches if it contains the key; the first match in this order wins.
var cupStakes = []struct {
	label string
	stake float64
}{
	{"semi", 0.9}, {"quarter", 0.8}, {"final", 1.0},
	{"round-of-16", 0.7}, {"playoff", 0.6}, {"league-phase", 0.4}, {"group", 0.4},
	{"qualif", 0.2}, {"preliminary", 0.1},
}

// IsCup reports whether a league is a knockout competition, where a league
// table says little about what a match means.
func IsCup(leagueID string) bool { return strings.HasPrefix(leagueID, "uefa.") }

// bigClubs are the sides a league's season is traditionally told through, by
// provider team id: England's "big six" and their counterparts elsewhere. It
// is a judgement about stature, not form, and changes rarely.
var bigClubs = map[string]bool{
	"359": true, "363": true, "364": true, "382": true, "360": true, "367": true, // Arsenal, Chelsea, Liverpool, Man City, Man United, Tottenham
	"86": true, "83": true, "1068": true, // Real Madrid, Barcelona, Atlético Madrid
	"132": true, "124": true, // Bayern Munich, Borussia Dortmund
	"111": true, "110": true, "103": true, "114": true, "104": true, // Juventus, Inter, Milan, Napoli, Roma
	"160": true, "176": true, "167": true, // Paris Saint-Germain, Marseille, Lyon
}

// BuildInput assembles a scorer input from stored match data.
func BuildInput(d *store.MatchData) Input {
	in := Input{
		HomeScore: d.HomeScore, AwayScore: d.AwayScore, Shootout: d.Shootout,
		VARs: d.VARs, Woodwork: d.Woodwork,
		HomeBig: bigClubs[d.HomeTeamID], AwayBig: bigClubs[d.AwayTeamID],
	}

	var ownGoals []int // indexes into in.Goals
	for _, e := range d.Events {
		if e.Shootout || e.Period >= 5 {
			continue
		}
		t := Timed{Minute: Minute(e.Period, e.ClockDisplay, e.ClockSeconds), Home: e.Side == model.SideHome}
		switch e.Kind {
		case model.KindGoal, model.KindPenaltyGoal:
			in.Goals = append(in.Goals, Goal{t})
		case model.KindOwnGoal:
			ownGoals = append(ownGoals, len(in.Goals))
			in.Goals = append(in.Goals, Goal{t})
		case model.KindRed:
			in.Reds = append(in.Reds, Card{t})
		case model.KindPenaltyMiss:
			in.PenMisses = append(in.PenMisses, t)
		}
	}
	// Providers disagree on whether an own goal is filed under the scorer's
	// side or the side it counted for. The final score settles it.
	if len(ownGoals) > 0 && !tallies(in.Goals, d.HomeScore, d.AwayScore) {
		for _, i := range ownGoals {
			in.Goals[i].Home = !in.Goals[i].Home
		}
		if !tallies(in.Goals, d.HomeScore, d.AwayScore) {
			for _, i := range ownGoals {
				in.Goals[i].Home = !in.Goals[i].Home
			}
		}
	}

	if d.HasDetail {
		stat := map[string]float64{}
		for _, s := range d.Stats {
			stat[s.Side+"/"+s.Name] = s.Value
		}
		if _, ok := stat["home/totalShots"]; ok {
			in.Stats = &Stats{
				ShotsHome: stat["home/totalShots"], ShotsAway: stat["away/totalShots"],
				OnTargetHome: stat["home/shotsOnTarget"], OnTargetAway: stat["away/shotsOnTarget"],
			}
		}
	}
	if o := d.Odds; o != nil {
		in.Odds = &Odds{Home: o.Home, Draw: o.Draw, Away: o.Away}
		if o.OverUnder != nil {
			in.Odds.OverUnder = *o.OverUnder
		}
	}

	if IsCup(d.LeagueID) {
		round := strings.ToLower(d.Round)
		for _, c := range cupStakes {
			if strings.Contains(round, c.label) {
				in.RoundStake = c.stake
				break
			}
		}
	} else {
		in.Table = table(d)
	}
	return in
}

// GoalsMatchScore reports whether the goal events account for the final
// score. When they do not, the timeline is incomplete and drama is unreliable.
func GoalsMatchScore(in Input) bool { return tallies(in.Goals, in.HomeScore, in.AwayScore) }

func tallies(goals []Goal, home, away int) bool {
	h, a := 0, 0
	for _, g := range goals {
		if g.Home {
			h++
		} else {
			a++
		}
	}
	return h == home && a == away
}

func table(d *store.MatchData) *Table {
	type row struct{ pts, gd, gf, played int }
	rows := map[string]*row{}
	get := func(id string) *row {
		if rows[id] == nil {
			rows[id] = &row{}
		}
		return rows[id]
	}
	get(d.HomeTeamID)
	get(d.AwayTeamID)
	for _, p := range d.Prior {
		h, a := get(p.HomeTeamID), get(p.AwayTeamID)
		h.played++
		a.played++
		h.gf, a.gf = h.gf+p.HomeScore, a.gf+p.AwayScore
		h.gd, a.gd = h.gd+p.HomeScore-p.AwayScore, a.gd+p.AwayScore-p.HomeScore
		switch {
		case p.HomeScore > p.AwayScore:
			h.pts += 3
		case p.HomeScore < p.AwayScore:
			a.pts += 3
		default:
			h.pts++
			a.pts++
		}
	}
	ids := make([]string, 0, len(rows))
	for id := range rows {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		x, y := rows[ids[i]], rows[ids[j]]
		if x.pts != y.pts {
			return x.pts > y.pts
		}
		if x.gd != y.gd {
			return x.gd > y.gd
		}
		if x.gf != y.gf {
			return x.gf > y.gf
		}
		return ids[i] < ids[j]
	})
	pos := map[string]int{}
	for i, id := range ids {
		pos[id] = i + 1
	}
	h, a := rows[d.HomeTeamID], rows[d.AwayTeamID]
	teams := d.Teams
	if teams < len(rows) {
		teams = len(rows)
	}
	return &Table{
		Teams: teams, HomePos: pos[d.HomeTeamID], AwayPos: pos[d.AwayTeamID],
		HomePts: h.pts, AwayPts: a.pts,
		Played: min(h.played, a.played), TotalRounds: rounds(d.LeagueID, teams),
	}
}

// rounds is how many matches each team plays in a season. Most leagues are a
// double round robin; MLS plays a fixed 34 whatever its size.
func rounds(leagueID string, teams int) int {
	if leagueID == "usa.1" {
		return 34
	}
	return 2 * (teams - 1)
}

// Row converts a result for storage.
func Row(matchID string, r Result) (store.ScoreRow, error) {
	detail, err := json.Marshal(r.Detail)
	if err != nil {
		return store.ScoreRow{}, err
	}
	opt := func(v float64) *float64 {
		if math.IsNaN(v) {
			return nil
		}
		return &v
	}
	return store.ScoreRow{
		MatchID: matchID, Version: r.Version,
		Drama: opt(r.Drama), Quality: opt(r.Quality), Stakes: opt(r.Stakes), Surprise: opt(r.Surprise),
		Total: r.Total, Verdict: r.Verdict, Detail: detail,
	}, nil
}

// ScoreMatch loads, scores and stores one finished match.
func ScoreMatch(ctx context.Context, st *store.Store, w Weights, id string) (Result, Input, error) {
	d, err := st.LoadMatchData(ctx, id)
	if err != nil {
		return Result{}, Input{}, err
	}
	in := BuildInput(d)
	res := w.Score(in)
	row, err := Row(id, res)
	if err != nil {
		return res, in, err
	}
	return res, in, st.SaveScore(ctx, row)
}
