package score

import (
	"math"
	"testing"
)

func goals(spec ...float64) []Goal {
	// Positive minute: home goal. Negative: away goal.
	var out []Goal
	for _, m := range spec {
		out = append(out, Goal{Timed{Minute: math.Abs(m), Home: m > 0}})
	}
	return out
}

func final(gs []Goal) (h, a int) {
	for _, g := range gs {
		if g.Home {
			h++
		} else {
			a++
		}
	}
	return
}

func scored(gs []Goal, mod func(*Input)) Result {
	in := Input{Goals: gs}
	in.HomeScore, in.AwayScore = final(gs)
	in.Stats = &Stats{ShotsHome: 12, ShotsAway: 10, OnTargetHome: 4, OnTargetAway: 3}
	in.Odds = &Odds{Home: 150, Draw: 230, Away: 180, OverUnder: 2.5}
	if mod != nil {
		mod(&in)
	}
	return V2.Score(in)
}

func TestOutcomeSumsToOne(t *testing.T) {
	for _, diff := range []int{-2, 0, 1} {
		p := outcome(diff, 1.3, 0.9)
		if s := p.Home + p.Draw + p.Away; math.Abs(s-1) > 1e-6 {
			t.Errorf("diff %d: probabilities sum to %v", diff, s)
		}
	}
	if p := outcome(1, 0, 0); p.Home != 1 {
		t.Errorf("leading with no time left should be certain, got %+v", p)
	}
}

func TestImpliedProbsAndFit(t *testing.T) {
	p, ok := impliedProbs(-150, 280, 400)
	if !ok || math.Abs(p.Home+p.Draw+p.Away-1) > 1e-9 || p.Home < p.Away {
		t.Fatalf("implied = %+v ok=%v", p, ok)
	}
	r := fitRates(p, 2.7)
	got := outcome(0, r.Home, r.Away)
	if math.Abs((got.Home-got.Away)-(p.Home-p.Away)) > 0.01 {
		t.Errorf("fit misses market: market %+v, model %+v", p, got)
	}
	if math.Abs(r.Home+r.Away-2.7) > 1e-6 || r.Home <= r.Away {
		t.Errorf("rates = %+v", r)
	}
	if _, ok := impliedProbs(0, 0, 0); ok {
		t.Error("zero lines should be rejected")
	}
}

// The ordering the whole product rests on.
func TestDramaOrdering(t *testing.T) {
	goalless := scored(nil, nil)
	rout := scored(goals(5, 20, 38, 55, 70), nil) // 5-0, over by half time
	lateWinner := scored(goals(88), nil)          // 1-0, settled at the death
	// 0-2 down, won 3-2. Five goals need a realistic number of shots.
	comeback := scored(goals(-10, -30, 60, 75, 89), func(in *Input) {
		in.Stats = &Stats{ShotsHome: 16, ShotsAway: 13, OnTargetHome: 7, OnTargetAway: 6}
	})
	seesaw := scored(goals(12, -25, -40, 58, 71, -80, 90), nil)

	order := []struct {
		name string
		r    Result
	}{{"goalless", goalless}, {"rout", rout}, {"late winner", lateWinner}, {"comeback", comeback}}
	for i := 1; i < len(order); i++ {
		if order[i].r.Drama <= order[i-1].r.Drama {
			t.Errorf("%s (%.3f) should out-drama %s (%.3f)",
				order[i].name, order[i].r.Drama, order[i-1].name, order[i-1].r.Drama)
		}
	}
	if seesaw.Drama <= lateWinner.Drama {
		t.Errorf("seesaw %.3f should out-drama late winner %.3f", seesaw.Drama, lateWinner.Drama)
	}
	if comeback.Detail.LeadChanges != 1 || seesaw.Detail.LeadChanges != 2 {
		t.Errorf("lead changes: comeback %d (want 1), seesaw %d (want 2)", comeback.Detail.LeadChanges, seesaw.Detail.LeadChanges)
	}
	if comeback.Verdict != MustWatch {
		t.Errorf("a 3-2 comeback won at 89' is %s (total %.3f)", comeback.Verdict, comeback.Total)
	}
	if rout.Verdict == MustWatch {
		t.Errorf("a 5-0 settled by half time is must-watch (total %.3f)", rout.Total)
	}
}

// The same goal matters more the later it comes in a level game.
func TestLateGoalsCountMore(t *testing.T) {
	early, late := scored(goals(5), nil), scored(goals(85), nil)
	if late.Detail.Swing <= early.Detail.Swing {
		t.Errorf("85' winner swing %.3f should exceed 5' opener %.3f", late.Detail.Swing, early.Detail.Swing)
	}
	// A goal that changes nothing barely registers.
	fourth := scored(goals(10, 20, 30, 80), nil)
	third := scored(goals(10, 20, 30), nil)
	if d := fourth.Detail.Swing - third.Detail.Swing; d > 0.02 {
		t.Errorf("a fourth goal at 3-0 added %.3f swing", d)
	}
}

