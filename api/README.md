# matchdayheat api

The Matchday Heat backend. It keeps a local copy of match data in PostgreSQL so
that nothing else in the system ever calls a data provider.

One binary, several modes:

| Mode | What it does |
|---|---|
| `matchdayheat migrate` | Apply database migrations and exit |
| `matchdayheat ingest` | Run the scheduler: refresh fixtures, watch for full time, fetch match detail, cache crests |
| `matchdayheat serve` | Serve the HTTP API |
| `matchdayheat score` | Re-score every finished match from stored data |
| `matchdayheat ratings` | Print how viewers' ratings compare with the model's verdicts |
| `matchdayheat backfill -from YYYY-MM-DD [-to YYYY-MM-DD]` | Load past fixtures and match detail. Safe to interrupt and re-run |

Every mode applies pending migrations on start.

## Running locally

Needs Go 1.25+ and a PostgreSQL 16+ server.

```sh
createdb matchdayheat_dev
export DATABASE_URL="postgres:///matchdayheat_dev?host=/tmp"

go test ./...
go run ./cmd/matchdayheat backfill -from 2026-11-01   # a couple of weeks is enough to work with
go run ./cmd/matchdayheat ingest
```

## Settings

| Variable | Default | Meaning |
|---|---|---|
| `DATABASE_URL` | required | PostgreSQL connection string |
| `MH_LEAGUES` | all seven | Comma-separated league ids, e.g. `eng.1,uefa.champions` |
| `MH_ESPN_MIN_INTERVAL` | `1s` | Minimum gap between upstream requests |
| `MH_FIXTURES_EVERY` | `12h` | How often the fixture window (2 days back, 28 ahead) is re-read |
| `MH_LIVE_POLL_EVERY` | `5m` | How often matches in progress are checked for full time |
| `MH_TICK_EVERY` | `30s` | Scheduler tick |
| `MH_LISTEN_ADDR` | `:8080` | Serve mode: API address |
| `MH_ANALYTICS_ID` | none | Serve mode: GA4 measurement id (`G-…`) or Tag Manager container id (`GTM-…`) handed to the page. Unset means no analytics |
| `MH_METRICS_ADDR` | `:9090` | Ingest mode: `/healthz`, `/readyz`, `/metrics` |

## How ingest behaves

- **Fixtures.** One request per league per fixture day. Leagues publish a
  season calendar, so only days with matches are requested.
- **Rescheduling.** The fixture window is re-read every 12 hours and matches
  are updated in place, so a new kickoff time or a postponement replaces the
  old one. A match that disappears from its day is shown as postponed until
  it reappears under its new date.
- **Full time.** While a league has a match under way, its scoreboard is
  polled every five minutes. Nothing is polled otherwise.
- **Match detail.** A finished match is fetched 15 minutes after full time,
  again at 3 hours and at 24 hours to pick up stat corrections, then frozen.
  A match found long after it was played is fetched once.
- **Archive.** Each detail payload is stored in `raw_payloads` (minus
  editorial content), so matches can be re-parsed and re-scored without
  another upstream request.
- **Crests.** Downloaded once per team at 160 px and stored in the database.
  Browsers never contact the provider.
- **Failures.** A failed detail fetch is retried with a growing delay and
  abandoned after eight consecutive errors.

## Ratings

`POST /api/v1/matches/{id}/rating` with `{"device": "<uuid>", "verdict": "worth_it"}`
records a viewer's own verdict on a finished match. `device` is a random id
the browser generates; a second rating from the same id replaces the first.
No account is needed and no address is stored.

Ratings move the verdict the list shows. Each one counts as the middle of its
verdict's band, and the model's own score counts as three ratings
(`score.CrowdPrior`). `matchdayheat ratings` prints the model-against-viewers
table used to recalibrate the weights.

Against spam:

- An address counts once per match, whatever browser ids it sends. What is
  stored is a salted hash of address and match, so the same address cannot
  be followed from one match to another. A household shares one vote.
- One address can store at most five browsers' ratings per match, and the web
  tier allows about 12 rating requests a minute per address.
- Ratings change nothing until three addresses have rated a match
  (`score.CrowdMin`), and then move the verdict at most one step.
- `/metrics` on the ingest pod reports rating volume, including the most
  ratings any one match received in the last hour. `matchdayheat ratings`
  lists the most-rated matches of the last day, and
  `matchdayheat ratings -purge-match ID` or `-purge-since 2026-12-13T18:00:00Z`
  deletes a flood.

## Layout

```
cmd/matchdayheat      entry point
internal/model       provider-neutral types
internal/provider    the interface a data source implements
internal/provider/espn
internal/store       PostgreSQL access and migrations
internal/ingest      scheduler, detail queue, backfill
internal/score       the four components, verdicts, viewer ratings
internal/api         HTTP handlers and the spoiler levels
```

## Data source

Match data comes from ESPN's public site API, which is undocumented and
unsupported. All access is rate-limited and confined to `internal/provider/espn`,
so another source can be added by implementing `provider.Provider`.
