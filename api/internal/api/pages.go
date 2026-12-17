package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"html/template"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // match days are grouped by the league's own clock

	"github.com/dev-ducy/matchdayheat/api/internal/model"
	"github.com/dev-ducy/matchdayheat/api/internal/store"
)

// The guide is plain HTML for people arriving from a search: which replays
// are worth watching, by competition, by day and by match. Like level 0 of
// the API it carries verdicts and never a score. TestGuideCarriesNoSpoilers
// holds it to that.

const siteURL = "https://matchdayheat.com"

type guideLeague struct {
	ID, Slug, Name string
	TZ             string // where a "match day" is counted
}

var guideLeagues = []guideLeague{
	{"eng.1", "premier-league", "Premier League", "Europe/London"},
	{"esp.1", "la-liga", "La Liga", "Europe/Madrid"},
	{"ger.1", "bundesliga", "Bundesliga", "Europe/Berlin"},
	{"ita.1", "serie-a", "Serie A", "Europe/Rome"},
	{"fra.1", "ligue-1", "Ligue 1", "Europe/Paris"},
	{"uefa.champions", "champions-league", "Champions League", "Europe/Paris"},
	{"usa.1", "mls", "MLS", "America/New_York"},
}

func (g guideLeague) loc() *time.Location {
	if l, err := time.LoadLocation(g.TZ); err == nil {
		return l
	}
	return time.UTC
}

type verdictText struct{ ID, Title, Blurb string }

var verdictTexts = []verdictText{
	{"must_watch", "Must watch", "Clear the evening."},
	{"worth_it", "Worth it", "A good watch."},
	{"background", "Background", "Fine with something else on."},
	{"skip", "Skip", "You will not miss it."},
}

func verdictRank(id string) int {
	for i, v := range verdictTexts {
		if v.ID == id {
			return i
		}
	}
	return len(verdictTexts)
}

// guideMatch is one line of a list. It is built from the spoiler-free Match
// only, so nothing about the result can reach a template.
type guideMatch struct {
	ID         string
	Home, Away Team
	URL        string
	When       string       // kickoff on the league's own clock
	Verdict    *verdictText // nil until the match is over and scored
	Played     bool
	Venue      string
	Round      string
}

type guideDay struct {
	Date    string // 2006-01-02
	Label   string // Saturday 13 December 2026
	URL     string
	Matches []guideMatch
}

type guideGroup struct {
	Verdict verdictText
	Matches []guideMatch
}

type guidePage struct {
	Title, Description, Canonical string
	NoIndex                       bool
	League                        guideLeague
	Leagues                       []guideLeague
	Days, Upcoming                []guideDay
	Day                           guideDay
	Groups                        []guideGroup
	Pending                       []guideMatch
	Match                         guideMatch
	Others                        []guideMatch
	AppURL                        string
	JSONLD                        template.JS
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

func slugify(s string) string {
	return strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(s), "-"), "-")
}

func matchPath(g guideLeague, m Match) string {
	date := m.Kickoff.In(g.loc()).Format("2006-01-02")
	return "/watch/" + g.Slug + "/" + date + "/" + slugify(m.Home.Short+" v "+m.Away.Short) + "-" + m.ID
}

func toGuideMatch(g guideLeague, v store.MatchView) guideMatch {
	m := toMatch(v)
	out := guideMatch{
		ID: m.ID, Home: m.Home, Away: m.Away, URL: matchPath(g, m),
		When:   m.Kickoff.In(g.loc()).Format("15:04 MST"),
		Played: m.State == "played", Venue: m.Venue, Round: strings.ReplaceAll(m.Round, "-", " "),
	}
	if m.Verdict != nil {
		if i := verdictRank(*m.Verdict); i < len(verdictTexts) {
			vt := verdictTexts[i]
			out.Verdict = &vt
		}
	}
	return out
}