// A goalless match full of chances must beat a goalless match with none:
// this is exactly what the old goals-and-cards score could not do.
func TestQualityLiftsGoallessMatch(t *testing.T) {
	dull := scored(nil, func(in *Input) {
		in.Stats = &Stats{ShotsHome: 5, ShotsAway: 3, OnTargetHome: 1, OnTargetAway: 0}
	})
	lively := scored(nil, func(in *Input) {
		in.Stats = &Stats{ShotsHome: 19, ShotsAway: 16, OnTargetHome: 7, OnTargetAway: 6}
		in.Woodwork = 2
	})
	if lively.Quality < dull.Quality+0.5 {
		t.Errorf("quality: lively %.3f, dull %.3f", lively.Quality, dull.Quality)
	}
	if lively.Total <= dull.Total || dull.Verdict != Skip || lively.Verdict == Skip {
		t.Errorf("dull %s %.3f, lively %s %.3f", dull.Verdict, dull.Total, lively.Verdict, lively.Total)
	}
}

func TestRedCardAndPenaltyMissAddDrama(t *testing.T) {
	base := scored(goals(30), nil)
	red := scored(goals(30), func(in *Input) { in.Reds = []Card{{Timed{Minute: 50, Home: true}}} })
	miss := scored(goals(30), func(in *Input) { in.PenMisses = []Timed{{Minute: 80, Home: false}} })
	if red.Detail.Swing <= base.Detail.Swing {
		t.Errorf("red card for the leaders added no swing: %.3f vs %.3f", red.Detail.Swing, base.Detail.Swing)
	}
	if miss.Detail.Swing <= base.Detail.Swing {
		t.Errorf("missed equalising penalty added no swing: %.3f vs %.3f", miss.Detail.Swing, base.Detail.Swing)
	}
}

func TestMissingDataIsLeftOutNotZeroed(t *testing.T) {
	full := scored(goals(20, -60, 85), nil)
	bare := scored(goals(20, -60, 85), func(in *Input) { in.Stats, in.Odds = nil, nil })
	if !math.IsNaN(bare.Quality) || !math.IsNaN(bare.Surprise) {
		t.Errorf("missing components should be NaN: quality %v surprise %v", bare.Quality, bare.Surprise)
	}
	if bare.Total < full.Total-0.25 {
		t.Errorf("missing stats sank the total: %.3f vs %.3f", bare.Total, full.Total)
	}
}

func TestStakes(t *testing.T) {
	mk := func(hp, ap, played int) float64 {
		return scored(nil, func(in *Input) {
			in.Table = &Table{Teams: 20, HomePos: hp, AwayPos: ap, Played: played, TotalRounds: 38}
		}).Stakes
	}
	top, mid, bottom := mk(1, 2, 30), mk(9, 11, 30), mk(19, 20, 30)
	if !(top > bottom && bottom > mid) {
		t.Errorf("stakes: top %.3f, bottom %.3f, mid-table %.3f", top, bottom, mid)
	}
	if early := mk(1, 2, 8); early >= top {
		t.Errorf("first v second in October (%.3f) should matter less than in April (%.3f)", early, top)
	}
	if tooSoon := mk(1, 2, 3); tooSoon != mid {
		t.Errorf("table ignored before six games: got %.3f, want %.3f", tooSoon, mid)
	}
	cupFinal := scored(nil, func(in *Input) { in.RoundStake = 1.0 }).Stakes
	if cupFinal <= top-0.2 {
		t.Errorf("cup final stakes %.3f", cupFinal)
	}
}

func TestSurprise(t *testing.T) {
	odds := func(in *Input) { in.Odds = &Odds{Home: -400, Draw: 500, Away: 1000} }
	expected := scored(goals(10), odds)
	upset := scored(goals(-10), odds)
	if expected.Surprise != 0 || upset.Surprise < 0.8 {
		t.Errorf("surprise: favourite won %.3f, 10-to-1 shot won %.3f", expected.Surprise, upset.Surprise)
	}
}

func TestMinute(t *testing.T) {
	cases := []struct {
		period  int
		display string
		seconds int
		want    float64
	}{
		{1, "23'", 1340, 23},
		{1, "45'+3'", 2700, 45},
		{2, "79'", 4712, 79},
		{2, "90'+6'", 5400, 90},
		{2, "", 3000, 50},
		{3, "101'", 6060, 101},
		{2, "44'", 2640, 45}, // second-half event can't precede half time
	}
	for _, c := range cases {
		if got := Minute(c.period, c.display, c.seconds); got != c.want {
			t.Errorf("Minute(%d, %q, %d) = %v, want %v", c.period, c.display, c.seconds, got, c.want)
		}
	}
}

