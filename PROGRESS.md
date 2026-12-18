# Progress log

Start date: 2026-11-13    Hours per week: about 10

## Status
| Stage | Weeks | Status | Notes |
|---|---|---|---|
| 0. Foundations | 1-6 | in progress | week 1 met 2026-11-13; week 2 started 2026-11-14 |
| 1. Thin gateway | 7-9 | not started | |
| 2. Consensus | 10-24 | not started | |
| 3. Routing | 25-36 | not started | |
| 4. Streaming | 37-48 | not started | |
| 5. Wrap-up | 49-52 | not started | |

## Weekly entries
Copy this block for each week. A target is met only with evidence: the command and its output.

### Week N: title
- Planned hours / actual hours:
- Target (from `plan/`):
- Met? yes / no / partly
- Evidence (command and output, or file path):
- What I learned:
- What went wrong / blockers:
- Carry over to next week:

### Week 1: Docker lab
- Planned hours / actual hours: 10 /
- Target (from `plan/stage-0-foundations.md`): `pg_stat_replication` on the primary shows two
  `streaming` rows; `lab/check.sh` passes; a port scan from outside shows only SSH.
- Met? yes (2026-11-13). Open follow-up: check.sh reports "not in recovery" when a replica
  is unreachable; should say "cannot query".
- Evidence (command and output, or file path):
  - [x] Two streaming replicas (2026-11-13):
    ```
    $ docker exec pg-primary psql -U postgres -c "SELECT client_addr, state, sync_state FROM pg_stat_replication;"
     client_addr |   state   | sync_state
    -------------+-----------+------------
     172.28.0.3  | streaming | async
     172.28.0.4  | streaming | async
    (2 rows)
    $ docker exec pg-replica1 psql -U postgres -c "SELECT pg_is_in_recovery();"
     t
    ```
  - [x] Ports bound to 127.0.0.1 only (2026-11-13):
    ```
    $ sudo ss -tlnp | grep -E '543[2-4]'
    LISTEN 0 4096 127.0.0.1:5434 0.0.0.0:* users:(("docker-proxy",pid=207159,fd=8))
    LISTEN 0 4096 127.0.0.1:5433 0.0.0.0:* users:(("docker-proxy",pid=207247,fd=8))
    LISTEN 0 4096 127.0.0.1:5432 0.0.0.0:* users:(("docker-proxy",pid=206975,fd=8))
    ```
  - [x] Restart path + named replicas (2026-11-13), after adding `cluster_name` (93c567c):
    ```
    $ make lab-down && make lab-up && docker exec pg-primary psql -U postgres -c "SELECT application_name, client_addr, state FROM pg_stat_replication;" && docker logs pg-replica1 2>&1 | head -5
     application_name | client_addr |   state
    ------------------+-------------+-----------
     pg-replica2      | 172.28.0.3  | streaming
     pg-replica1      | 172.28.0.4  | streaming
    replica: data directory exists, starting as-is
    PostgreSQL Database directory appears to contain a database; Skipping initialization
    LOG:  starting PostgreSQL 18.7 ... aarch64
    $ bash ./check.sh; echo "exit=$?"
    ... PASS
    exit=0
    ```
    Container IPs swapped between runs (.3/.4); identify replicas by name, never by IP.
  - [x] `lab/check.sh` passes (2026-11-13), also confirms pg-replica2 in recovery:
    ```
    $ make lab-check; echo "exit=$?"
    ok:   pg-primary is primary
    ok:   pg-replica1 is in recovery
    ok:   pg-replica2 is in recovery
    ok:   pg-primary reports 2 streaming replicas
    ok:   wrote check-1794582335367442771-9258 on pg-primary
    ok:   pg-replica1 has the row after 109 ms
    ok:   pg-replica2 has the row after 106 ms
    PASS
    exit=0
    ```
    The ms figures are dominated by `docker exec` overhead, not replication lag.
  - [x] `lab/check.sh` fails loudly with pg-replica2 stopped (2026-11-13):
    ```
    $ docker stop pg-replica2 && make lab-check; echo "exit=$?"; docker start pg-replica2
    ok:   pg-primary is primary
    ok:   pg-replica1 is in recovery
    Error response from daemon: container 7dbbe985... is not running
    FAIL: pg-replica2 is not in recovery (promoted or misconfigured?)
    make: *** [Makefile:21: lab-check] Error 1
    exit=2
    ```
    Exit is non-zero, but the FAIL message is wrong: the container was down, not promoted.
    Fix: report "cannot query" separately from a wrong answer.
  - [~] External reachability from Windows laptop (2026-11-13), 4 ports only:
    ```
    PS> 22,5432,5433,5434 | % { Test-NetConnection <lab-host> -Port $_ | select RemotePort, TcpTestSucceeded }
    22 True / 5432 False / 5433 False / 5434 False   (as reported)
    ```
    Port 22 is the positive control.
  - [x] nmap connect scan from Windows laptop (2026-11-13; nmap 7.80, `-sT` because Npcap fails):
    ```
    PS> nmap -sT -Pn --unprivileged -p 22,5432,5433,5434 <lab-host>
    PORT     STATE    SERVICE
    22/tcp   open     ssh
    5432/tcp filtered postgresql
    5433/tcp filtered pyrrho
    5434/tcp filtered sgi-arrayd
    ```
    `filtered` = packets dropped by a firewall in front of the host, not merely "closed".
  - [x] Full external scan, all 65,535 TCP ports (2026-11-13, 2905 s):
    ```
    PS> nmap -sT -Pn --unprivileged -T4 -p- <lab-host>
    Host is up (0.062s latency).
    Not shown: 65534 filtered ports
    PORT   STATE SERVICE
    22/tcp open  ssh
    ```
