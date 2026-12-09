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

### Message flow
```
client  Q  "SELECT 1\0"
server  T  RowDescription     columns: names + types       (only for statements that return rows)
server  D  DataRow  x N       one per row
server  C  CommandComplete    tag, e.g. "SELECT 1"         (ends ONE statement)
server  Z  ReadyForQuery      'I'                          (ends the WHOLE query string)
```
- A statement is `T D... C` (returns rows) or just `C` (CREATE, INSERT, UPDATE...).
  `C` ends a statement; `T` is optional.
- Several statements in one string: one `T D... C` group each, then a single `Z`.
- On `E` (ErrorResponse) the server still sends `Z`. Keep reading until `Z`, or the
  next query reads the leftover `Z` and everything is one step out of sync.

### Formats used
| Message | Body |
|---|---|
| `Q` Query | `String` query text, null-terminated |
| `T` RowDescription | `Int16` count, then per column: `String` name, `Int32` table OID, `Int16` column no., `Int32` type OID, `Int16` type size, `Int32` type modifier, `Int16` format |
| `D` DataRow | `Int16` count, then per column: `Int32` length (-1 = NULL), `Byte(n)` value as text |
| `C` CommandComplete | `String` tag |
| `Z` ReadyForQuery | `Byte1` status: `I` idle, `T` in transaction, `E` failed transaction |

Two different length rules:
- the message length (in the 5-byte header) **includes itself**;
- a `DataRow` column length **does not include itself**. `SELECT 1` row:
  `44 00 00 00 0b 00 01 00 00 00 01 31` = `'D'`, message length 11, 1 column,
  column length 1, `'1'`.

`SELECT 1` RowDescription body: name `?column?`, table OID 0 and column 0 (not from a
table), type OID 23 (int4), size 4, modifier -1, format 0 (text).

### Results on the lab host (2026-12-09)
```
$ go run ./lab/pgclient/cmd/pgclient "SELECT 1"
?column?
1
(SELECT 1)

$ go run ./lab/pgclient/cmd/pgclient "SELECT generate_series(1,1000)" | tail -3
999
1000
(SELECT 1000)

$ go run ./lab/pgclient/cmd/pgclient "SELECT 1; SELECT 2"
?column?
1
(SELECT 1)
?column?
2
(SELECT 1)

$ go run ./lab/pgclient/cmd/pgclient "SELECT NULL, ''"
?column? | ?column?
NULL | 
(SELECT 1)

$ go run ./lab/pgclient/cmd/pgclient "SELECT 1 WHERE false"
?column?
(SELECT 0)

$ go run ./lab/pgclient/cmd/pgclient "CREATE TEMP TABLE t(x int)"
(CREATE TABLE)

$ go run ./lab/pgclient/cmd/pgclient "SELEC 1"; echo "exit=$?"
ERROR ERROR (SQLSTATE 42601): syntax error at or near "SELEC"
exit status 1
exit=1
```
(`ERROR ERROR`: the first is literal text in `main.go`'s format string, the second is
the severity field. Cosmetic; fixed afterwards.)

What each run shows:
| Query | Shows |
|---|---|
| `SELECT 1` | full `T D C Z` round trip |
| `generate_series(1,1000)` | 1000 `D` messages, tag `SELECT 1000` (done-when) |
| `SELECT 1; SELECT 2` | 2 `C`, 1 `Z`: the loop stops at `Z`, not `C` |
| `SELECT NULL, ''` | length -1 (NULL) vs length 0 (empty string) |
| `WHERE false` | `T` is still sent with zero rows; tag `SELECT 0` |
| `CREATE TEMP TABLE` | no `T`, just `C` |
| `SELEC 1` | `E` with SQLSTATE 42601 (syntax error), then `Z`; exit 1 (done-when) |

Worth noticing:
- In `SELECT 1; SELECT 2` the second tag is `SELECT 1`, not `SELECT 2`: for SELECT the
  number in the tag is the **row count**, not the statement.

### Bugs found while building Query
- **No length on `Q`.** Sent `51 53 45 4c 45 ...`: the server would read "SELE" as a
  ~1.4 GB length. Framing is a contract in both directions; use `writeMessage`.
