# Postgres wire protocol notes (week 3)

Protocol 3.0, `lab/pgclient`, against the lab primary (Postgres 18.7, `trust` for
`postgres` from 172.28.0.1/32). Reference: PostgreSQL docs, chapter 54
"Frontend/Backend Protocol" (54.2 Message Flow, 54.7 Message Formats, 54.8 Error fields).

## Message framing
- Regular message: `Byte1 type` + `Int32 length` + body. The length counts itself
  (4 bytes) but not the type byte, so the body is `length - 4` bytes.
- Integers are big-endian. `ReadyForQuery` on the wire: `5a 00 00 00 05 49` =
  `'Z'`, length 5, body `'I'`.
- Startup message is the exception: no type byte. `Int32 length` + `Int32 version`
  (196608 = 3.0) + `key\0value\0` pairs + a final `\0`. The version slot doubles as a
  request code (SSLRequest 80877103, CancelRequest 80877102), so the server can tell
  what kind of first message it got before it knows anything else.

## Start-up sequence

### Predictions (before the first run, 2026-12-08)
| Question | Predicted | Actual |
|---|---|---|
| First message | `R` | `R` ✓ |
| Number of `ParameterStatus` | about 5 | 15 ✗ |
| Message right before `Z` | `S` | `K` ✗ |

### Raw messages (step 4: type + body as `%q`)
```
R  "\x00\x00\x00\x00"
S  "in_hot_standby\x00off\x00"
S  "integer_datetimes\x00on\x00"
S  "TimeZone\x00Etc/UTC\x00"
S  "IntervalStyle\x00postgres\x00"
S  "search_path\x00\"$user\", public\x00"
S  "is_superuser\x00on\x00"
S  "application_name\x00\x00"
S  "default_transaction_read_only\x00off\x00"
S  "scram_iterations\x004096\x00"
S  "DateStyle\x00ISO, MDY\x00"
S  "standard_conforming_strings\x00on\x00"
S  "session_authorization\x00postgres\x00"
S  "client_encoding\x00UTF8\x00"
S  "server_version\x0018.7 (Debian 18.7-1.pgdg13+5)\x00"
S  "server_encoding\x00UTF8\x00"
K  "\x00\x1c\xa8\x01s;\xea\xe1"
Z  "I"
```

### Annotated
| Message | Body | Meaning |
|---|---|---|
| `R` AuthenticationOk | `Int32 0` | auth code 0 = ok (trust rule matched) |
| `S` ParameterStatus × 15 | `key\0value\0` | server settings sent up front; resent later if one changes |
| `K` BackendKeyData | `Int32 pid, Int32 secret` | pid `0x001ca801` = 1878017; needed only to cancel a query |
| `Z` ReadyForQuery | `Byte1 status` | `I` idle (`T` in transaction, `E` failed transaction) |

Order: auth -> parameters -> cancel key -> ready. `K` comes last, not `S`.

Worth noticing:
- `application_name\0\0`: an empty value is still a valid string, not missing.
- `in_hot_standby off`: this node is the primary. Free primary/replica signal on
  every connection; useful for failover work (stage 2).
- `is_superuser on`: trust gives full superuser with no password, which is why the
  trust rule must stay limited to the lab host.
- The `K` body is binary: `s;` in the `%q` dump is just bytes that happen to be
  printable. Decode numbers, don't print them as text.

### Decoded (step 5)
```
$ go run ./lab/pgclient/cmd/pgclient -addr 127.0.0.1:5432 "SELECT 1"
ParameterStatus: in_hot_standby = off
ParameterStatus: integer_datetimes = on
ParameterStatus: TimeZone = Etc/UTC
ParameterStatus: IntervalStyle = postgres
ParameterStatus: search_path = "$user", public
ParameterStatus: is_superuser = on
ParameterStatus: application_name = 
ParameterStatus: default_transaction_read_only = off
ParameterStatus: scram_iterations = 4096
ParameterStatus: DateStyle = ISO, MDY
ParameterStatus: standard_conforming_strings = on
ParameterStatus: session_authorization = postgres
ParameterStatus: client_encoding = UTF8
ParameterStatus: server_version = 18.7 (Debian 18.7-1.pgdg13+5)
ParameterStatus: server_encoding = UTF8
panic: TODO: Query
        panic: TODO: Close
```
(Query not written yet. The nested panic: the deferred `conn.Close()` in `main` still
runs while the first panic unwinds, and panicked too.)

## Start-up failure cases (2026-12-08)

Replica without a trust rule asks for SCRAM:
```
$ go run ./lab/pgclient/cmd/pgclient -addr 127.0.0.1:5433 "SELECT 1"
connect: unsupported auth method: code 10
exit status 1
```
Code 10 = AuthenticationSASL (SCRAM-SHA-256). pgclient only supports trust (code 0).

A listener that never answers (`nc -l 5555`), with a 2 s timeout:
```
$ nc -l 5555 &
$ go run ./lab/pgclient/cmd/pgclient -addr 127.0.0.1:5555 -timeout 2s "SELECT 1"
)userpostgresdatabasepostgresconnect: read message: read tcp 127.0.0.1:37386->127.0.0.1:5555: i/o timeout
exit status 1
```
- `)userpostgresdatabasepostgres` is the startup message as `nc` received it. `)` is
  byte `0x29` = 41, the length field; the version bytes and `\0`s don't print.
- `DialTimeout` only limits the TCP connect. The `i/o timeout` comes from
  `SetDeadline` on the connection, set for the whole start-up and cleared at `Z`.

## Simple query
TODO (step 8-9): `SELECT 1`, `SELECT generate_series(1,1000)`, `SELECT 1; SELECT 2`,
`SELECT NULL, ''`, `SELEC 1` (SQLSTATE).

## Wireshark capture
TODO (session C): `tcpdump -w` on the lab host, each packet matched to a message above.
