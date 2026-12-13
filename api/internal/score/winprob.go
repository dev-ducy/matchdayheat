package score

import "math"

// Probs is the chance of each result: home win, draw, away win.
type Probs struct{ Home, Draw, Away float64 }

// distance is the total variation distance between two forecasts: how far a
// single event moved the expected result, from 0 (not at all) to 1.
func distance(a, b Probs) float64 {
	return 0.5 * (math.Abs(a.Home-b.Home) + math.Abs(a.Draw-b.Draw) + math.Abs(a.Away-b.Away))
}

func poisson(k int, mean float64) float64 {
	if mean <= 0 {
		if k == 0 {
			return 1
		}
		return 0
	}
	lg, _ := math.Lgamma(float64(k + 1))
	return math.Exp(float64(k)*math.Log(mean) - mean - lg)
}

// outcome gives the result probabilities when the home side currently leads
// by diff and the sides are expected to score meanHome and meanAway more
// goals, each independently Poisson.
func outcome(diff int, meanHome, meanAway float64) Probs {
	const maxGoals = 12
	var ph, pa [maxGoals + 1]float64
	for i := 0; i <= maxGoals; i++ {
		ph[i], pa[i] = poisson(i, meanHome), poisson(i, meanAway)
	}
	var p Probs
	for i := 0; i <= maxGoals; i++ {
		for j := 0; j <= maxGoals; j++ {
			w := ph[i] * pa[j]
			switch d := diff + i - j; {
			case d > 0:
				p.Home += w
			case d < 0:
				p.Away += w
			default:
				p.Draw += w
			}
		}
	}
	return p
}

// Rates are each side's expected goals over a full 90 minutes.
type Rates struct{ Home, Away float64 }

// defaultRates are league-average scoring rates, used when a match has no
// pre-match odds.
var defaultRates = Rates{Home: 1.50, Away: 1.20}

// impliedProbs turns American moneylines into probabilities with the
// bookmaker's margin removed. ok is false if a line is unusable.
func impliedProbs(home, draw, away float64) (Probs, bool) {
	conv := func(ml float64) float64 {
		switch {
		case ml >= 100:
			return 100 / (ml + 100)
		case ml <= -100:
			return -ml / (-ml + 100)
		}
		return 0
	}
	h, d, a := conv(home), conv(draw), conv(away)
	sum := h + d + a
	if h == 0 || d == 0 || a == 0 || sum < 0.9 || sum > 1.5 {
		return Probs{}, false
	}
	return Probs{h / sum, d / sum, a / sum}, true
}

// fitRates finds scoring rates whose forecast matches the market's home/away
// balance, for a given expected total number of goals.
func fitRates(market Probs, total float64) Rates {
	target := market.Home - market.Away
	rates := func(sup float64) Rates {
		return Rates{math.Max(0.05, (total+sup)/2), math.Max(0.05, (total-sup)/2)}
	}
	lo, hi := -total, total
	for i := 0; i < 40; i++ {
		mid := (lo + hi) / 2
		r := rates(mid)
		p := outcome(0, r.Home, r.Away)
		if p.Home-p.Away < target {
			lo = mid
		} else {
			hi = mid
		}
	}
	return rates((lo + hi) / 2)
}
