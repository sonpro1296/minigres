-- EXPLAIN (ANALYZE, BUFFERS): finding ONE row with and without an index.
-- One psql session on the primary.
-- Observed 2026-12-17 (Postgres 18.7): by id -> Index Scan; by email without an
-- index -> Seq Scan (parallel); after CREATE INDEX on email -> Index Scan.
-- Buffers (shared hit + read):
--   by id:                 hit=12 read=2  (14; possibly the planning line; recheck)
--   by email, no index:    hit=14320 read=4911  (19,231 pages ~ the 20,000 estimate)
--   by email, with index:  hit=4 read=1  (5 pages)
--
-- Estimate: ~150 bytes per row, ~50 rows per 8 KB page -> 1M rows ~ 20,000 pages.
-- A Seq Scan reads all of them; an Index Scan touches ~4 (3 B-tree levels + 1 heap page).
-- "shared hit" = page already in Postgres's cache; "read" = fetched from disk/OS cache.
-- Run each query twice: the second run is usually mostly hits.

DROP TABLE IF EXISTS big;
CREATE TABLE big (id int PRIMARY KEY, email text, note text);
INSERT INTO big
SELECT i, 'user' || i || '@example.com', repeat('x', 100)
FROM generate_series(1, 1000000) AS i;
ANALYZE big;

-- 1. by primary key (indexed)                expect: Index Scan, a handful of buffers
EXPLAIN (ANALYZE, BUFFERS) SELECT * FROM big WHERE id = 500000;

-- 2. by email, no index                      expect: (Parallel) Seq Scan, ~20,000 buffers
EXPLAIN (ANALYZE, BUFFERS) SELECT * FROM big WHERE email = 'user500000@example.com';

-- 3. add the index, then the same query      expect: Index Scan, a handful of buffers
CREATE INDEX ON big (email);
EXPLAIN (ANALYZE, BUFFERS) SELECT * FROM big WHERE email = 'user500000@example.com';

-- How big is the table, really? (compare with the Seq Scan's buffer count)
SELECT pg_relation_size('big') / 8192 AS heap_pages;