// days groups matches by the league's local date. Finished matches within a
// day are ordered best first.
func guideDays(g guideLeague, views []store.MatchView, keep func(store.MatchView) bool) []guideDay {
	loc := g.loc()
	byDate := map[string]*guideDay{}
	for _, v := range views {
		if !keep(v) {
			continue
		}
		local := v.Kickoff.In(loc)
		date := local.Format("2006-01-02")
		d := byDate[date]
		if d == nil {
			d = &guideDay{Date: date, Label: local.Format("Monday 2 January 2006"), URL: "/watch/" + g.Slug + "/" + date}
			byDate[date] = d
		}
		d.Matches = append(d.Matches, toGuideMatch(g, v))
	}
	out := make([]guideDay, 0, len(byDate))
	for _, d := range byDate {
		sort.SliceStable(d.Matches, func(i, j int) bool { return rankOf(d.Matches[i]) < rankOf(d.Matches[j]) })
		out = append(out, *d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Date < out[j].Date })
	return out
}

func rankOf(m guideMatch) int {
	if m.Verdict == nil {
		return len(verdictTexts)
	}
	return verdictRank(m.Verdict.ID)
}

func isFinal(v store.MatchView) bool { return v.Status == model.StatusFinal }
func isAhead(v store.MatchView) bool { return v.Status == model.StatusScheduled }

// enabled is the guide leagues this deployment actually carries.
func (s *Server) enabled(r *http.Request) ([]guideLeague, error) {
	have, err := s.db.Leagues(r.Context())
	if err != nil {
		return nil, err
	}
	var out []guideLeague
	for _, g := range guideLeagues {
		for _, l := range have {
			if l.ID == g.ID {
				out = append(out, g)
			}
		}
	}
	return out, nil
}

func (s *Server) guideLeague(w http.ResponseWriter, r *http.Request) (guideLeague, []guideLeague, bool) {
	all, err := s.enabled(r)
	if err != nil {
		s.fail(w, r, err)
		return guideLeague{}, nil, false
	}
	for _, g := range all {
		if g.Slug == r.PathValue("league") {
			return g, all, true
		}
	}
	http.NotFound(w, r)
	return guideLeague{}, nil, false
}

