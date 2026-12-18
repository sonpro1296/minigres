# Isolation in Postgres (week 5)

Postgres 18.7 on the lab primary, two psql sessions in tmux panes (A and B).
Every experiment is a replayable script in `lab/sql/`, with the steps marked `[A]`/`[B]`
in order and the observed result in its header. Reference: PostgreSQL docs 13.2
"Transaction Isolation"; DDIA chapter 7 (snapshot isolation, write skew).

## The levels, as Postgres implements them
| Level | Snapshot | Detects |
|---|---|---|
| READ COMMITTED (default) | a new one for **every statement** | nothing extra; a write waits for a row lock, then re-reads the newest committed row |
| REPEATABLE READ | **one** for the whole transaction (taken at its first statement) | write-write conflicts on the **same row** -> 40001 |
| SERIALIZABLE | one per transaction, like REPEATABLE READ | also **read/write dependencies** between transactions (SSI) -> 40001 |

Postgres's REPEATABLE READ is snapshot isolation: stricter than the SQL standard
requires (no phantom reads), but write skew is still possible.

## Three anomalies and which level prevents each

| # | Anomaly | Allowed at | Prevented at | Script |
|---|---|---|---|---|
| 1 | Non-repeatable read | READ COMMITTED | REPEATABLE READ | `01-nonrepeatable-read.sql` |
| 2 | Write skew | REPEATABLE READ | SERIALIZABLE | `02-write-skew.sql` |
| 3 | (2 at SERIALIZABLE) fails with 40001, must retry | - | SERIALIZABLE | `03-serializable-retry.sql` |

### 1. Non-repeatable read
A reads a balance, B commits an update, A reads again in the same transaction.
- READ COMMITTED: 100, then **50**: same query, same transaction, different answer.
- REPEATABLE READ: 100, then **100**: A keeps its first snapshot. After A commits, a new
  transaction sees 50.

### 2. Write skew (the on-call doctors)
Rule: at least one doctor stays on call. Alice and Bob both run, concurrently:
"count on-call doctors; if more than one, take myself off call".
- REPEATABLE READ: both counted **2**, both COMMITs **succeeded with no error**, and
  nobody is on call. Each decided from its own snapshot and updated a **different** row;
  snapshot isolation only checks writes to the same row, never re-checks reads. The
  premise ("2 on call") was broken by the other transaction.

### 3. SERIALIZABLE: detect, fail, retry
Same scenario at SERIALIZABLE: Alice commits; Bob's COMMIT fails:
```
HINT:  The transaction might succeed if retried.
```
SQLSTATE 40001 (serialization_failure; expected, the code itself was not captured for this
run, see the note under the table below). Bob retries **from BEGIN**: a new snapshot shows
1 on call, so the app logic keeps him on call; final state alice=false, bob=true. The
rule holds.

Retry rules:
- Retry the **whole transaction**, reads included. Re-sending only the failed UPDATE
  would reuse the stale decision.
- Limit retries (3-5) with a short random pause.
- Retry only 40001 (and 40P01, deadlock): those are races; other errors are not.

## Two different 40001s
| Where | Message | What was detected |
|---|---|---|
| 03, SERIALIZABLE | could not serialize access due to read/write dependencies among transactions (*expected wording; only the HINT was captured*) | a read that another transaction's write invalidated (SSI) |
| 04, REPEATABLE READ | `ERROR:  40001: could not serialize access due to concurrent update` | a write to a row changed after this transaction's snapshot |
Same code, same response (retry from BEGIN), different mechanism. REPEATABLE READ can
only catch the second kind, which is why it missed the doctors.

## Lock waits (`04-lock-wait.sql`)
MVCC means readers never wait, but two writers on the **same row** do. A updates row 1
inside an open transaction; B's UPDATE of row 1 hangs until A commits.
- Watch it from a third session: `pg_stat_activity` shows B with
  `wait_event_type = Lock` and `pg_blocking_pids(B) = {A}`; A is `idle in transaction`;
  `pg_locks WHERE NOT granted` shows B's waiting lock.
  (Expected per the docs; actual pane-C output not recorded yet.)
- B at READ COMMITTED: when A commits, B's `balance = balance + 10` runs against A's new
  value: final **120**, not 110. It re-reads the newest committed row, so no lost update.
- B at REPEATABLE READ: when A commits, B fails with
  `40001: could not serialize access due to concurrent update`.

## Index vs sequential scan (`05-explain-index-vs-seqscan.sql`)
1,000,000 rows (~150 bytes each, ~50 per 8 KB page, so ~20,000 pages). One row by key:
| Query | Plan | Buffers (hit + read) |
|---|---|---|
| by `email`, no index | Seq Scan | 14,320 + 4,911 = **19,231** |
| by `email`, after `CREATE INDEX` | Index Scan | 4 + 1 = **5** |
| by `id` (primary key) | Index Scan | 12 + 2 = 14 (likely includes planning buffers; recheck) |
Same one-row answer, ~3,800x fewer pages with the index: a few B-tree levels plus one
heap page. `hit` = already in Postgres's cache, `read` = fetched from disk or the OS cache.
