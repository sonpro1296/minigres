-- Anomaly 3: the write-skew scenario (02) at SERIALIZABLE fails with SQLSTATE 40001
-- and must be RETRIED from BEGIN; the retry sees fresh data and keeps the rule.
-- Needs the doctors table from 02-write-skew.sql.
-- Two psql sessions on the primary: A (Alice) and B (Bob). Steps strictly in order.
-- Tip: \set VERBOSITY verbose shows the SQLSTATE in the error;
--      after an error, \echo :LAST_ERROR_SQLSTATE prints it.
-- Observed 2026-12-17 (Postgres 18.7): B's COMMIT (step 8) failed with
--   HINT:  The transaction might succeed if retried.
-- (SQLSTATE expected 40001, serialization_failure.) Retry: step 10 showed 1,
-- step 12 showed alice=false, bob=true: one doctor still on call, rule kept.

-- [A] step 0: reset
UPDATE doctors SET on_call = true;

-- [A] step 1
BEGIN ISOLATION LEVEL SERIALIZABLE;
-- [B] step 2
BEGIN ISOLATION LEVEL SERIALIZABLE;
-- [A] step 3                                         expect: 2
SELECT count(*) FROM doctors WHERE on_call;
-- [B] step 4                                         expect: 2
SELECT count(*) FROM doctors WHERE on_call;
-- [A] step 5
UPDATE doctors SET on_call = false WHERE name = 'alice';
-- [B] step 6
UPDATE doctors SET on_call = false WHERE name = 'bob';
-- [A] step 7                                         expect: COMMIT (Alice wins)
COMMIT;
-- [B] step 8                                         expect: ERROR 40001, could not serialize access
COMMIT;

-- Bob's retry: start over from BEGIN (a new transaction gets a new snapshot).
-- Re-sending only the UPDATE would reuse the stale decision.
-- [B] step 9
BEGIN ISOLATION LEVEL SERIALIZABLE;
-- [B] step 10                                        expect: 1 (Bob sees Alice left)
SELECT count(*) FROM doctors WHERE on_call;
-- [B] step 11: app logic: count = 1 means Bob is the last one on call, so he must not leave
ROLLBACK;
-- [B] step 12                                        expect: alice=false, bob=true
SELECT * FROM doctors;
