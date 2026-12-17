// Package api is the HTTP interface the frontend and apps use.
//
// Spoilers are controlled here, by construction rather than by care: each
// reveal level has its own response type, and the level-0 types simply have
// no field a result could travel in.
//
//	level 0  GET /api/v1/matches            who, when, and a verdict
//	level 1  GET /api/v1/matches/{id}/hints  viewing advice, no result
//	level 2  GET /api/v1/matches/{id}/reveal the lot
package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"regexp"
	"sort"
	"strconv"
	"time"
	_ "time/tzdata" // the runtime image has no zoneinfo

	"github.com/dev-ducy/matchdayheat/api/internal/model"
	"github.com/dev-ducy/matchdayheat/api/internal/score"
	"github.com/dev-ducy/matchdayheat/api/internal/store"
)

// Reader is the data the API serves. *store.Store implements it.
type Reader interface {
	Ping(ctx context.Context) error
	Leagues(ctx context.Context) ([]model.League, error)
	Matches(ctx context.Context, version, league string, from, to time.Time) ([]store.MatchView, error)
	Match(ctx context.Context, version, id string) (*store.MatchView, error)
	Kickoffs(ctx context.Context, league string, from, to time.Time) ([]time.Time, error)
	Timeline(ctx context.Context, id string) ([]model.Event, []model.Stat, error)
	Crest(ctx context.Context, teamID string) (*store.Crest, error)
	SaveRating(ctx context.Context, matchID, deviceID, verdict string, addrHash []byte) error
}

type Server struct {
	db      Reader
	version string // weights version whose verdicts are served
	log     *slog.Logger
	now     func() time.Time

	// Analytics is a Google Analytics measurement id (G-...) or a Tag
	// Manager container id (GTM-...). Empty turns
	// analytics off: the page then loads nothing from anyone else.
	Analytics string
	// RatingSalt is mixed into the hash of a rater's address. Without it
	// ratings are stored with no address and count per browser.
	RatingSalt []byte
}

func New(db Reader, version string, log *slog.Logger) *Server {
	return &Server{db: db, version: version, log: log, now: time.Now}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/leagues", s.leagues)
	mux.HandleFunc("GET /api/v1/leagues/{league}/calendar", s.calendar)
	mux.HandleFunc("GET /api/v1/matches", s.matches)
	mux.HandleFunc("GET /api/v1/matches/{id}/hints", s.hints)
	mux.HandleFunc("GET /api/v1/matches/{id}/reveal", s.reveal)
	mux.HandleFunc("POST /api/v1/matches/{id}/rating", s.rate)
	mux.HandleFunc("GET /api/v1/teams/{id}/crest", s.crest)
	mux.HandleFunc("GET /api/v1/config", s.config)
	mux.HandleFunc("GET /watch", s.guideIndex)
	mux.HandleFunc("GET /watch/{league}", s.guideHub)
	mux.HandleFunc("GET /watch/{league}/{date}", s.guideDay)
	mux.HandleFunc("GET /watch/{league}/{date}/{match}", s.guideMatch)
	mux.HandleFunc("GET /sitemap.xml", s.sitemap)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok\n")) })
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		if err := s.db.Ping(ctx); err != nil {
			http.Error(w, "database unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte("ok\n"))
	})
	return mux
}

// ---- level 0 -------------------------------------------------------------

type League struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Country string `json:"country"`
}

type Team struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Short string `json:"short"`
	Abbr  string `json:"abbr"`
	Color string `json:"color"`
	Crest string `json:"crest"`
}

// Match is the spoiler-free view. Do not add a field here without asking
// whether it could give away a result; TestLevel0CarriesNoSpoilers will ask
// the same question.
type Match struct {
	ID      string    `json:"id"`
	League  string    `json:"league"`
	Round   string    `json:"round,omitempty"`
	Kickoff time.Time `json:"kickoff"`
	// State is upcoming, live, played, postponed or canceled. It says
	// nothing about how a played match ended.
	State string `json:"state"`
	Home  Team   `json:"home"`
	Away  Team   `json:"away"`
	Venue string `json:"venue,omitempty"`
	// Verdict is must_watch, worth_it, background or skip; null until the
	// match is over and scored.
	Verdict *string `json:"verdict"`
}