- **Lost rows (Go copy).** `append(results, *currentResult)` stores a copy; rows and
  tag were then added to the original, which was never returned. Fixed by storing
  pointers (`[]*Result`) so there is one struct per result.
- **One state too few.** `C` was treated as "the current result's tag", so `CREATE`
  (no `T`) failed and `SELECT 1; INSERT ...` overwrote the first tag. Fix: two states,
  open result / no open result; `C` closes the open result (`currentResult = nil`), and
  a `C` with no open result creates a tag-only result.
- **Nil pointer inside an interface.** `Query` returned a nil `*PgError` as `error`; the
  interface then holds a type, so `err != nil` was true for a successful query and
  `main` crashed reading `pgErr.Severity`. Rule: for "no error", return a plain `nil`.
- **Cross-message check.** Each `DataRow` must have as many values as the
  `RowDescription` has columns; otherwise the stream is out of sync.

## Wireshark capture (2026-12-09)

`sudo tcpdump -i lo -w ~/pg-week3.pcap 'tcp port 5432'` on the lab host while running
`pgclient "SELECT 1"` (client port 43940) and `pgclient "SELEC 1"` (client port 43948),
opened in Wireshark on the laptop. Wireshark decodes port 5432 as PGSQL.
`>` = client to server, `<` = server to client. Frame lengths include 66 bytes of
Ethernet/IP/TCP headers, so Postgres payload = length - 66.

### Connection 1: `SELECT 1` (client port 43940)
| Frame | Direction | Wireshark | Len | Payload | Matches |
|---|---|---|---|---|---|
| 1-3 | | SYN, SYN-ACK, ACK | | 0 | TCP handshake (`DialTimeout`) |
| 4 | > | `?` | 107 | 41 | startup message: length 41 = `0x29`; `?` because it has no type byte |
| 6 | < | `R/S x15/K/Z` | 535 | 469 | **all 18 start-up messages in one TCP segment** |
| 7 | > | ACK Seq=42 Ack=470 | 66 | 0 | client has sent 41 bytes, received 469 |
| 8 | > | `Q` | 80 | 14 | `'Q'` + length 13 + `"SELECT 1\0"` (9) |
| 9 | < | `T/D/C/Z` | 132 | 66 | T 34 + D 12 + C 14 + Z 6 = 66: whole result in one segment |
| 10 | > | `X` | 71 | 5 | Terminate: `'X'` + length 4, from `Close()` |
| 11-14 | | FIN, ACK, FIN | | 0 | TCP close (client FIN Seq=61 = 41 + 14 + 5 + 1) |

### Connection 2: `SELEC 1` (client port 43948)
| Frame | Direction | Wireshark | Len | Payload | Matches |
|---|---|---|---|---|---|
| 16-18 | | SYN, SYN-ACK, ACK | | 0 | TCP handshake |
| 19 | > | `?` | 107 | 41 | startup message |
| 21 | < | `R/S x15/K/Z` | 535 | 469 | start-up, again one segment |
| 23 | > | `Q` | 79 | 13 | `'Q'` + length 12 + `"SELEC 1\0"` (8) |
| 24 | < | `E/Z` | 166 | 100 | ErrorResponse (SQLSTATE 42601), then ReadyForQuery |
| 25 | > | `X` | 71 | 5 | Terminate |
| 26-29 | | FIN, ACK, FIN | | 0 | TCP close (server FIN Seq=570 = 1 + 469 + 100) |

### What the capture shows
- **TCP segments are not messages.** Prediction: how many TCP packets for the 18
  start-up messages? Answer: **one** (535 bytes). The query reply (`T D C Z`) also came
  as one. The reverse happens too: one big message can be split over several segments.
  This is why `readMessage` reads by the length field with `io.ReadFull` and never
  assumes "one `Read` = one message".
- The byte counts line up exactly with the formats: startup 41, `Q` 14 / 13,
  `X` 5, and TCP sequence numbers (`Seq=42 Ack=470`) equal the payload bytes so far.
- `X` (Terminate) is sent before the TCP FIN: `Close()` says goodbye at the protocol
  level, then closes the socket.
- Frames 12 and 27 are TCP retransmissions of the client's FIN, a few ms later. This is
  TCP-level, below the Postgres protocol; not investigated further.
