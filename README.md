# Matchday Heat

Which matches are worth watching, without telling you the score.

Built for people who record their football and watch it later. Each finished
match gets one of four verdicts: **Must watch**, **Worth it**, **Background**
or **Skip**. The page never receives a score unless you ask for one.

Covers the Premier League, La Liga, Bundesliga, Serie A, Ligue 1 and the
Champions League.

## How spoilers are kept out

The API has three levels, each a separate request:

| Level | Endpoint | Contains |
|---|---|---|
| 0 | `GET /api/v1/matches` | Teams, kickoff, state and verdict. No score, no events, no numbers |
| 1 | `GET /api/v1/matches/{id}/hints` | Viewing advice such as "stay to the end" |
| 2 | `GET /api/v1/matches/{id}/reveal` | Score, timeline, stats and how the verdict was reached |

Level 0 is enforced by the response types and by a test that fails the build
if a result can be found anywhere in a level-0 response. A match in progress
shows only that it is in progress. Star a team and even its verdicts stay
hidden until you ask.

One limit worth knowing: any verdict is a small hint. Four coarse buckets keep
it small; they cannot make it zero.

## How a verdict is reached

Four components, each scored 0 to 1 from stored match data:

- **Drama** follows a running forecast of the result and adds up how far each
  goal, red card and missed penalty moved it. A late equaliser moves it a long
  way; a fourth goal at 3-0 barely at all.
- **Quality** is goalmouth action whether or not it produced goals: shots,
  shots on target, the woodwork, and whether both sides threatened.
- **Stakes** is what was known before kickoff: league position, cup round, how
  evenly matched the sides were, and club stature. Two of a league's
  traditional big clubs meeting is a big match, and a big club in the bottom
  half is a story every week.
- **Surprise** is how unexpected the result was, against pre-match odds and
  against the table: a side far below its opponent taking points, or anyone
  taking points off a big club.

Weights and thresholds are versioned in `api/internal/score`, and every match
can be re-scored from stored data when they change.

Viewers can rate a match they have watched on the same four-step scale. Their
ratings nudge the verdict shown to everyone else, and the gap between ratings
and the model is what the weights are tuned against.

## Layout

| Path | What |
|---|---|
| `api/` | Go backend: ingest, scoring and the HTTP API. See `api/README.md` |
| `web/` | React + Vite frontend, served as static files by nginx |
| `deploy/k8s/` | OpenShift manifests, plain YAML |

Nothing but the ingest process talks to a data provider: match data and team
crests are cached in PostgreSQL. Browsers talk only to this site, unless the
operator sets a Google Analytics or Tag Manager id (`MH_ANALYTICS_ID`). Then the
page also loads Google's tag and reports page views and a few actions (league and day chosen,
hint, reveal, rating, team starred), never a result. Browsers sending Do Not
Track or Global Privacy Control are left out.

## Running locally

```sh
createdb matchdayheat_dev
export DATABASE_URL="postgres:///matchdayheat_dev?host=/tmp"

cd api
go run ./cmd/matchdayheat backfill -from 2026-11-01
go run ./cmd/matchdayheat serve &

cd ../web
npm ci && npm run dev
```

## Deploying

```sh
oc apply -f deploy/k8s/
oc create secret generic matchdayheat-db -n matchdayheat --from-literal=password="$(openssl rand -hex 24)"
oc start-build matchdayheat-api -n matchdayheat --from-dir=api --follow
oc start-build matchdayheat-web -n matchdayheat --from-dir=web --follow
```

Images use Red Hat Hardened Images (Project Hummingbird) bases, pinned by
digest. All pods run non-root with a read-only root filesystem, and network
policies allow only router → web → api → database, plus ingest to the database
and out to the internet.

## Data

Match data comes from ESPN's public site API, which is unofficial and may
change without notice. Team crests are the property of their clubs; they are
fetched at runtime and are not part of this repository.