func TestExtraTimeAndShootout(t *testing.T) {
	r := scored(goals(40, -70, 108), func(in *Input) { in.Shootout = true })
	if !r.Detail.ExtraTime || !r.Detail.Shootout {
		t.Errorf("detail = %+v", r.Detail)
	}
	plain := scored(goals(40, -70), nil)
	if r.Drama <= plain.Drama {
		t.Errorf("extra time and penalties (%.3f) should out-drama the 1-1 it grew from (%.3f)", r.Drama, plain.Drama)
	}
}

func TestCrowd(t *testing.T) {
	if total, v := V2.Crowd(0.50, 0, 0, 0, 0); total != 0.50 || v != WorthIt {
		t.Errorf("no ratings must change nothing: %.3f %s", total, v)
	}
	// Two viewers are not a crowd, even on a borderline match.
	if _, v := V2.Crowd(0.58, 2, 0, 0, 0); v != WorthIt {
		t.Errorf("two ratings moved 0.58 to %s", v)
	}
	// Three are, and tip it.
	if _, v := V2.Crowd(0.58, 3, 0, 0, 0); v != MustWatch {
		t.Errorf("0.58 with three must_watch: %s", v)
	}
	// However many pile in, the verdict moves one step and no further.
	if _, v := V2.Crowd(0.10, 500, 0, 0, 0); v != Background {
		t.Errorf("500 must_watch ratings on a clear skip: %s, want background", v)
	}
	if _, v := V2.Crowd(0.90, 0, 0, 0, 500); v != WorthIt {
		t.Errorf("500 skip ratings on a clear must_watch: %s, want worth_it", v)
	}
	// Ratings matching the model's verdict leave it where it is.
	for _, c := range []struct {
		total          float64
		mw, wi, bg, sk int
		want           string
	}{{0.80, 9, 0, 0, 0, MustWatch}, {0.52, 0, 9, 0, 0, WorthIt}, {0.37, 0, 0, 9, 0, Background}, {0.10, 0, 0, 0, 9, Skip}} {
		if _, v := V2.Crowd(c.total, c.mw, c.wi, c.bg, c.sk); v != c.want {
			t.Errorf("agreeing ratings moved %s to %s", c.want, v)
		}
	}
}

func TestTableAndStature(t *testing.T) {
	table := func(home, away int) *Table {
		return &Table{Teams: 20, HomePos: home, AwayPos: away, Played: 15, TotalRounds: 38}
	}
	// Bottom beats top is a bigger upset than a draw, which beats the
	// expected result; mid-table sides trading wins is none at all.
	win := upset(Input{HomeScore: 1, AwayScore: 0, Table: table(18, 1)})
	draw := upset(Input{HomeScore: 1, AwayScore: 1, Table: table(18, 1)})
	lost := upset(Input{HomeScore: 0, AwayScore: 2, Table: table(18, 1)})
	if !(win > 0.9 && draw > 0.5 && draw < win && lost == 0) {
		t.Errorf("18th v 1st: win %.2f draw %.2f loss %.2f", win, draw, lost)
	}
	if u := upset(Input{HomeScore: 2, AwayScore: 1, Table: table(10, 9)}); u > 0.1 {
		t.Errorf("neighbours in the table: %.2f", u)
	}
	// A big club dropping points to a smaller one counts wherever they sit.
	if u := upset(Input{HomeScore: 1, AwayScore: 1, Table: table(9, 10), HomeBig: true}); u < 0.35 {
		t.Errorf("big club held at home: %.2f", u)
	}
	if u := upset(Input{HomeScore: 3, AwayScore: 0, Table: table(9, 10), HomeBig: true}); u > 0.1 {
		t.Errorf("big club winning as expected: %.2f", u)
	}
	// Surprise works from the table alone when there are no odds.
	if r := V2.Score(Input{HomeScore: 1, AwayScore: 0, Table: table(18, 1)}); !(r.Surprise > 0.9) {
		t.Errorf("no odds: surprise %.2f", r.Surprise)
	}

	// Stakes: a big club near the bottom outranks the same fixture without
	// one, and two big clubs meeting is a big match on its own.
	plain := stakes(Input{Table: table(19, 9)}, Probs{}, false)
	crisis := stakes(Input{Table: table(19, 9), HomeBig: true}, Probs{}, false)
	settled := stakes(Input{Table: table(4, 9), HomeBig: true}, Probs{}, false)
	if !(crisis > plain+0.3 && crisis > settled+0.3) {
		t.Errorf("stakes: crisis %.2f, plain %.2f, big club in 4th %.2f", crisis, plain, settled)
	}
	if s := stakes(Input{Table: table(8, 9), HomeBig: true, AwayBig: true}, Probs{}, false); s < 0.65 {
		t.Errorf("two big clubs: %.2f", s)
	}
}