- Decision 2026-11-14: expose Postgres ports to the internet (`LAB_BIND_IP=0.0.0.0` on the
  lab host, cloud firewall opened for 5432-5434) for direct access from the laptop, accepting
  the risk because the lab holds no real data. This overrides the CLAUDE.md rule "keep
  Postgres ports off the public internet". The Week 1 scan evidence above describes the
  setup before this change. Repo default stays `127.0.0.1`.
- What I learned:
- What went wrong / blockers:
- Carry over to next week:

### Week 2: Go for network code
- Planned hours / actual hours: 10 /
- Target (from `plan/stage-0-foundations.md`): `go test -race -count=20 ./...` passes;
  1,000 concurrent clients echo within a timeout; the shutdown test shows no leaked goroutines.
- Met? partly (2026-11-25): all tests pass on the lab host; `go vet` and the load client run still open.
- Definition of done (each item = a named test or a command; paste output as evidence):
  - Behaviour (tests in `lab/echo/server_test.go`)
    - [x] `TestEcho`: table-driven; empty write, 1 byte, "hello", 64 KiB, 1 MiB all echo back byte-for-byte.
    - [x] `TestConcurrentClients`: 1,000 clients connect at once, each sends a unique payload,
          each gets *its own* payload back; whole test finishes within 10 s.
    - [x] `TestIdleTimeout`: with idle timeout 100 ms, a silent client is disconnected within
          100-500 ms (assert both bounds; too early is also a bug).
    - [x] `TestActiveClientNotTimedOut`: a client that keeps sending past the idle timeout
          stays connected (deadline is reset per read, not set once).
    - [x] `TestConnCount`: open 3 -> count 3; close them -> count returns to 0 (poll with a deadline).
  - Shutdown
    - [x] `TestShutdownNoClients`: `Shutdown` returns nil promptly; `Serve` returns `ErrServerClosed`.
    - [x] `TestShutdownRefusesNewConns`: after `Shutdown` starts, a new dial fails.
    - [x] `TestShutdownDrains`: an in-flight client finishes its echo before shutdown completes.
    - [x] `TestShutdownForce`: an idle client that never leaves; `Shutdown(ctx)` with 200 ms
          deadline returns `context.DeadlineExceeded` and the connection is closed.
    - [x] `TestShutdownTwice`: calling `Shutdown` twice neither panics nor hangs.
  - Leaks and races
    - [x] Every test package uses `goleak.VerifyTestMain` (go.uber.org/goleak).
    - [x] `go test -race -count=20 ./lab/echo/...` passes, output pasted here.
    - [ ] `go vet ./...` is clean.
  - Load client
    - [ ] `go run ./lab/echo/cmd/loadclient -addr 127.0.0.1:<port> -n 1000` prints
          successes, failures and total time; 1000/1000 succeed. Output pasted here.
  - Write-down
    - [x] Short note `docs/notes/go-network.md`: why a blocked `Read` ignores context, and how
          deadlines/`Close` unblock it (3-5 sentences, own words).