type MatchList struct {
	League  string  `json:"league"`
	Date    string  `json:"date"`
	TZ      string  `json:"tz"`
	Matches []Match `json:"matches"`
}

type CalendarDay struct {
	Date    string `json:"date"`
	Matches int    `json:"matches"`
}

type Calendar struct {
	League string        `json:"league"`
	TZ     string        `json:"tz"`
	Days   []CalendarDay `json:"days"`
}

func toTeam(t model.Team) Team {
	return Team{ID: t.ID, Name: t.Name, Short: t.ShortName, Abbr: t.Abbrev, Color: t.Color,
		Crest: "/api/v1/teams/" + t.ID + "/crest"}
}

func state(status string) string {
	switch status {
	case model.StatusFinal:
		return "played"
	case model.StatusLive:
		return "live"
	case model.StatusPostponed:
		return "postponed"
	case model.StatusCanceled:
		return "canceled"
	}
	return "upcoming"
}

func toMatch(v store.MatchView) Match {
	m := Match{
		ID: v.ID, League: v.LeagueID, Kickoff: v.Kickoff.UTC(), State: state(v.Status),
		Home: toTeam(v.Home), Away: toTeam(v.Away), Venue: v.Venue,
	}
	// A cup round is known before kickoff, so it is safe. A league "round" is
	// just the season name and adds nothing.
	if score.IsCup(v.LeagueID) {
		m.Round = v.Round
	}
	if v.Status == model.StatusFinal && v.Scored {
		// Viewers' ratings move the verdict; with none, it is the model's own.
		rt := v.Ratings
		_, verdict := score.V2.Crowd(v.Total, rt.MustWatch, rt.WorthIt, rt.Background, rt.Skip)
		m.Verdict = &verdict
	}
	return m
}

