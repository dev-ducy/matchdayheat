package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dev-ducy/matchdayheat/api/internal/model"
	"github.com/dev-ducy/matchdayheat/api/internal/store"
)

// The fake holds one finished match stuffed with recognisable spoilers, one
// match in progress, and one yet to start.
const (
	spoilerPlayer = "Spoiler McScorer"
	homeGoals     = 7
	awayGoals     = 6
)

func ptr[T any](v T) *T { return &v }

type fake struct{}

func team(id, name string) model.Team {
	return model.Team{ID: id, Name: name, ShortName: name, Abbrev: strings.ToUpper(name[:3]), Color: "aa0000"}
}

func (fake) views() []store.MatchView {
	ko := time.Date(2026, 11, 7, 15, 0, 0, 0, time.UTC)
	played := store.MatchView{
		Match: model.Match{
			ID: "100", LeagueID: "uefa.champions", Round: "round-of-16", Kickoff: ko,
			Status: model.StatusFinal, StatusDetail: "STATUS_FINAL_PEN",
			Home: team("11", "Homers"), Away: team("12", "Awayers"),
			HomeScore: ptr(homeGoals), AwayScore: ptr(awayGoals), HomePens: ptr(5), AwayPens: ptr(4), Venue: "The Ground",
		},
		Attendance: ptr(54321), Scored: true, Verdict: "must_watch", Total: 0.8765,
		Drama: ptr(0.9123), Quality: ptr(0.7456), Stakes: ptr(0.7), Surprise: ptr(0.3),
		Detail: []byte(`{"swing":3.21,"late_swing":0.44,"tension":1,"lead_changes":3,"first_half":0.2,"last_goal":118,"extra_time":true,"shootout":true}`),
	}
	live := store.MatchView{Match: model.Match{
		ID: "101", LeagueID: "uefa.champions", Kickoff: ko.Add(2 * time.Hour), Status: model.StatusLive,
		Home: team("13", "Thirds"), Away: team("14", "Fourths"), HomeScore: ptr(homeGoals), AwayScore: ptr(awayGoals),
	}}
	upcoming := store.MatchView{Match: model.Match{
		ID: "102", LeagueID: "uefa.champions", Kickoff: ko.Add(5 * time.Hour), Status: model.StatusScheduled,
		Home: team("15", "Fifths"), Away: team("16", "Sixths"),
	}}
	return []store.MatchView{played, live, upcoming}
}

// saved collects what the rating endpoint stores.
var saved []string

var savedHash [][]byte

func (fake) SaveRating(_ context.Context, match, device, verdict string, addr []byte) error {
	if device == flooder {
		return store.ErrTooMany
	}
	saved = append(saved, match+" "+device+" "+verdict)
	savedHash = append(savedHash, addr)
	return nil
}

const flooder = "ffffffff-ffff-4fff-8fff-ffffffffffff"

func (fake) Ping(context.Context) error { return nil }
func (fake) Leagues(context.Context) ([]model.League, error) {
	return []model.League{{ID: "uefa.champions", Name: "Champions League", Country: "Europe"}}, nil
}
func (f fake) Matches(_ context.Context, _, _ string, from, to time.Time) ([]store.MatchView, error) {
	var out []store.MatchView
	for _, v := range f.views() {
		if !v.Kickoff.Before(from) && v.Kickoff.Before(to) {
			out = append(out, v)
		}
	}
	return out, nil
}
func (f fake) Match(_ context.Context, _, id string) (*store.MatchView, error) {
	for _, v := range f.views() {
		if v.ID == id {
			return &v, nil
		}
	}
	return nil, store.ErrNotFound
}
func (f fake) Kickoffs(context.Context, string, time.Time, time.Time) ([]time.Time, error) {
	var out []time.Time
	for _, v := range f.views() {
		out = append(out, v.Kickoff)
	}
	return out, nil
}
func (fake) Timeline(context.Context, string) ([]model.Event, []model.Stat, error) {
	return []model.Event{{Seq: 1, Kind: model.KindGoal, Period: 2, ClockDisplay: "88'", Side: model.SideHome, Player: spoilerPlayer}},
		[]model.Stat{{Side: model.SideHome, Name: "totalShots", Value: 23}, {Side: model.SideAway, Name: "totalShots", Value: 19}}, nil
}
func (fake) Crest(_ context.Context, id string) (*store.Crest, error) {
	if id != "11" {
		return nil, store.ErrNotFound
	}
	return &store.Crest{Data: []byte("\x89PNG"), ContentType: "image/png", FetchedAt: time.Unix(1700000000, 0)}, nil
}

