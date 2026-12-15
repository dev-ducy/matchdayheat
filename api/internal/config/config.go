// Package config reads settings from the environment.
package config

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/dev-ducy/matchdayheat/api/internal/model"
)

// knownLeagues are the competitions we have names for. MH_LEAGUES picks a
// subset by id.
var knownLeagues = []model.League{
	{ID: "eng.1", Name: "Premier League", Country: "England", Sort: 1},
	{ID: "esp.1", Name: "La Liga", Country: "Spain", Sort: 2},
	{ID: "ger.1", Name: "Bundesliga", Country: "Germany", Sort: 3},
	{ID: "ita.1", Name: "Serie A", Country: "Italy", Sort: 4},
	{ID: "fra.1", Name: "Ligue 1", Country: "France", Sort: 5},
	{ID: "uefa.champions", Name: "Champions League", Country: "Europe", Sort: 6},
	{ID: "usa.1", Name: "MLS", Country: "United States", Sort: 7},
}

var analyticsID = regexp.MustCompile(`^(G|GTM)-[A-Z0-9]{4,20}$`)

type Config struct {
	DatabaseURL     string
	Leagues         []model.League
	ESPNMinInterval time.Duration
	FixturesEvery   time.Duration
	LivePollEvery   time.Duration
	TickEvery       time.Duration
	MetricsAddr     string
	ListenAddr      string
	Analytics       string // GA4 measurement id or Tag Manager container id; empty for none
}

func Load() (Config, error) {
	c := Config{
		DatabaseURL: os.Getenv("DATABASE_URL"),
		MetricsAddr: env("MH_METRICS_ADDR", ":9090"),
		ListenAddr:  env("MH_LISTEN_ADDR", ":8080"),
	}
	if c.DatabaseURL == "" {
		return c, fmt.Errorf("DATABASE_URL is not set")
	}
	var err error
	if c.ESPNMinInterval, err = dur("MH_ESPN_MIN_INTERVAL", time.Second); err != nil {
		return c, err
	}
	if c.FixturesEvery, err = dur("MH_FIXTURES_EVERY", 12*time.Hour); err != nil {
		return c, err
	}
	if c.LivePollEvery, err = dur("MH_LIVE_POLL_EVERY", 5*time.Minute); err != nil {
		return c, err
	}
	if c.TickEvery, err = dur("MH_TICK_EVERY", 30*time.Second); err != nil {
		return c, err
	}
	if c.Analytics = os.Getenv("MH_ANALYTICS_ID"); c.Analytics != "" && !analyticsID.MatchString(c.Analytics) {
		return c, fmt.Errorf("MH_ANALYTICS_ID: %q is not a GA4 measurement id (G-...) or Tag Manager container id (GTM-...)", c.Analytics)
	}
	if c.Leagues, err = leagues(os.Getenv("MH_LEAGUES")); err != nil {
		return c, err
	}
	return c, nil
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func dur(key string, def time.Duration) (time.Duration, error) {
	v := os.Getenv(key)
	if v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%s: %q is not a positive duration", key, v)
	}
	return d, nil
}

func leagues(list string) ([]model.League, error) {
	if strings.TrimSpace(list) == "" {
		return knownLeagues, nil
	}
	var out []model.League
	for _, id := range strings.Split(list, ",") {
		id = strings.TrimSpace(id)
		found := false
		for _, l := range knownLeagues {
			if l.ID == id {
				out, found = append(out, l), true
			}
		}
		if !found {
			return nil, fmt.Errorf("MH_LEAGUES: unknown league %q", id)
		}
	}
	return out, nil
}
