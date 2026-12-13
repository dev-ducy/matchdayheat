// Package score turns what happened in a match into a watchability verdict.
//
// A match is scored on four components, each from 0 to 1:
//
//	drama    how much the result was in play, and how late
//	quality  how much goalmouth action there was, goals or not
//	stakes   how much the match mattered before kickoff
//	surprise how unexpected the result was
//
// The weighted total is cut into four verdicts. Everything is deterministic
// and reads only stored data, so matches can be re-scored whenever the
// weights change.
package score

import (
	"math"
	"regexp"
	"sort"
	"strconv"
)

// Verdicts, best first.
const (
	MustWatch  = "must_watch"
	WorthIt    = "worth_it"
	Background = "background"
	Skip       = "skip"
)

// Input is everything the scorer needs to know about one finished match.
type Input struct {
	Goals      []Goal // regulation and extra time, in any order
	Reds       []Card
	PenMisses  []Timed // penalties missed or saved, shootouts excluded
	VARs       int
	Shootout   bool
	Stats      *Stats // nil when the provider had no match stats
	Woodwork   int
	Odds       *Odds // nil when there were no pre-match odds
	HomeScore  int
	AwayScore  int
	Table      *Table // nil when standings are not meaningful
	RoundStake float64
	Derby      bool
	// HomeBig and AwayBig mark the clubs a league's season is traditionally
	// told through. Their matches carry a story whatever the table says.
	HomeBig, AwayBig bool
}

type Timed struct {
	Minute float64 // 0-90 in regulation, 90-120 in extra time
	Home   bool
}
type Goal struct{ Timed }
type Card struct{ Timed }

type Stats struct {
	ShotsHome, ShotsAway       float64
	OnTargetHome, OnTargetAway float64
}

type Odds struct {
	Home, Draw, Away float64 // American moneylines
	OverUnder        float64 // 0 if unknown
}

// Table is where the two sides stood before kickoff.
type Table struct {
	Teams            int
	HomePos, AwayPos int // 1 is top
	HomePts, AwayPts int
	Played           int // matches played by the less-played side
	TotalRounds      int
}

// Result is a scored match. A component that could not be computed is NaN
// and is left out of the total.
type Result struct {
	Version  string
	Drama    float64
	Quality  float64
	Stakes   float64
	Surprise float64
	Total    float64
	Verdict  string
	Detail   Detail
}

// Detail keeps the intermediate numbers, for tuning and for hints.
type Detail struct {
	Swing       float64 `json:"swing"`      // summed forecast movement
	LateSwing   float64 `json:"late_swing"` // largest movement after 75'
	Tension     float64 `json:"tension"`    // share of the last half hour within a goal
	LeadChanges int     `json:"lead_changes"`
	FirstHalf   float64 `json:"first_half"` // share of swing before half time
	LastGoal    float64 `json:"last_goal"`  // minute of the final goal, 0 if none
	ExtraTime   bool    `json:"extra_time"`
	Shootout    bool    `json:"shootout"`
}

// Weights are the tunable numbers. Change them only together with Version.
type Weights struct {
	Version string

	Drama, Quality, Stakes, Surprise float64

	SwingScale float64 // swing at which drama's main term reaches ~63%
	RedOwn     float64 // scoring-rate multiplier for a side down to ten
	RedOpp     float64 // and for its opponent
	// Shot counts are scaled between a floor (scores 0) and a full mark
	// (scores 1), set near the 10th and 97th percentiles of real matches.
	OnTargetFloor, OnTargetFull float64
	ShotsFloor, ShotsFull       float64
	WoodworkFull                float64

	// Totals at or above each threshold earn the verdict.
	MustWatchAt, WorthItAt, BackgroundAt float64
}

// V2 keeps the first calibration's weights and adds league position and club
// stature to stakes and surprise: a big club in trouble, two big clubs
// meeting, and a side far down the table (or any side facing a big club)
// taking points.
//
// The first calibration (v1) was set on 2,512 matches from the 2025-26 and
// 2026-27 seasons across six competitions. Shot scales come from that data's
// percentiles, and the thresholds put roughly 11% of matches in must-watch,
// 24% in worth-it, 34% in background and 31% in skip. They have not yet been
// checked against anyone's judgement of real matches.
var V2 = Weights{
	Version: "v2",
	Drama:   0.50, Quality: 0.25, Stakes: 0.15, Surprise: 0.10,
	SwingScale: 1.1,
	RedOwn:     0.67, RedOpp: 1.25,
	OnTargetFloor: 4, OnTargetFull: 16, ShotsFloor: 16, ShotsFull: 40, WoodworkFull: 3,
	MustWatchAt: 0.60, WorthItAt: 0.45, BackgroundAt: 0.30,
}