func (s *Server) leagues(w http.ResponseWriter, r *http.Request) {
	ls, err := s.db.Leagues(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := make([]League, 0, len(ls))
	for _, l := range ls {
		out = append(out, League{l.ID, l.Name, l.Country})
	}
	s.json(w, r, 300, out)
}

// zone reads the tz query parameter. Days are the viewer's days, not UTC's:
// a Saturday evening kickoff in Madrid is still Saturday in Ohio.
func zone(r *http.Request) (*time.Location, bool) {
	name := r.URL.Query().Get("tz")
	if name == "" {
		return time.UTC, true
	}
	if len(name) > 64 {
		return nil, false
	}
	loc, err := time.LoadLocation(name)
	return loc, err == nil
}

func (s *Server) matches(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	league := q.Get("league")
	loc, ok := zone(r)
	day, err := time.ParseInLocation("2006-01-02", q.Get("date"), orUTC(loc))
	if league == "" || !ok || err != nil {
		http.Error(w, "need league, date=YYYY-MM-DD and an optional valid tz", http.StatusBadRequest)
		return
	}
	views, err := s.db.Matches(r.Context(), s.version, league, day, day.AddDate(0, 0, 1))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := MatchList{League: league, Date: day.Format("2006-01-02"), TZ: loc.String(), Matches: make([]Match, 0, len(views))}
	for _, v := range views {
		out.Matches = append(out.Matches, toMatch(v))
	}
	s.json(w, r, 60, out)
}

func orUTC(l *time.Location) *time.Location {
	if l == nil {
		return time.UTC
	}
	return l
}

func (s *Server) calendar(w http.ResponseWriter, r *http.Request) {
	loc, ok := zone(r)
	if !ok {
		http.Error(w, "unknown tz", http.StatusBadRequest)
		return
	}
	league := r.PathValue("league")
	now := s.now()
	kickoffs, err := s.db.Kickoffs(r.Context(), league, now.AddDate(0, -10, 0), now.AddDate(0, 2, 0))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	counts := map[string]int{}
	for _, k := range kickoffs {
		counts[k.In(loc).Format("2006-01-02")]++
	}
	out := Calendar{League: league, TZ: loc.String(), Days: make([]CalendarDay, 0, len(counts))}
	for d, n := range counts {
		out.Days = append(out.Days, CalendarDay{d, n})
	}
	sort.Slice(out.Days, func(i, j int) bool { return out.Days[i].Date < out.Days[j].Date })
	s.json(w, r, 900, out)
}

func (s *Server) crest(w http.ResponseWriter, r *http.Request) {
	c, err := s.db.Crest(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	etag := `"` + strconv.FormatInt(c.FetchedAt.Unix(), 36) + `"`
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "public, max-age=604800, stale-if-error=86400")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", c.ContentType)
	w.Write(c.Data)
}

// ---- level 1 -------------------------------------------------------------

// Hints is viewing advice that stops short of the result.
type Hints struct {
	ID    string   `json:"id"`
	Hints []string `json:"hints"`
}

// hintsFor turns score detail into advice. Each line is worded so that it is
// true of many different scorelines.
func hintsFor(v *store.MatchView) []string {
	var d score.Detail
	if json.Unmarshal(v.Detail, &d) != nil {
		return nil
	}
	var out []string
	switch {
	case d.Swing >= 0.5 && d.FirstHalf >= 0.65:
		out = append(out, "The first half is the better half.")
	case d.Swing >= 0.5 && d.FirstHalf <= 0.30:
		out = append(out, "The second half is the better half.")
	}
	if d.LateSwing >= 0.25 {
		out = append(out, "Stay to the end.")
	}
	if v.Quality != nil && *v.Quality >= 0.75 {
		out = append(out, "Plenty of goalmouth action.")
	}
	if len(out) == 0 {
		out = append(out, "No part of it stands out; the verdict covers it.")
	}
	return out
}

func (s *Server) hints(w http.ResponseWriter, r *http.Request) {
	v, ok := s.scored(w, r)
	if !ok {
		return
	}
	s.json(w, r, 3600, Hints{ID: v.ID, Hints: hintsFor(v)})
}

// ---- level 2 -------------------------------------------------------------

type RevealEvent struct {
	Clock    string `json:"clock"`
	Minute   int    `json:"minute"`
	Kind     string `json:"kind"`
	Side     string `json:"side"`
	Player   string `json:"player,omitempty"`
	Shootout bool   `json:"shootout,omitempty"`
}

type RevealStat struct {
	Name string   `json:"name"`
	Home *float64 `json:"home"`
	Away *float64 `json:"away"`
}

type Reveal struct {
	ID         string              `json:"id"`
	HomeScore  int                 `json:"home_score"`
	AwayScore  int                 `json:"away_score"`
	HomePens   *int                `json:"home_pens,omitempty"`
	AwayPens   *int                `json:"away_pens,omitempty"`
	Attendance *int                `json:"attendance,omitempty"`
	Events     []RevealEvent       `json:"events"`
	Stats      []RevealStat        `json:"stats"`
	Scores     map[string]*float64 `json:"scores"`
	Total      float64             `json:"total"`
	Hints      []string            `json:"hints"`
}

func (s *Server) reveal(w http.ResponseWriter, r *http.Request) {
	v, ok := s.scored(w, r)
	if !ok {
		return
	}
	events, stats, err := s.db.Timeline(r.Context(), v.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := Reveal{
		ID: v.ID, HomeScore: *v.HomeScore, AwayScore: *v.AwayScore, HomePens: v.HomePens, AwayPens: v.AwayPens,
		Attendance: v.Attendance, Events: make([]RevealEvent, 0, len(events)), Stats: []RevealStat{},
		Scores: map[string]*float64{"drama": v.Drama, "quality": v.Quality, "stakes": v.Stakes, "surprise": v.Surprise},
		Total:  v.Total, Hints: hintsFor(v),
	}
	for _, e := range events {
		out.Events = append(out.Events, RevealEvent{
			Clock: e.ClockDisplay, Minute: int(score.Minute(e.Period, e.ClockDisplay, e.ClockSeconds)),
			Kind: e.Kind, Side: e.Side, Player: e.Player, Shootout: e.Shootout,
		})
	}
	byName := map[string]*RevealStat{}
	for _, st := range stats {
		rs := byName[st.Name]
		if rs == nil {
			out.Stats = append(out.Stats, RevealStat{Name: st.Name})
			rs = &out.Stats[len(out.Stats)-1]
			byName[st.Name] = rs
		}
		val := st.Value
		if st.Side == model.SideHome {
			rs.Home = &val
		} else {
			rs.Away = &val
		}
	}
	s.json(w, r, 3600, out)
}

// scored loads a match that is over and has a verdict; anything else is 404,
// so hints and reveal cannot be used to probe a match in progress.
func (s *Server) scored(w http.ResponseWriter, r *http.Request) (*store.MatchView, bool) {
	v, err := s.db.Match(r.Context(), s.version, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return nil, false
	}
	if v.Status != model.StatusFinal || !v.Scored || v.HomeScore == nil || v.AwayScore == nil {
		http.Error(w, "not available yet", http.StatusNotFound)
		return nil, false
	}
	return v, true
}

// ---- ratings and settings -----------------------------------------------

var deviceID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// Rating is a viewer's own verdict on a match they have watched. Device is a
// random id the browser made up; it only stops one browser voting twice.
type Rating struct {
	Device  string `json:"device"`
	Verdict string `json:"verdict"`
}

func (s *Server) rate(w http.ResponseWriter, r *http.Request) {
	var in Rating
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || !deviceID.MatchString(in.Device) {
		http.Error(w, "need device (a UUID) and verdict", http.StatusBadRequest)
		return
	}
	switch in.Verdict {
	case score.MustWatch, score.WorthIt, score.Background, score.Skip:
	default:
		http.Error(w, "verdict must be must_watch, worth_it, background or skip", http.StatusBadRequest)
		return
	}
	v, ok := s.scored(w, r)
	if !ok {
		return
	}
	err := s.db.SaveRating(r.Context(), v.ID, in.Device, in.Verdict, s.addrHash(r, v.ID))
	if errors.Is(err, store.ErrTooMany) {
		http.Error(w, "too many ratings for this match from your network", http.StatusTooManyRequests)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

// addrHash identifies the caller's address for one match without storing it:
// the same address gives the same hash for a match, so it counts once, and a
// different hash for every other match, so ratings cannot be strung together
// into a history. IPv6 callers are taken by /64, the unit a household gets.
// The web tier sets X-Real-IP, and is the only thing that can reach this API.
func (s *Server) addrHash(r *http.Request, matchID string) []byte {
	addr, err := netip.ParseAddr(r.Header.Get("X-Real-IP"))
	if err != nil || len(s.RatingSalt) == 0 {
		return nil
	}
	addr = addr.Unmap()
	if addr.Is6() {
		if p, err := addr.Prefix(64); err == nil {
			addr = p.Addr()
		}
	}
	mac := hmac.New(sha256.New, s.RatingSalt)
	mac.Write([]byte(matchID))
	mac.Write([]byte{0})
	mac.Write(addr.AsSlice())
	return mac.Sum(nil)[:16]
}

// Config is what the page needs to know about how this site is set up.
type Config struct {
	Analytics string `json:"analytics,omitempty"`
}

func (s *Server) config(w http.ResponseWriter, r *http.Request) {
	s.json(w, r, 300, Config{Analytics: s.Analytics})
}

// ---- plumbing ------------------------------------------------------------

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if r.Context().Err() == nil {
		s.log.Error("request failed", "path", r.URL.Path, "err", err)
	}
	http.Error(w, "internal error", http.StatusInternalServerError)
}

func (s *Server) json(w http.ResponseWriter, r *http.Request, maxAge int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	sum := sha256.Sum256(body)
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`
	h := w.Header()
	h.Set("ETag", etag)
	h.Set("Cache-Control", "public, max-age="+strconv.Itoa(maxAge)+", stale-if-error=86400")
	h.Set("X-Content-Type-Options", "nosniff")
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Type", "application/json; charset=utf-8")
	w.Write(body)
}
