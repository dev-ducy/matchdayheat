CREATE TABLE leagues (
    id       text PRIMARY KEY,
    name     text NOT NULL,
    country  text NOT NULL DEFAULT '',
    sort     int  NOT NULL DEFAULT 0,
    enabled  boolean NOT NULL DEFAULT true
);

CREATE TABLE teams (
    id                 text PRIMARY KEY,
    name               text NOT NULL,
    short_name         text NOT NULL DEFAULT '',
    abbreviation       text NOT NULL DEFAULT '',
    color              text NOT NULL DEFAULT '',
    alt_color          text NOT NULL DEFAULT '',
    crest_url          text NOT NULL DEFAULT '',
    crest              bytea,
    crest_type         text,
    crest_fetched_at   timestamptz,
    crest_attempted_at timestamptz,
    updated_at         timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE matches (
    id            text PRIMARY KEY,
    league_id     text NOT NULL REFERENCES leagues(id),
    season        int  NOT NULL,
    round         text NOT NULL DEFAULT '',
    -- The provider's calendar day this fixture is listed under; polling uses it.
    fixture_day   date NOT NULL,
    kickoff       timestamptz NOT NULL,
    status        text NOT NULL,
    status_detail text NOT NULL DEFAULT '',
    home_team_id  text NOT NULL REFERENCES teams(id),
    away_team_id  text NOT NULL REFERENCES teams(id),
    home_score    int,
    away_score    int,
    home_pens     int,
    away_pens     int,
    venue         text NOT NULL DEFAULT '',
    attendance    int,

    -- Detail fetch queue. detail_due_at NULL means nothing more to fetch.
    final_seen_at     timestamptz,
    detail_due_at     timestamptz,
    detail_fetches    int NOT NULL DEFAULT 0,
    detail_errors     int NOT NULL DEFAULT 0,
    detail_last_error text,
    detail_fetched_at timestamptz,

    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX matches_league_kickoff ON matches (league_id, kickoff);
CREATE INDEX matches_kickoff ON matches (kickoff);
CREATE INDEX matches_detail_due ON matches (detail_due_at) WHERE detail_due_at IS NOT NULL;

-- Archived provider payloads, so matches can be re-parsed and re-scored
-- without going back upstream.
CREATE TABLE raw_payloads (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    provider   text NOT NULL,
    kind       text NOT NULL,
    ref        text NOT NULL,
    sha256     bytea NOT NULL,
    fetched_at timestamptz NOT NULL DEFAULT now(),
    body       jsonb NOT NULL,
    UNIQUE (provider, kind, ref, sha256)
);

CREATE TABLE match_events (
    match_id      text NOT NULL REFERENCES matches(id) ON DELETE CASCADE,
    seq           int  NOT NULL,
    kind          text NOT NULL,
    raw_type      text NOT NULL DEFAULT '',
    period        int  NOT NULL DEFAULT 0,
    clock_seconds int  NOT NULL DEFAULT 0,
    clock_display text NOT NULL DEFAULT '',
    side          text NOT NULL DEFAULT '',
    player        text NOT NULL DEFAULT '',
    text          text NOT NULL DEFAULT '',
    shootout      boolean NOT NULL DEFAULT false,
    PRIMARY KEY (match_id, seq)
);

CREATE TABLE match_commentary (
    match_id      text NOT NULL REFERENCES matches(id) ON DELETE CASCADE,
    seq           int  NOT NULL,
    kind          text NOT NULL,
    raw_type      text NOT NULL DEFAULT '',
    period        int  NOT NULL DEFAULT 0,
    clock_seconds int  NOT NULL DEFAULT 0,
    clock_display text NOT NULL DEFAULT '',
    side          text NOT NULL DEFAULT '',
    player        text NOT NULL DEFAULT '',
    text          text NOT NULL DEFAULT '',
    PRIMARY KEY (match_id, seq)
);

CREATE TABLE match_stats (
    match_id text NOT NULL REFERENCES matches(id) ON DELETE CASCADE,
    side     text NOT NULL,
    name     text NOT NULL,
    value    double precision NOT NULL,
    PRIMARY KEY (match_id, side, name)
);

CREATE TABLE match_odds (
    match_id   text PRIMARY KEY REFERENCES matches(id) ON DELETE CASCADE,
    source     text NOT NULL DEFAULT '',
    home_ml    double precision NOT NULL,
    draw_ml    double precision NOT NULL,
    away_ml    double precision NOT NULL,
    over_under double precision
);

-- Timestamps for periodic jobs, e.g. "fixtures:eng.1".
CREATE TABLE ingest_state (
    key    text PRIMARY KEY,
    ran_at timestamptz NOT NULL
);
