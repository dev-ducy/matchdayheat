// Command matchdayheat is the Matchday Heat backend. One binary, several modes:
//
//	matchdayheat migrate                  apply database migrations
//	matchdayheat serve                    serve the HTTP API
//	matchdayheat ingest                   run the ingest scheduler
//	matchdayheat backfill -from DATE      load past fixtures and match detail
//	matchdayheat score                    re-score every finished match
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dev-ducy/matchdayheat/api/internal/api"
	"github.com/dev-ducy/matchdayheat/api/internal/config"
	"github.com/dev-ducy/matchdayheat/api/internal/ingest"
	"github.com/dev-ducy/matchdayheat/api/internal/model"
	"github.com/dev-ducy/matchdayheat/api/internal/provider/espn"
	"github.com/dev-ducy/matchdayheat/api/internal/score"
	"github.com/dev-ducy/matchdayheat/api/internal/store"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: matchdayheat <migrate|serve|ingest|backfill|score|ratings> [flags]")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, log, os.Args[1], os.Args[2:]); err != nil {
		log.Error("exiting", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, log *slog.Logger, mode string, args []string) error {
	fs := flag.NewFlagSet(mode, flag.ContinueOnError)
	from := fs.String("from", "", "backfill: first day, YYYY-MM-DD")
	to := fs.String("to", "", "backfill: last day, YYYY-MM-DD (default today)")
	purgeMatch := fs.String("purge-match", "", "ratings: delete the ratings of this match id")
	purgeSince := fs.String("purge-since", "", "ratings: delete ratings made at or after this time (RFC 3339)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	cfg, err := config.Load()
	if err != nil {
		return err
	}
	st, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	// Every mode seeds the league list, so the API never serves an empty one.
	if err := st.UpsertLeagues(ctx, cfg.Leagues); err != nil {
		return fmt.Errorf("seed leagues: %w", err)
	}
	if mode == "migrate" {
		log.Info("migrations applied")
		return nil
	}

	if mode == "serve" {
		app := api.New(st, score.V2.Version, log)
		app.Analytics = cfg.Analytics
		if app.RatingSalt, err = st.RatingSalt(ctx); err != nil {
			return fmt.Errorf("rating salt: %w", err)
		}
		srv := &http.Server{
			Addr:              cfg.ListenAddr,
			Handler:           app.Handler(),
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       10 * time.Second,
			WriteTimeout:      20 * time.Second,
			IdleTimeout:       90 * time.Second,
			MaxHeaderBytes:    16 << 10,
		}
		go func() {
			<-ctx.Done()
			shut, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			srv.Shutdown(shut)
		}()
		log.Info("api listening", "addr", cfg.ListenAddr)
		if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}
	if mode == "score" {
		return rescore(ctx, log, st)
	}
	if mode == "ratings" {
		if *purgeMatch != "" || *purgeSince != "" {
			var since time.Time
			if *purgeSince != "" {
				if since, err = time.Parse(time.RFC3339, *purgeSince); err != nil {
					return fmt.Errorf("-purge-since: want a time like 2026-12-13T18:00:00Z: %w", err)
				}
			}
			n, err := st.PurgeRatings(ctx, *purgeMatch, since)
			fmt.Printf("deleted %d ratings\n", n)
			return err
		}
		return ratingReport(ctx, st)
	}

	metrics := ingest.NewMetrics()
	in := ingest.New(st, espn.New(cfg.ESPNMinInterval, espn.WithObserver(metrics.Upstream)), ingest.Config{
		Leagues:       cfg.Leagues,
		FixturesEvery: cfg.FixturesEvery,
		LivePollEvery: cfg.LivePollEvery,
		LookBackDays:  2,
		LookAheadDays: 28,
		DetailBatch:   20,
		CrestBatch:    10,
		CrestMaxAge:   90 * 24 * time.Hour,
	}, log, metrics)
	in.OnDetail = func(ctx context.Context, id string) error {
		_, _, err := score.ScoreMatch(ctx, st, score.V2, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // finished without a result (awarded, abandoned): nothing to score
		}
		return err
	}

	switch mode {
	case "ingest":
		srv := opsServer(cfg.MetricsAddr, st, metrics, cfg.TickEvery)
		go func() {
			if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
				log.Error("ops server stopped", "err", err)
			}
		}()
		defer srv.Shutdown(context.WithoutCancel(ctx))
		log.Info("ingest started", "leagues", len(cfg.Leagues), "ops", cfg.MetricsAddr)
		return in.Run(ctx, cfg.TickEvery)

	case "backfill":
		first, err := parseDay(*from)
		if err != nil {
			return fmt.Errorf("-from: %w", err)
		}
		last := model.DayOf(time.Now().UTC())
		if *to != "" {
			if last, err = parseDay(*to); err != nil {
				return fmt.Errorf("-to: %w", err)
			}
		}
		if last.Before(first) {
			return fmt.Errorf("-to is before -from")
		}
		log.Info("backfill started", "from", first.String(), "to", last.String())
		err = in.Backfill(ctx, first, last)
		if errors.Is(err, context.Canceled) {
			log.Info("backfill interrupted; re-run to continue")
			return nil
		}
		if err == nil {
			log.Info("backfill complete")
		}
		return err
	}
	return fmt.Errorf("unknown mode %q", mode)
}