func get(t *testing.T, path string, hdr ...string) (*http.Response, string) {
	t.Helper()
	srv := New(fake{}, "v1", slog.New(slog.NewTextHandler(io.Discard, nil)))
	srv.now = func() time.Time { return time.Date(2026, 11, 7, 18, 0, 0, 0, time.UTC) }
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec.Result(), rec.Body.String()
}

// The contract the product depends on: nothing at level 0 gives away how a
// match went. The fake's result data is distinctive, so any of it appearing
// in a response is a leak.
func TestLevel0CarriesNoSpoilers(t *testing.T) {
	leaks := []string{
		spoilerPlayer, "score", "goal", "pens", "pen\"", "attendance", "event", "stats", "shots",
		"swing", "drama", "quality", "surprise", "total", "lead", "extra", "shootout",
		"FINAL_PEN", "0.8765", "0.9123", "54321", "118",
		`:7,`, `:6,`, `:7}`, `:6}`, `"7"`, `"6"`,
	}
	for _, path := range []string{
		"/api/v1/matches?league=uefa.champions&date=2026-11-07",
		"/api/v1/matches?league=uefa.champions&date=2026-11-07&tz=America/New_York",
		"/api/v1/leagues/uefa.champions/calendar",
		"/api/v1/leagues",
	} {
		res, body := get(t, path)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s: status %d: %s", path, res.StatusCode, body)
		}
		lower := strings.ToLower(body)
		for _, leak := range leaks {
			if strings.Contains(lower, strings.ToLower(leak)) {
				t.Errorf("%s leaks %q:\n%s", path, leak, body)
			}
		}
	}
}

// Guard the type itself, so a field added later is caught even if no test
// data happens to populate it.
func TestLevel0TypesHaveOnlyApprovedFields(t *testing.T) {
	approved := map[reflect.Type][]string{
		reflect.TypeOf(Match{}):       {"id", "league", "round", "kickoff", "state", "home", "away", "venue", "verdict"},
		reflect.TypeOf(Team{}):        {"id", "name", "short", "abbr", "color", "crest"},
		reflect.TypeOf(MatchList{}):   {"league", "date", "tz", "matches"},
		reflect.TypeOf(League{}):      {"id", "name", "country"},
		reflect.TypeOf(Calendar{}):    {"league", "tz", "days"},
		reflect.TypeOf(CalendarDay{}): {"date", "matches"},
	}
	for typ, want := range approved {
		var got []string
		for i := 0; i < typ.NumField(); i++ {
			got = append(got, strings.Split(typ.Field(i).Tag.Get("json"), ",")[0])
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s fields are %v, approved list is %v.\nA new level-0 field needs a spoiler review before this list changes.", typ.Name(), got, want)
		}
	}
}

func TestMatchListStatesAndVerdicts(t *testing.T) {
	_, body := get(t, "/api/v1/matches?league=uefa.champions&date=2026-11-07")
	var list MatchList
	if err := json.Unmarshal([]byte(body), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Matches) != 3 {
		t.Fatalf("got %d matches", len(list.Matches))
	}
	played, live, upcoming := list.Matches[0], list.Matches[1], list.Matches[2]
	if played.State != "played" || played.Verdict == nil || *played.Verdict != "must_watch" || played.Round != "round-of-16" {
		t.Errorf("played: %+v", played)
	}
	if live.State != "live" || live.Verdict != nil {
		t.Errorf("a match in progress must show no verdict: %+v", live)
	}
	if upcoming.State != "upcoming" || upcoming.Verdict != nil {
		t.Errorf("upcoming: %+v", upcoming)
	}
	if played.Home.Crest != "/api/v1/teams/11/crest" {
		t.Errorf("crest path = %q", played.Home.Crest)
	}
}

