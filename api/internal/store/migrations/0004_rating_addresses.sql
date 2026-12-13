-- Spam control for ratings. Each rating carries a salted hash of the address
-- it came from (never the address), and an address counts once per match
-- however many browser ids it sends.
ALTER TABLE ratings ADD COLUMN addr_hash bytea;
CREATE INDEX ratings_match_addr ON ratings (match_id, addr_hash);

CREATE TABLE settings (
    key   text PRIMARY KEY,
    value text NOT NULL
);
INSERT INTO settings (key, value)
VALUES ('rating_salt', gen_random_uuid()::text || gen_random_uuid()::text);

-- The ratings that count: the latest one per address per match. A rating with
-- no address (local development) counts per browser.
CREATE VIEW counted_ratings AS
SELECT DISTINCT ON (match_id, COALESCE(encode(addr_hash, 'hex'), device_id::text))
       match_id, verdict, updated_at
FROM ratings
ORDER BY match_id, COALESCE(encode(addr_hash, 'hex'), device_id::text), updated_at DESC;
