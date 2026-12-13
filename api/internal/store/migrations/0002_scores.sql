-- One row per match per weights version, so a new calibration can be compared
-- with the old one before it replaces it.
CREATE TABLE scores (
    match_id    text NOT NULL REFERENCES matches(id) ON DELETE CASCADE,
    version     text NOT NULL,
    drama       real,
    quality     real,
    stakes      real,
    surprise    real,
    total       real NOT NULL,
    verdict     text NOT NULL,
    detail      jsonb NOT NULL,
    computed_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (match_id, version)
);
CREATE INDEX scores_version_verdict ON scores (version, verdict);