- Out of scope this week: TLS, metrics endpoints, config files, any Postgres code.
- Evidence (command and output, or file path):
  - [x] Race + leak run on the lab host (2026-11-25), real goleak v1.3.0:
    ```
    sonvd@tinted-desire:~/minigres$ go test -race -count=20 ./lab/echo/...
    ok      github.com/sonpro1296/minigres/lab/echo 27.120s
    ?       github.com/sonpro1296/minigres/lab/echo/cmd/loadclient  [no test files]
    ```
    Covers the 10 named tests plus `TestShutdownBeforeServe` and `TestZeroTimeoutsMeanNoTimeout`.
  - [~] Same command on the Windows laptop (2026-11-25): everything passes except
    `TestConcurrentClients`, ~790/1000 dials refused in every run
    ("No connection could be made because the target machine actively refused it").
    Cause: Windows caps the listen backlog at about 200 and rejects the overflow; Linux drops
    it and the client retries. Not a server bug; the lab host (Linux) is the reference.
  - Note: `docs/notes/go-network.md`, assembled from my Session A answers and checked against
    the `net.Conn` and `io` docs.
- AI did: coached Session A (Q1-Q10); wrote `server_test.go` on request and the zero-timeout
  fix in `server.go` (`deadline()` helper). I wrote the rest of `server.go`.
- What I learned:
- What went wrong / blockers:
- Carry over to next week:

### Week 3: Postgres wire protocol
- Planned hours: 10
- Target (from `plan/stage-0-foundations.md`): the client runs `SELECT 1` and
  `SELECT generate_series(1,1000)`; an invalid query prints its SQLSTATE;
  `docs/notes/wire-protocol.md` has the annotated message sequence.
- Met? yes (2026-12-09).
- Definition of done:
  - [x] `lab/pgclient` with no driver: startup (protocol 3.0, trust), simple `Query`,
        decodes RowDescription, DataRow, CommandComplete, ReadyForQuery, ErrorResponse.
  - [x] `SELECT 1` and `SELECT generate_series(1,1000)` work on the lab host.
  - [x] An invalid query prints its SQLSTATE.
  - [x] `tcpdump -w` capture opened in Wireshark, each packet matched to a message.
  - [x] `docs/notes/wire-protocol.md` with the annotated message sequence.
- Evidence (command and output, or file path): all in `docs/notes/wire-protocol.md`.
  - Start-up, raw and decoded (2026-12-08): `R`, 15 x `S`, `K`, `Z`; `server_version 18.7`.
  - Start-up failures (2026-12-08): replica without a trust rule gives
    `unsupported auth method: code 10`; a silent listener (`nc -l 5555`) gives
    `i/o timeout` after 2 s.
  - Queries on the lab host (2026-12-09):
    ```
    $ go run ./lab/pgclient/cmd/pgclient "SELECT generate_series(1,1000)" | tail -3
    999
    1000
    (SELECT 1000)
    $ go run ./lab/pgclient/cmd/pgclient "SELEC 1"; echo "exit=$?"
    ERROR ERROR (SQLSTATE 42601): syntax error at or near "SELEC"
    exit status 1
    exit=1
    ```
    (`ERROR ERROR` was a format-string slip in `main.go`, fixed afterwards; output is
    now `ERROR (SQLSTATE 42601): ...`.) Also checked: `SELECT 1; SELECT 2` (two results),
    `SELECT NULL, ''`, `SELECT 1 WHERE false`, `CREATE TEMP TABLE`.
  - Wireshark (2026-12-09): `tcpdump -i lo` on the lab host; frames matched to messages in
    the note (startup 41 bytes, `Q` 14, `T/D/C/Z` 66, `E/Z` 100, `X` 5).
- Decision 2026-12-01: Postgres ports stay open (LAB_BIND_IP=0.0.0.0) and the primary
  gets `host all postgres 172.28.0.1/32 trust` at the top of `pg_hba.conf`, so trust
  applies only to connections from the lab host itself. Verified from the lab host:
  `psql -h 127.0.0.1 -U postgres -c "SELECT 1;"` connects with no password.
  Not yet verified: from the laptop, the same command must still ask for a password.
- AI did: coached Session A (Q1-Q5) and simplified the 54.2 reading; wrote the
  `lab/pgclient` skeleton and `cmd/pgclient/main.go`; reviewed each step against fake
  servers; wrote `docs/notes/wire-protocol.md` from my outputs. I wrote the framing,
  reader, decoders, `Connect`, `Query` and `Close`.
