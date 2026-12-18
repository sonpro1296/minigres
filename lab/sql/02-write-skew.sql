-- Anomaly 2: write skew at REPEATABLE READ (snapshot isolation).
-- Rule: at least one doctor must stay on call. Alice (A) and Bob (B) each check
-- "is someone else on call?" and go off duty, concurrently.
-- Two psql sessions on the primary: A and B. Run the steps strictly in order:
-- both READ (steps 3, 4) before either WRITES (steps 5, 6).
-- Observed 2026-12-17 (Postgres 18.7): steps 3 and 4 both showed 2, both COMMITs
-- succeeded with no error, step 9 showed alice=false, bob=false (nobody on call).
-- Why: each decides from its own snapshot and updates a DIFFERENT row; REPEATABLE
-- READ only detects write-write conflicts on the same row, never re-checks reads.

-- [A] step 0: setup
DROP TABLE IF EXISTS doctors;
CREATE TABLE doctors (name text PRIMARY KEY, on_call boolean NOT NULL);
INSERT INTO doctors VALUES ('alice', true), ('bob', true);

-- [A] step 1
BEGIN ISOLATION LEVEL REPEATABLE READ;
-- [B] step 2
BEGIN ISOLATION LEVEL REPEATABLE READ;
-- [A] step 3                                         expect: 2
SELECT count(*) FROM doctors WHERE on_call;
-- [B] step 4                                         expect: 2
SELECT count(*) FROM doctors WHERE on_call;
-- [A] step 5: "someone else is on call, I can leave"
UPDATE doctors SET on_call = false WHERE name = 'alice';
-- [B] step 6: Bob decides the same
UPDATE doctors SET on_call = false WHERE name = 'bob';
-- [A] step 7                                         expect: COMMIT (no error)
COMMIT;
-- [B] step 8                                         expect: COMMIT (no error)
COMMIT;
-- [A] step 9                                         expect: both false <- rule broken
SELECT * FROM doctors;
