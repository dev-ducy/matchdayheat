-- What viewers made of a match, on the same four-step scale as the verdict.
-- One row per browser per match; a browser is a random id it made up itself,
-- so nothing here identifies a person.
CREATE TABLE ratings (
    match_id   text NOT NULL REFERENCES matches(id) ON DELETE CASCADE,
    device_id  uuid NOT NULL,
    verdict    text NOT NULL CHECK (verdict IN ('must_watch','worth_it','background','skip')),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (match_id, device_id)
);
