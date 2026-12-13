-- Run on the primary before each experiment.
--   psql -h 127.0.0.1 -p 5432 -U postgres -f lab/failover/setup.sql
-- DROP + CREATE so every run starts from an empty table (ids restart at 1).
DROP TABLE IF EXISTS acks;
CREATE TABLE acks (
    id          bigint PRIMARY KEY,
    inserted_at timestamptz NOT NULL DEFAULT now()
);