func clamp(x float64) float64 { return math.Max(0, math.Min(1, x)) }

// Score scores one match.
func (w Weights) Score(in Input) Result {
	r := Result{Version: w.Version}

	rates, market, haveOdds := defaultRates, Probs{}, false
	if in.Odds != nil {
		if p, ok := impliedProbs(in.Odds.Home, in.Odds.Draw, in.Odds.Away); ok {
			total := 2.75
			if ou := in.Odds.OverUnder; ou >= 1.5 && ou <= 4.5 {
				total = ou + 0.2
			}
			rates, market, haveOdds = fitRates(p, total), p, true
		}
	}

	r.Drama, r.Detail = w.drama(in, rates)
	r.Quality = w.quality(in)
	r.Stakes = stakes(in, market, haveOdds)
	r.Surprise = math.NaN()
	if haveOdds {
		p := market.Draw
		switch {
		case in.HomeScore > in.AwayScore:
			p = market.Home
		case in.HomeScore < in.AwayScore:
			p = market.Away
		}
		// An even-money result is no surprise; a 10-to-1 shot is a full one.
		r.Surprise = clamp((-math.Log2(p) - 1) / 2.4)
	}
	// The table and the clubs' standing tell the same story to a viewer who
	// never looks at odds, so the larger of the two readings counts.
	if u := upset(in); u > 0 && (math.IsNaN(r.Surprise) || u > r.Surprise) {
		r.Surprise = u
	}

	var sum, weight float64
	for _, c := range []struct{ v, w float64 }{
		{r.Drama, w.Drama}, {r.Quality, w.Quality}, {r.Stakes, w.Stakes}, {r.Surprise, w.Surprise},
	} {
		if !math.IsNaN(c.v) {
			sum += c.v * c.w
			weight += c.w
		}
	}
	if weight > 0 {
		r.Total = sum / weight
	}
	r.Verdict = w.VerdictFor(r.Total)
	return r
}

// VerdictFor places a total on the four-step scale.
func (w Weights) VerdictFor(total float64) string {
	switch {
	case total >= w.MustWatchAt:
		return MustWatch
	case total >= w.WorthItAt:
		return WorthIt
	case total >= w.BackgroundAt:
		return Background
	}
	return Skip
}

// CrowdPrior is how many viewer ratings the model's own opinion is worth, and
// CrowdMin how many viewers it takes before ratings count at all. Together
// with the one-step limit below they keep a few people, or one person
// pretending to be a few, from deciding a verdict.
const (
	CrowdPrior = 3
	CrowdMin   = 3
)

var steps = []string{Skip, Background, WorthIt, MustWatch}

func step(verdict string) int {
	for i, v := range steps {
		if v == verdict {
			return i
		}
	}
	return 0
}

// Crowd folds viewers' ratings into the model's total. Each rating counts as
// the middle of its verdict's band, and the model counts as CrowdPrior
// ratings at its own total. Fewer than CrowdMin ratings change nothing, and
// however many there are, the verdict moves at most one step from the model's.
func (w Weights) Crowd(total float64, mustWatch, worthIt, background, skip int) (float64, string) {
	n := mustWatch + worthIt + background + skip
	if n < CrowdMin {
		return total, w.VerdictFor(total)
	}
	sum := float64(mustWatch)*(w.MustWatchAt+1)/2 +
		float64(worthIt)*(w.WorthItAt+w.MustWatchAt)/2 +
		float64(background)*(w.BackgroundAt+w.WorthItAt)/2 +
		float64(skip)*w.BackgroundAt/2
	blended := (CrowdPrior*total + sum) / float64(CrowdPrior+n)
	own, crowd := step(w.VerdictFor(total)), step(w.VerdictFor(blended))
	crowd = max(own-1, min(own+1, crowd))
	return blended, steps[crowd]
}

type moment struct {
	minute float64
	kind   int // 0 goal, 1 red card, 2 penalty miss
	home   bool
}