// rescore scores every finished match with the current weights and logs the
// spread of verdicts, which is what calibration looks at.
func rescore(ctx context.Context, log *slog.Logger, st *store.Store) error {
	ids, err := st.FinalMatchIDs(ctx)
	if err != nil {
		return err
	}
	verdicts := map[string]int{}
	incomplete := 0
	for _, id := range ids {
		res, in, err := score.ScoreMatch(ctx, st, score.V2, id)
		if err != nil {
			return fmt.Errorf("match %s: %w", id, err)
		}
		verdicts[res.Verdict]++
		if !score.GoalsMatchScore(in) {
			incomplete++
		}
	}
	log.Info("scored", "version", score.V2.Version, "matches", len(ids), "goal_timeline_incomplete", incomplete,
		score.MustWatch, verdicts[score.MustWatch], score.WorthIt, verdicts[score.WorthIt],
		score.Background, verdicts[score.Background], score.Skip, verdicts[score.Skip])
	return nil
}

func parseDay(s string) (model.Day, error) {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return model.Day{}, fmt.Errorf("%q is not a YYYY-MM-DD date", s)
	}
	return model.DayOf(t), nil
}

// opsServer exposes health and metrics for the ingest pod. /healthz fails if
// the scheduler has stopped ticking, so the pod gets restarted.
func opsServer(addr string, st *store.Store, m *ingest.Metrics, tick time.Duration) *http.Server {
	started := time.Now()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		m.ServeHTTP(w, r)
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		if v, err := st.RatingVolume(ctx); err == nil {
			fmt.Fprintf(w, "# TYPE matchdayheat_ratings gauge\nmatchdayheat_ratings %d\n", v.Total)
			fmt.Fprintf(w, "# TYPE matchdayheat_ratings_last_hour gauge\nmatchdayheat_ratings_last_hour %d\n", v.LastHour)
			fmt.Fprintf(w, "# HELP matchdayheat_ratings_busiest_match_last_hour Most ratings one match received in the last hour; a spike is a flood.\n")
			fmt.Fprintf(w, "# TYPE matchdayheat_ratings_busiest_match_last_hour gauge\nmatchdayheat_ratings_busiest_match_last_hour %d\n", v.BusiestLastHour)
		}
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		last := m.LastTick()
		if last.IsZero() {
			last = started
		}
		// A tick can legitimately run long while a queue drains.
		if time.Since(last) > 20*tick+15*time.Minute {
			http.Error(w, "scheduler stalled", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintln(w, "ok")
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		if err := st.Ping(ctx); err != nil {
			http.Error(w, "database unavailable", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintln(w, "ok")
	})
	return &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
}

// ratingReport prints how viewers' ratings compare with the model's verdicts,
// with the mean component scores behind each cell: where the two disagree,
// those show which component is pulling the wrong way.
func ratingReport(ctx context.Context, st *store.Store) error {
	vol, err := st.RatingVolume(ctx)
	if err != nil {
		return err
	}
	if vol.Total == 0 {
		fmt.Println("no ratings yet")
		return nil
	}
	fmt.Printf("%d ratings stored: %d in the last day, %d in the last hour\n", vol.Total, vol.LastDay, vol.LastHour)
	busy, err := st.BusiestRated(ctx, time.Now().Add(-24*time.Hour), 5)
	if err != nil {
		return err
	}
	if len(busy) > 0 {
		fmt.Println("\nmost rated in the last day (stored rows / counted after one per address):")
		for _, b := range busy {
			fmt.Printf("  %-10s %4d / %-4d %s v %s\n", b.ID, b.Rows, b.Counted, b.Home, b.Away)
		}
		fmt.Println()
	}
	cells, err := st.RatingReport(ctx, score.V2.Version)
	if err != nil {
		return err
	}
	total, agree := 0, 0
	f := func(v *float64) string {
		if v == nil {
			return "  - "
		}
		return fmt.Sprintf("%.2f", *v)
	}
	fmt.Printf("%-11s %-11s %5s  %s\n", "model", "viewers", "n", "drama quality stakes surprise")
	for _, c := range cells {
		total += c.N
		if c.Model == c.Rated {
			agree += c.N
		}
		fmt.Printf("%-11s %-11s %5d  %s  %s    %s   %s\n", c.Model, c.Rated, c.N, f(c.Drama), f(c.Quality), f(c.Stakes), f(c.Surprise))
	}
	if total > 0 {
		fmt.Printf("\n%d counted ratings, %d (%.0f%%) agree with the model\n", total, agree, 100*float64(agree)/float64(total))
	}
	return nil
}