// Days are the viewer's days. 15:00 UTC on the 7th is still the 7th in New
// York, but a 20:00 UTC kickoff is already the 8th in Tokyo.
func TestMatchesUseViewerTimeZone(t *testing.T) {
	count := func(path string) int {
		_, body := get(t, path)
		var list MatchList
		json.Unmarshal([]byte(body), &list)
		return len(list.Matches)
	}
	if n := count("/api/v1/matches?league=uefa.champions&date=2026-11-07&tz=Asia/Tokyo"); n != 0 {
		t.Errorf("Tokyo 7th: %d matches, want 0", n)
	}
	if n := count("/api/v1/matches?league=uefa.champions&date=2026-11-08&tz=Asia/Tokyo"); n != 3 {
		t.Errorf("Tokyo 8th: %d matches, want 3", n)
	}
	if res, _ := get(t, "/api/v1/matches?league=uefa.champions&date=2026-11-07&tz=Not/AZone"); res.StatusCode != http.StatusBadRequest {
		t.Errorf("bad tz: status %d", res.StatusCode)
	}
	if res, _ := get(t, "/api/v1/matches?league=uefa.champions&date=nope"); res.StatusCode != http.StatusBadRequest {
		t.Errorf("bad date: status %d", res.StatusCode)
	}
}

// Hints give advice without the result.
func TestHintsStopShortOfTheResult(t *testing.T) {
	res, body := get(t, "/api/v1/matches/100/hints")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status %d", res.StatusCode)
	}
	var h Hints
	json.Unmarshal([]byte(body), &h)
	if len(h.Hints) == 0 {
		t.Fatal("no hints")
	}
	for _, bad := range []string{spoilerPlayer, "7", "6", "goal\"", "penalt", "extra time", "win", "draw", "lost", "beat"} {
		if strings.Contains(strings.ToLower(body), strings.ToLower(bad)) {
			t.Errorf("hints leak %q: %s", bad, body)
		}
	}
}

// Hints and reveal must not answer for a match that is not over.
func TestNoPeekingAtUnfinishedMatches(t *testing.T) {
	for _, path := range []string{
		"/api/v1/matches/101/hints", "/api/v1/matches/101/reveal",
		"/api/v1/matches/102/hints", "/api/v1/matches/102/reveal",
		"/api/v1/matches/999/reveal",
	} {
		res, body := get(t, path)
		if res.StatusCode != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404", path, res.StatusCode)
		}
		if strings.Contains(body, "7") || strings.Contains(body, "6") {
			t.Errorf("%s: body leaks: %s", path, body)
		}
	}
}

func TestRevealHasTheLot(t *testing.T) {
	res, body := get(t, "/api/v1/matches/100/reveal")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status %d", res.StatusCode)
	}
	var r Reveal
	if err := json.Unmarshal([]byte(body), &r); err != nil {
		t.Fatal(err)
	}
	if r.HomeScore != homeGoals || r.AwayScore != awayGoals || r.HomePens == nil || *r.HomePens != 5 {
		t.Errorf("result wrong: %+v", r)
	}
	if len(r.Events) != 1 || r.Events[0].Player != spoilerPlayer || r.Events[0].Minute != 88 {
		t.Errorf("events wrong: %+v", r.Events)
	}
	if len(r.Stats) != 1 || *r.Stats[0].Home != 23 || *r.Stats[0].Away != 19 {
		t.Errorf("stats wrong: %+v", r.Stats)
	}
}