- What I learned:
  - Predictions were 1 of 3: 15 ParameterStatus (not ~5), and `K` comes right before `Z`.
  - TCP segments are not messages: all 18 start-up messages arrived in one segment.
  - The message length includes itself; a DataRow column length does not.
  - `C` ends a statement, `Z` ends the query string; commands like CREATE send no `T`.
  - Go: `append(slice, *p)` stores a copy; a nil `*PgError` returned as `error` is not
    `== nil`; `DialTimeout` does not limit reads, `SetDeadline` does.
- What went wrong / blockers: `make lab-up` failed because `lab/.env` was missing on the
  lab host (2026-12-01); fixed. Several decoder and `Query` bugs, listed in the note.
- Carry over to next week:
  - Laptop check that the trust rule does not reach the internet (see Decision above).
  - No automated tests for `lab/pgclient` yet: table-driven tests for `readMessage` and
    the decoders, using the byte strings in the note.

### Week 4: Failover by hand
- Planned hours: 10
- Target (from `plan/stage-0-foundations.md`): `docs/runbook-failover.md` has exact commands,
  timings, and a table "setting -> acknowledged writes lost"; it can be followed from scratch.
- Met? partly (2026-12-14): writer built, lab prepared, one async failover run done.
  Not done: rejoin of the old primary with `pg_rewind`, the sync run, the runbook.
  Moved on to week 5 by choice; the rest is carried over below.
- Done:
  - [x] Writer `lab/failover/writer` (pgx): logs an id only after its commit is acknowledged,
        batched fsync, sticky log error, stops on the first unknown outcome.
  - [x] `lab/failover/setup.sql`, `lab/failover/check-acks.sql` (lost + unacknowledged).
  - [x] Sanity run, no failover (2026-12-13): 1000 acknowledged, 0 lost, 0 unacknowledged.
  - [x] Lab: `restart: "no"` on all Postgres containers; `data_checksums` = on (so `pg_rewind`
        needs no `wal_log_hints`); new random passwords in `lab/.env`; `~/.pgpass` on the lab host.
  - [x] Async run 1 (2026-12-14): kill primary, compare LSNs, promote pg-replica1, repoint pg-replica2.
- Evidence:
  - Restart policy:
    ```
    $ docker inspect -f '{{.Name}} {{.HostConfig.RestartPolicy.Name}}' pg-primary pg-replica1 pg-replica2
    /pg-primary no
    /pg-replica1 no
    /pg-replica2 no
    ```
  - Async run 1, writer summary at the kill:
    ```
    Acknowledged writes: 9083
    Last acknowledged id: 9083
    Unknown outcome for id: 9084
    Elapsed time: 22.535044892s
    Writes per second: 403.06
    Stopped due to error: unknown outcome: unexpected EOF
    ```
  - Both replicas at the kill (port 5433, 5434): in recovery, received = replayed = `0/4246EB0` (a tie).
  - Promoted pg-replica1: `pg_walfile_name(pg_current_wal_lsn())` = `000000020000000000000004` (timeline 2).
  - Repointed pg-replica2 (`primary_conninfo` host -> pg-replica1, reload), its log:
    ```
    started streaming WAL from primary at 0/4000000 on timeline 1
    End of WAL reached on timeline 1 at 0/4246EB0.
    new target timeline is 2
    restarted WAL streaming at 0/4000000 on timeline 2
    ```
  - `check-acks.sql` on the new primary: acknowledged 9083, **lost 0**, unacknowledged 0.
- Notes:
  - Async 0 lost is ONE run, not a guarantee: replicas on the same host get WAL in microseconds,
    so a random kill rarely lands between the local commit and shipping. Toxiproxy latency or
    more concurrent writers would widen that window.
  - `pg_control_checkpoint().timeline_id` still showed 1 right after promotion (fast promotion
    does not wait for a checkpoint); the WAL file name shows the new timeline immediately.
  - A killed container's name disappears from Docker DNS ("could not translate host name").
  - Repointing: the robust command sets the whole `primary_conninfo`, with the password taken
    from the container's environment.
  - Week 3 carry-over closed: `make lab-reset` removed the trust line; there is no trust rule now.
- Carry over:
  - Rejoin the old primary with `pg_rewind` (optionally `pg_waldump` from `0/4246EB0` first, to
    see whether id 9084 committed locally on the old primary).
  - Sync run: `synchronous_standby_names = 'ANY 1 ("pg-replica1", "pg-replica2")'`.
  - Timings for every step (T0-T3).
  - `docs/runbook-failover.md` with commands, timings, and the result table.
  - Tests for `lab/pgclient` (from week 3).
