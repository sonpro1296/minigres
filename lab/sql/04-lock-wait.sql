-- Lock waits: two transactions WRITING the same row. Readers never wait (MVCC),
-- writers do. Needs the accounts table from 01-nonrepeatable-read.sql.
-- Three psql sessions on the primary: A and B write, C watches.
-- Tip: SELECT pg_backend_pid(); in A and B first, to recognize them in C.
--
-- Observed 2026-12-17 (Postgres 18.7):
--   run 1 (B at READ COMMITTED): B's UPDATE hung until A committed, then went
--     through; final balance 120. B re-read the newest committed row (110) and
--     added its +10 to that: no lost update.
--   run 2 (B at REPEATABLE READ): after A committed, B failed with
--     ERROR:  40001: could not serialize access due to concurrent update
--   (Same SQLSTATE as 03, different check: a write-write conflict on the same row.
--    03 is a read/write dependency, which only SERIALIZABLE tracks.)

-- ===== run 1: B at READ COMMITTED =====
-- [A] step 0: reset
UPDATE accounts SET balance = 100 WHERE id = 1;
-- [A] step 1
BEGIN;
-- [A] step 2: A now holds a row lock on id 1
UPDATE accounts SET balance = balance + 10 WHERE id = 1;
-- [B] step 3                                  expect: hangs (waiting for A's lock)
UPDATE accounts SET balance = balance + 10 WHERE id = 1;

-- [C] step 4: who waits on whom?   expect: B wait_event_type = Lock,
--     blocked_by = {A's pid}; A state = 'idle in transaction'
SELECT pid, state, wait_event_type, wait_event,
       pg_blocking_pids(pid) AS blocked_by, left(query, 50) AS query
FROM   pg_stat_activity
WHERE  backend_type = 'client backend';
-- [C] step 4b: the lock B is waiting for   expect: one row, granted = false, B's pid
SELECT locktype, relation::regclass, transactionid, mode, granted, pid
FROM   pg_locks
WHERE  NOT granted;

-- [A] step 5                                  expect: B's UPDATE completes at once
COMMIT;
-- [B] step 7                                  expect: 120 (not 110)
SELECT balance FROM accounts WHERE id = 1;

-- ===== run 2: B at REPEATABLE READ =====
-- [A] step 8: reset
UPDATE accounts SET balance = 100 WHERE id = 1;
-- [A] step 9
BEGIN;
-- [A] step 10
UPDATE accounts SET balance = balance + 10 WHERE id = 1;
-- [B] step 11
\set VERBOSITY verbose
BEGIN ISOLATION LEVEL REPEATABLE READ;
-- [B] step 12: takes B's snapshot (balance 100)
SELECT balance FROM accounts WHERE id = 1;
-- [B] step 13                                 expect: hangs
UPDATE accounts SET balance = balance + 10 WHERE id = 1;
-- [A] step 14
COMMIT;
-- [B] step 15                                 expect: ERROR 40001 ... concurrent update
-- [B] step 16
ROLLBACK;