func (s *Server) guideIndex(w http.ResponseWriter, r *http.Request) {
	all, err := s.enabled(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.html(w, r, 900, "index", guidePage{
		Title:       "Which matches are worth watching? No spoilers",
		Description: "Watching later? See which football matches are worth your time before you see a score.",
		Canonical:   siteURL + "/watch",
		Leagues:     all,
	})
}

func (s *Server) guideHub(w http.ResponseWriter, r *http.Request) {
	g, all, ok := s.guideLeague(w, r)
	if !ok {
		return
	}
	now := s.now()
	views, err := s.db.Matches(r.Context(), s.version, g.ID, now.AddDate(0, 0, -28), now.AddDate(0, 0, 10))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	played := guideDays(g, views, isFinal)
	sort.Slice(played, func(i, j int) bool { return played[i].Date > played[j].Date })
	if len(played) > 8 {
		played = played[:8]
	}
	s.html(w, r, 300, "hub", guidePage{
		Title:       g.Name + ": which matches are worth watching? No spoilers",
		Description: "Watching the " + g.Name + " later? A verdict on every recent match, without the score.",
		Canonical:   siteURL + "/watch/" + g.Slug,
		League:      g, Leagues: all, Days: played, Upcoming: guideDays(g, views, isAhead),
		AppURL: "/?league=" + g.ID,
	})
}

func (s *Server) guideDay(w http.ResponseWriter, r *http.Request) {
	g, all, ok := s.guideLeague(w, r)
	if !ok {
		return
	}
	day, err := time.ParseInLocation("2006-01-02", r.PathValue("date"), g.loc())
	if err != nil {
		http.NotFound(w, r)
		return
	}
	views, err := s.db.Matches(r.Context(), s.version, g.ID, day, day.AddDate(0, 0, 1))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	days := guideDays(g, views, isFinal)
	if len(days) == 0 {
		http.NotFound(w, r)
		return
	}
	p := guidePage{
		Title:       g.Name + ", " + day.Format("2 January 2006") + ": which matches to watch",
		Description: "A verdict on every " + g.Name + " match played on " + day.Format("Monday 2 January 2006") + ", without the score.",
		Canonical:   siteURL + days[0].URL,
		League:      g, Leagues: all, Day: days[0],
		AppURL: "/?league=" + g.ID + "&date=" + days[0].Date,
	}
	for _, vt := range verdictTexts {
		grp := guideGroup{Verdict: vt}
		for _, m := range days[0].Matches {
			if m.Verdict != nil && m.Verdict.ID == vt.ID {
				grp.Matches = append(grp.Matches, m)
			}
		}
		if len(grp.Matches) > 0 {
			p.Groups = append(p.Groups, grp)
		}
	}
	for _, m := range days[0].Matches {
		if m.Verdict == nil {
			p.Pending = append(p.Pending, m)
		}
	}
	s.html(w, r, 300, "day", p)
}

func (s *Server) guideMatch(w http.ResponseWriter, r *http.Request) {
	g, all, ok := s.guideLeague(w, r)
	if !ok {
		return
	}
	slug := r.PathValue("match")
	id := slug[strings.LastIndex(slug, "-")+1:]
	v, err := s.db.Match(r.Context(), s.version, id)
	if errors.Is(err, store.ErrNotFound) || (err == nil && v.LeagueID != g.ID) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	m := toMatch(*v)
	gm := toGuideMatch(g, *v)
	if gm.URL != r.URL.Path {
		http.Redirect(w, r, gm.URL, http.StatusMovedPermanently)
		return
	}
	local := v.Kickoff.In(g.loc())
	name := gm.Home.Name + " v " + gm.Away.Name
	sameDay := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, g.loc())
	views, err := s.db.Matches(r.Context(), s.version, g.ID, sameDay, sameDay.AddDate(0, 0, 1))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var others []guideMatch
	for _, d := range guideDays(g, views, func(o store.MatchView) bool { return o.ID != v.ID && isFinal(o) }) {
		others = append(others, d.Matches...)
	}
	ld := map[string]any{
		"@context": "https://schema.org", "@type": "SportsEvent", "name": name, "sport": "Soccer",
		"startDate": m.Kickoff.Format(time.RFC3339), "url": siteURL + gm.URL,
		"homeTeam": map[string]string{"@type": "SportsTeam", "name": gm.Home.Name},
		"awayTeam": map[string]string{"@type": "SportsTeam", "name": gm.Away.Name},
	}
	if gm.Venue != "" {
		ld["location"] = map[string]string{"@type": "Place", "name": gm.Venue}
	}
	raw, _ := json.Marshal(ld)
	s.html(w, r, 600, "match", guidePage{
		Title:       name + ": worth watching? No spoilers",
		Description: "Is " + name + " (" + g.Name + ", " + local.Format("2 January 2006") + ") worth watching? A verdict without the score.",
		Canonical:   siteURL + gm.URL,
		NoIndex:     !gm.Played,
		League:      g, Leagues: all, Match: gm, Others: others,
		Day:    guideDay{Date: local.Format("2006-01-02"), Label: local.Format("Monday 2 January 2006"), URL: "/watch/" + g.Slug + "/" + local.Format("2006-01-02")},
		AppURL: "/?league=" + g.ID + "&date=" + local.Format("2006-01-02"),
		JSONLD: template.JS(raw),
	})
}

type sitemapURL struct {
	Loc string `xml:"loc"`
}

type sitemapSet struct {
	XMLName xml.Name     `xml:"urlset"`
	XMLNS   string       `xml:"xmlns,attr"`
	URLs    []sitemapURL `xml:"url"`
}