func TestCrestAndCaching(t *testing.T) {
	res, body := get(t, "/api/v1/teams/11/crest")
	if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "image/png" || body != "\x89PNG" {
		t.Errorf("crest: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	if !strings.Contains(res.Header.Get("Cache-Control"), "max-age=604800") {
		t.Errorf("crest cache-control = %q", res.Header.Get("Cache-Control"))
	}
	if again, _ := get(t, "/api/v1/teams/11/crest", "If-None-Match", res.Header.Get("ETag")); again.StatusCode != http.StatusNotModified {
		t.Errorf("crest revalidation: %d", again.StatusCode)
	}
	if missing, _ := get(t, "/api/v1/teams/12/crest"); missing.StatusCode != http.StatusNotFound {
		t.Errorf("missing crest: %d", missing.StatusCode)
	}

	list, _ := get(t, "/api/v1/matches?league=uefa.champions&date=2026-11-07")
	if again, _ := get(t, "/api/v1/matches?league=uefa.champions&date=2026-11-07", "If-None-Match", list.Header.Get("ETag")); again.StatusCode != http.StatusNotModified {
		t.Errorf("list revalidation: %d", again.StatusCode)
	}
}

func post(t *testing.T, path, body string) *http.Response {
	t.Helper()
	srv := New(fake{}, "v1", slog.New(slog.NewTextHandler(io.Discard, nil)))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
	return rec.Result()
}

func TestRating(t *testing.T) {
	const device = "3f2b8c1e-9a4d-4e6f-8b7a-1c2d3e4f5a6b"
	saved = nil
	if res := post(t, "/api/v1/matches/100/rating", `{"device":"`+device+`","verdict":"worth_it"}`); res.StatusCode != http.StatusNoContent {
		t.Fatalf("status %d, want 204", res.StatusCode)
	}
	if len(saved) != 1 || saved[0] != "100 "+device+" worth_it" {
		t.Fatalf("saved %v", saved)
	}
	for name, c := range map[string]struct {
		path, body string
		want       int
	}{
		"unknown verdict":   {"/api/v1/matches/100/rating", `{"device":"` + device + `","verdict":"brilliant"}`, 400},
		"device not a uuid": {"/api/v1/matches/100/rating", `{"device":"me","verdict":"skip"}`, 400},
		"extra field":       {"/api/v1/matches/100/rating", `{"device":"` + device + `","verdict":"skip","note":"x"}`, 400},
		"oversized":         {"/api/v1/matches/100/rating", `{"device":"` + strings.Repeat("a", 2000) + `"}`, 400},
		"still in progress": {"/api/v1/matches/101/rating", `{"device":"` + device + `","verdict":"skip"}`, 404},
		"not played yet":    {"/api/v1/matches/102/rating", `{"device":"` + device + `","verdict":"skip"}`, 404},
		"no such match":     {"/api/v1/matches/999/rating", `{"device":"` + device + `","verdict":"skip"}`, 404},
	} {
		if res := post(t, c.path, c.body); res.StatusCode != c.want {
			t.Errorf("%s: status %d, want %d", name, res.StatusCode, c.want)
		}
	}
	if len(saved) != 1 {
		t.Errorf("rejected ratings were stored: %v", saved)
	}
}

// Viewers who disagree with the model move the verdict the list shows.
func TestRatingsMoveTheVerdict(t *testing.T) {
	v := fake{}.views()[0] // must_watch at 0.8765
	if got := *toMatch(v).Verdict; got != "must_watch" {
		t.Fatalf("unrated: %s", got)
	}
	v.Ratings = store.RatingCounts{Skip: 2}
	if got := *toMatch(v).Verdict; got != "must_watch" {
		t.Errorf("two viewers were enough to move the verdict to %s", got)
	}
	v.Ratings = store.RatingCounts{Skip: 40}
	if got := *toMatch(v).Verdict; got != "worth_it" {
		t.Errorf("forty viewers said skip: want one step down to worth_it, got %s", got)
	}
}

// An address is stored only as a hash: stable for a match, so it counts once,
// and different for every other match and every other address.
func TestRatingAddressHash(t *testing.T) {
	srv := New(fake{}, "v2", slog.New(slog.NewTextHandler(io.Discard, nil)))
	srv.RatingSalt = []byte("test-salt")
	hash := func(ip, match string) string {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		if ip != "" {
			r.Header.Set("X-Real-IP", ip)
		}
		return string(srv.addrHash(r, match))
	}
	a := hash("203.0.113.7", "100")
	if len(a) != 16 || strings.Contains(a, "203.0.113.7") {
		t.Fatalf("hash %q", a)
	}
	if a != hash("203.0.113.7", "100") {
		t.Error("same address and match gave different hashes")
	}
	if a == hash("203.0.113.8", "100") || a == hash("203.0.113.7", "101") {
		t.Error("hash does not separate addresses or matches")
	}
	if hash("2001:db8:1:2:aaaa::1", "100") != hash("2001:db8:1:2:bbbb::2", "100") {
		t.Error("two addresses in one IPv6 /64 should count as one")
	}
	if hash("", "100") != "" || hash("not-an-address", "100") != "" {
		t.Error("a missing or bad address should give no hash")
	}
	if res := post(t, "/api/v1/matches/100/rating", `{"device":"`+flooder+`","verdict":"skip"}`); res.StatusCode != http.StatusTooManyRequests {
		t.Errorf("address over its limit: status %d, want 429", res.StatusCode)
	}
}

func TestConfig(t *testing.T) {
	_, body := get(t, "/api/v1/config")
	if strings.TrimSpace(body) != "{}" {
		t.Errorf("analytics off should be an empty object, got %s", body)
	}
}

func TestGuidePages(t *testing.T) {
	match := "/watch/champions-league/2026-11-07/homers-v-awayers-100"
	for path, want := range map[string]string{
		"/watch":                             `href="/watch/champions-league"`,
		"/watch/champions-league":            `<span class="name">Homers</span>`,
		"/watch/champions-league/2026-11-07": "Must watch",
		match:                                "Homers v Awayers: worth watching?",
		"/sitemap.xml":                       "https://matchdayheat.com" + match,
	} {
		res, body := get(t, path)
		if res.StatusCode != 200 || !strings.Contains(body, want) {
			t.Errorf("%s: status %d, want body containing %q", path, res.StatusCode, want)
		}
		if strings.Contains(body, "&lt;") {
			t.Errorf("%s: markup was escaped into the page", path)
		}
		if cc := res.Header.Get("Cache-Control"); !strings.Contains(cc, "stale-if-error") {
			t.Errorf("%s: Cache-Control %q", path, cc)
		}
	}
	for _, path := range []string{
		"/watch/no-such-league", "/watch/premier-league", // not carried by this deployment
		"/watch/champions-league/2026-11-09", "/watch/champions-league/nonsense",
		"/watch/champions-league/2026-11-07/homers-v-awayers-999",
	} {
		if res, _ := get(t, path); res.StatusCode != 404 {
			t.Errorf("%s: status %d, want 404", path, res.StatusCode)
		}
	}
	// A wrong or stale slug lands on the one true address.
	res, _ := get(t, "/watch/champions-league/2026-11-07/anything-100")
	if res.StatusCode != 301 || res.Header.Get("Location") != match {
		t.Errorf("stale slug: status %d to %q", res.StatusCode, res.Header.Get("Location"))
	}
	// A match that has not finished is described, not listed for search.
	if _, body := get(t, "/watch/champions-league/2026-11-07/fifths-v-sixths-102"); !strings.Contains(body, `content="noindex"`) || !strings.Contains(body, "Not played yet") {
		t.Error("an unplayed match should be noindex and say so")
	}
}

// The guide is public HTML that search engines quote, so it gets the same
// scrutiny as level 0: no score, no scorer, no numbers from the result.
func TestGuideCarriesNoSpoilers(t *testing.T) {
	spoilers := []string{
		spoilerPlayer, "7-6", "7 - 6", "7–6", "5-4", "54321", "118", "0.8765", "0.9123", "shootout", "penalt", "extra time", "STATUS_FINAL_PEN",
	}
	for _, path := range []string{
		"/watch", "/watch/champions-league", "/watch/champions-league/2026-11-07",
		"/watch/champions-league/2026-11-07/homers-v-awayers-100",
		"/watch/champions-league/2026-11-07/thirds-v-fourths-101", "/sitemap.xml",
	} {
		_, body := get(t, path)
		for _, sp := range spoilers {
			if strings.Contains(strings.ToLower(body), strings.ToLower(sp)) {
				t.Errorf("%s contains spoiler %q", path, sp)
			}
		}
	}
}
