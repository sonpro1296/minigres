-- Run on the NEW primary after the failover, from the directory that holds acks.log.
--   psql -h 127.0.0.1 -p <new-primary-port> -U postgres -f lab/failover/check-acks.sql
-- Everything runs in one psql session, because the TEMP table lives only that long.
\set ON_ERROR_STOP on

CREATE TEMP TABLE log (id bigint PRIMARY KEY);  -- PRIMARY KEY: a duplicate in the log fails loudly
\copy log FROM 'acks.log'

\echo '--- acknowledged (lines in acks.log)'
SELECT count(*) AS acknowledged FROM log;

\echo '--- acknowledged writes LOST (in the log, missing from the table)'
SELECT count(*) AS lost FROM log l
WHERE NOT EXISTS (SELECT 1 FROM acks a WHERE a.id = l.id);
SELECT l.id AS lost_id FROM log l
WHERE NOT EXISTS (SELECT 1 FROM acks a WHERE a.id = l.id)
ORDER BY l.id;

\echo '--- committed but never acknowledged (in the table, missing from the log)'
SELECT a.id AS unacknowledged_id, a.inserted_at FROM acks a
WHERE NOT EXISTS (SELECT 1 FROM log l WHERE l.id = a.id)
ORDER BY a.id;