// drama walks the match in order, tracking a forecast of the result, and
// adds up how far each goal, red card and missed penalty moved it.
func (w Weights) drama(in Input, rates Rates) (float64, Detail) {
	var d Detail
	d.Shootout = in.Shootout

	var ms []moment
	for _, g := range in.Goals {
		ms = append(ms, moment{g.Minute, 0, g.Home})
	}
	for _, c := range in.Reds {
		ms = append(ms, moment{c.Minute, 1, c.Home})
	}
	for _, p := range in.PenMisses {
		ms = append(ms, moment{p.Minute, 2, p.Home})
	}
	sort.SliceStable(ms, func(i, j int) bool { return ms[i].minute < ms[j].minute })

	diff := 0
	multH, multA := 1.0, 1.0
	forecast := func(diff int, minute float64, mh, ma float64) Probs {
		left := math.Max(0, 90-minute) / 90
		return outcome(diff, rates.Home*mh*left, rates.Away*ma*left)
	}
	lead := func(diff int) int {
		switch {
		case diff > 0:
			return 1
		case diff < 0:
			return -1
		}
		return 0
	}
	lastLeader := 0
	var firstHalf float64
	// closeUntil is how much of [from, to] fell in the last half hour with the
	// match within a goal.
	closeUntil := func(from, to float64, diff int) float64 {
		lo, hi := math.Max(from, 60), math.Min(to, 90)
		if hi <= lo || diff > 1 || diff < -1 {
			return 0
		}
		weight := 1.0
		if diff != 0 {
			weight = 0.7 // a one-goal game is tense, a level one more so
		}
		return (hi - lo) * weight
	}
	var tense, prev float64

	for _, m := range ms {
		if m.minute > 90 {
			// Extra time: every goal is decisive, so each scores a flat swing.
			d.ExtraTime = true
			if m.kind == 0 {
				d.Swing += 0.5
				d.LateSwing = math.Max(d.LateSwing, 0.5)
				d.LastGoal = m.minute
				if m.home {
					diff++
				} else {
					diff--
				}
			}
			continue
		}
		tense += closeUntil(prev, m.minute, diff)
		prev = m.minute

		before := forecast(diff, m.minute, multH, multA)
		var moved float64
		switch m.kind {
		case 0:
			if m.home {
				diff++
			} else {
				diff--
			}
			moved = distance(before, forecast(diff, m.minute, multH, multA))
			d.LastGoal = m.minute
			if l := lead(diff); l != 0 && lastLeader != 0 && l != lastLeader {
				d.LeadChanges++
			}
			if l := lead(diff); l != 0 {
				lastLeader = l
			}
		case 1:
			if m.home {
				multH, multA = multH*w.RedOwn, multA*w.RedOpp
			} else {
				multA, multH = multA*w.RedOwn, multH*w.RedOpp
			}
			moved = distance(before, forecast(diff, m.minute, multH, multA))
		case 2:
			// A missed penalty counts for half of what scoring it would have.
			alt := diff + 1
			if !m.home {
				alt = diff - 1
			}
			moved = 0.5 * distance(before, forecast(alt, m.minute, multH, multA))
		}
		d.Swing += moved
		if m.minute <= 45 {
			firstHalf += moved
		}
		if m.minute >= 75 {
			d.LateSwing = math.Max(d.LateSwing, moved)
		}
	}
	tense += closeUntil(prev, 90, diff)
	d.Tension = tense / 30
	if in.Shootout {
		d.Swing += 0.4
		d.LateSwing = math.Max(d.LateSwing, 0.4)
	}
	d.Swing += 0.03 * math.Min(2, float64(in.VARs))
	if d.Swing > 0 {
		d.FirstHalf = firstHalf / d.Swing
	}

	score := 0.70*(1-math.Exp(-d.Swing/w.SwingScale)) + 0.15*d.Tension + 0.15*math.Min(1, d.LateSwing/0.5)
	return clamp(score), d
}

func (w Weights) quality(in Input) float64 {
	if in.Stats == nil {
		return math.NaN()
	}
	s := in.Stats
	onTarget := s.OnTargetHome + s.OnTargetAway
	shots := s.ShotsHome + s.ShotsAway
	if shots == 0 {
		return math.NaN() // stats present but empty: treat as missing
	}
	// A match where both sides threaten beats one-way traffic.
	balance := math.Min(s.OnTargetHome, s.OnTargetAway) / math.Max(1, math.Max(s.OnTargetHome, s.OnTargetAway))
	scale := func(x, floor, full float64) float64 { return clamp((x - floor) / (full - floor)) }
	return clamp(0.45*scale(onTarget, w.OnTargetFloor, w.OnTargetFull) +
		0.20*scale(shots, w.ShotsFloor, w.ShotsFull) +
		0.15*math.Min(1, float64(in.Woodwork)/w.WoodworkFull) +
		0.20*balance)
}

