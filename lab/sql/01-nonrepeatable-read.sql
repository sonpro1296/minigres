-- Anomaly 1: non-repeatable read at READ COMMITTED (prevented at REPEATABLE READ).
-- Two psql sessions on the primary (e.g. tmux panes): A and B.
--   psql -h 127.0.0.1 -p 5432 -U postgres
-- Run the steps strictly in order. B runs in autocommit (no BEGIN), so each
-- UPDATE commits immediately.
-- Observed 2026-12-17 (Postgres 18.7): run 1 read 100 then 50; run 2 read 100 then 100.

-- [A] step 0: setup
DROP TABLE IF EXISTS accounts;
CREATE TABLE accounts (id int PRIMARY KEY, balance int);
INSERT INTO accounts VALUES (1, 100);

-- ===== run 1: READ COMMITTED (new snapshot per statement) =====
-- [A] step 1
BEGIN ISOLATION LEVEL READ COMMITTED;
-- [A] step 2                                          expect: 100
SELECT balance FROM accounts WHERE id = 1;
-- [B] step 3
UPDATE accounts SET balance = 50 WHERE id = 1;
-- [A] step 4                                          expect: 50  <- non-repeatable read
SELECT balance FROM accounts WHERE id = 1;
-- [A] step 5
COMMIT;

-- ===== run 2: REPEATABLE READ (one snapshot per transaction) =====
-- [A] step 6: reset
UPDATE accounts SET balance = 100 WHERE id = 1;
-- [A] step 7
BEGIN ISOLATION LEVEL REPEATABLE READ;
-- [A] step 8                                          expect: 100
SELECT balance FROM accounts WHERE id = 1;
-- [B] step 9
UPDATE accounts SET balance = 50 WHERE id = 1;
-- [A] step 10                                         expect: 100 <- still the step-8 snapshot
SELECT balance FROM accounts WHERE id = 1;
-- [A] step 11
COMMIT;
-- [A] step 12 (new transaction, new snapshot)         expect: 50
SELECT balance FROM accounts WHERE id = 1;