func (s *Server) sitemap(w http.ResponseWriter, r *http.Request) {
	all, err := s.enabled(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	set := sitemapSet{XMLNS: "http://www.sitemaps.org/schemas/sitemap/0.9"}
	add := func(path string) { set.URLs = append(set.URLs, sitemapURL{siteURL + path}) }
	add("/")
	add("/watch")
	add("/support")
	add("/privacy")
	now := s.now()
	for _, g := range all {
		add("/watch/" + g.Slug)
		views, err := s.db.Matches(r.Context(), s.version, g.ID, now.AddDate(0, 0, -90), now)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		days := guideDays(g, views, isFinal)
		for i := len(days) - 1; i >= 0; i-- {
			add(days[i].URL)
			for _, m := range days[i].Matches {
				add(m.URL)
			}
		}
	}
	body, err := xml.MarshalIndent(set, "", " ")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.send(w, r, 3600, "application/xml; charset=utf-8", append([]byte(xml.Header), body...))
}

func (s *Server) html(w http.ResponseWriter, r *http.Request, maxAge int, name string, p guidePage) {
	var buf bytes.Buffer
	if err := guideTemplates.ExecuteTemplate(&buf, name, p); err != nil {
		s.fail(w, r, err)
		return
	}
	s.send(w, r, maxAge, "text/html; charset=utf-8", buf.Bytes())
}

func (s *Server) send(w http.ResponseWriter, r *http.Request, maxAge int, contentType string, body []byte) {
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
	h.Set("Content-Type", contentType)
	w.Write(body)
}

var guideTemplates = template.Must(template.New("guide").Parse(`
{{define "head"}}<!doctype html>
<html lang="en">
  <head>
    <meta charset="utf-8" />
    <meta name="viewport" content="width=device-width, initial-scale=1" />
    <meta name="theme-color" content="#06060f" />
    <title>{{.Title}} · Matchday Heat</title>
    <meta name="description" content="{{.Description}}" />
    <link rel="canonical" href="{{.Canonical}}" />{{if .NoIndex}}
    <meta name="robots" content="noindex" />{{end}}
    <link rel="icon" href="/favicon.ico" sizes="48x48" />
    <link rel="icon" href="/favicon.svg" type="image/svg+xml" />
    <link rel="apple-touch-icon" href="/apple-touch-icon.png" />
    <link rel="stylesheet" href="/watch.css" />
    <meta property="og:type" content="website" />
    <meta property="og:site_name" content="Matchday Heat" />
    <meta property="og:url" content="{{.Canonical}}" />
    <meta property="og:title" content="{{.Title}}" />
    <meta property="og:description" content="{{.Description}}" />
    <meta property="og:image" content="https://matchdayheat.com/og.png" />
    <meta name="twitter:card" content="summary_large_image" />{{if .JSONLD}}
    <script type="application/ld+json">{{.JSONLD}}</script>{{end}}
  </head>
  <body>
    <header class="top">
      <a class="brand" href="/">
        <img src="/favicon.svg" alt="" width="30" height="30" />
        <div><strong>MATCHDAY HEAT</strong><p>Find the games worth watching. No scores.</p></div>
      </a>
      <nav class="leagues" aria-label="Competition">{{$cur := .League.Slug}}{{range .Leagues}}
        <a href="/watch/{{.Slug}}"{{if eq .Slug $cur}} class="sel" aria-current="page"{{end}}>{{.Name}}</a>{{end}}
      </nav>
    </header>
    <main>
{{end}}

{{define "foot"}}
      <nav class="legal" aria-label="About this site">
        <a href="{{if .AppURL}}{{.AppURL}}{{else}}/{{end}}">Open in Matchday Heat</a>
        <a href="/support">Support</a>
        <a href="/privacy">Privacy</a>
      </nav>
    </main>
  </body>
</html>
{{end}}

{{define "teams"}}
          <div class="team"><img class="crest" src="{{.Home.Crest}}" alt="" width="28" height="28" loading="lazy" /><span class="name">{{.Home.Name}}</span></div>
          <div class="team"><img class="crest" src="{{.Away.Crest}}" alt="" width="28" height="28" loading="lazy" /><span class="name">{{.Away.Name}}</span></div>{{end}}

{{define "chip"}}{{if .Verdict}}<span class="chip {{.Verdict.ID}}">{{.Verdict.Title}}</span>{{else if .Played}}<span class="chip pending">Verdict soon</span>{{end}}{{end}}

{{define "cardbody"}}
          <header><span class="when">{{.When}}{{if .Round}}<em> · {{.Round}}</em>{{end}}</span>{{template "chip" .}}</header>{{template "teams" .}}{{end}}

{{define "card"}}{{if .Played}}
        <a class="card" href="{{.URL}}">{{template "cardbody" .}}
        </a>{{else}}
        <div class="card">{{template "cardbody" .}}
        </div>{{end}}{{end}}

{{define "index"}}{{template "head" .}}
      <h1 class="page">Worth watching?</h1>
      <p class="context">
        For anyone watching later. Every finished match gets a verdict, from must watch to skip, and no page
        shows a score.
      </p>
      <div class="grid">{{range .Leagues}}
        <a class="card league" href="/watch/{{.Slug}}"><span class="name">{{.Name}}</span></a>{{end}}
      </div>
{{template "foot" .}}{{end}}

{{define "hub"}}{{template "head" .}}
      <h1 class="page">{{.League.Name}}</h1>
      <p class="context">Recent matches, best first. No scores on this page.</p>
      {{range .Days}}
      <section class="group">
        <h2><a href="{{.URL}}">{{.Label}}</a></h2>
        <div class="grid">{{range .Matches}}{{template "card" .}}{{end}}
        </div>
      </section>
      {{else}}
      <p class="empty">No {{.League.Name}} matches in the last four weeks.</p>
      {{end}}
      {{range .Upcoming}}
      <section class="group upcoming">
        <h2>{{.Label}}<small>Still to come</small></h2>
        <div class="grid">{{range .Matches}}{{template "card" .}}{{end}}
        </div>
      </section>
      {{end}}
{{template "foot" .}}{{end}}

{{define "day"}}{{template "head" .}}
      <h1 class="page">{{.Day.Label}}</h1>
      <p class="context"><a href="/watch/{{.League.Slug}}">{{.League.Name}}</a> · No scores on this page.</p>
      {{range .Groups}}
      <section class="group {{.Verdict.ID}}">
        <h2>{{.Verdict.Title}}<small>{{.Verdict.Blurb}}</small></h2>
        <div class="grid">{{range .Matches}}{{template "card" .}}{{end}}
        </div>
      </section>
      {{end}}
      {{if .Pending}}
      <section class="group">
        <h2>Verdict soon</h2>
        <div class="grid">{{range .Pending}}{{template "card" .}}{{end}}
        </div>
      </section>
      {{end}}
{{template "foot" .}}{{end}}

{{define "match"}}{{template "head" .}}
      <p class="context"><a href="/watch/{{.League.Slug}}">{{.League.Name}}</a> · <a href="{{.Day.URL}}">{{.Day.Label}}</a></p>
      <article class="card feature">
        <header><span class="when">{{.Match.When}}{{if .Match.Round}}<em> · {{.Match.Round}}</em>{{end}}</span>{{if .Match.Verdict}}{{template "chip" .Match}}{{else if .Match.Played}}<span class="chip pending">Verdict soon</span>{{else}}<span class="chip pending">Not played yet</span>{{end}}</header>
        <h1 class="sr">{{.Match.Home.Name}} v {{.Match.Away.Name}}</h1>{{template "teams" .Match}}
        {{if .Match.Venue}}<div class="venue">{{.Match.Venue}}</div>{{end}}
        <p class="say">{{if .Match.Verdict}}{{.Match.Verdict.Blurb}}{{else if .Match.Played}}The verdict is on its way.{{else}}The verdict appears within minutes of full time.{{end}}</p>
        <footer><a class="button" href="{{.AppURL}}">Give me a hint</a><a class="button" href="{{.AppURL}}">Reveal the score</a></footer>
      </article>
      {{if .Others}}
      <section class="group">
        <h2>Same day</h2>
        <div class="grid">{{range .Others}}{{template "card" .}}{{end}}
        </div>
      </section>
      {{end}}
{{template "foot" .}}{{end}}
`))