// stakes uses only what was known before kickoff.
func stakes(in Input, market Probs, haveOdds bool) float64 {
	closeness := 0.5
	if haveOdds {
		// An even contest scores 1; a 5-to-1-on favourite scores 0.
		closeness = clamp(1 - (math.Max(market.Home, market.Away)-0.36)/0.47)
	}
	base := in.RoundStake
	if t := in.Table; t != nil && t.Teams >= 10 && t.Played >= 6 {
		top := clamp(1 - float64(t.HomePos+t.AwayPos-3)/10)
		fromBottom := (t.Teams - t.HomePos) + (t.Teams - t.AwayPos)
		bottom := 0.7 * clamp(1-float64(fromBottom-1)/10)
		clash := math.Max(top, bottom)
		// The same fixture matters more in April than in October.
		progress := 0.6
		if t.TotalRounds > 0 {
			progress += 0.4 * clamp(float64(t.Played)/float64(t.TotalRounds))
		}
		base = math.Max(base, clash*progress)
		// A big club in the bottom half is a story every week, and more of
		// one the further it has sunk: 19th of 20 is as high as stakes go.
		for _, side := range []struct {
			big bool
			pos int
		}{{in.HomeBig, t.HomePos}, {in.AwayBig, t.AwayPos}} {
			if half := t.Teams / 2; side.big && side.pos > half {
				crisis := clamp(float64(side.pos-half) / float64(half-1))
				base = math.Max(base, 0.5+0.5*crisis)
			}
		}
	}
	if in.HomeBig && in.AwayBig {
		base = math.Max(base, 0.75)
	}
	if in.Derby {
		base = math.Max(base, 0.8)
	}
	return clamp(0.75*base + 0.25*closeness)
}

// upset rates a result against the table and the clubs' standing, 0 to 1. A
// side well below its opponent taking points is an upset in proportion to the
// gap, and so is anyone outside the big clubs taking points off one of them.
// A draw is worth 60% of a win.
func upset(in Input) float64 {
	// lead is +1 when the home side got the better of it, -1 away, 0 drawn.
	lead := 0
	switch {
	case in.HomeScore > in.AwayScore:
		lead = 1
	case in.HomeScore < in.AwayScore:
		lead = -1
	}
	// For a given underdog (home or away), how much of an upset was this?
	share := func(underdogHome bool) float64 {
		switch {
		case lead == 0:
			return 0.6
		case (lead == 1) == underdogHome:
			return 1
		}
		return 0
	}
	var u float64
	if t := in.Table; t != nil && t.Teams >= 10 && t.Played >= 6 && t.HomePos != t.AwayPos {
		gap := t.HomePos - t.AwayPos // positive: home is the lower side
		underdogHome := gap > 0
		if gap < 0 {
			gap = -gap
		}
		// Fourteen places apart is as big as a gap gets in practice.
		u = clamp(float64(gap)/(0.75*float64(t.Teams-1))) * share(underdogHome)
	}
	if in.HomeBig != in.AwayBig {
		u = math.Max(u, 0.65*share(in.AwayBig))
	}
	return u
}

var clockRE = regexp.MustCompile(`^(\d+)'?(?:\+(\d+))?`)

// Minute converts a provider clock to match minutes. Stoppage time is folded
// into the end of its period, so 45'+3' is 45 and 90'+6' is 90: for the
// forecast, what matters is how much of the match is left.
func Minute(period int, display string, seconds int) float64 {
	base := float64(seconds) / 60
	if m := clockRE.FindStringSubmatch(display); m != nil {
		n, _ := strconv.Atoi(m[1])
		base = float64(n)
	}
	limit := map[int]float64{1: 45, 2: 90, 3: 105, 4: 120}[period]
	if limit == 0 {
		limit = 120
	}
	floor := map[int]float64{2: 45, 3: 90, 4: 105}[period]
	return math.Max(floor, math.Min(base, limit))
}
