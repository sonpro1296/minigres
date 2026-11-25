# Go network notes

## Why a blocked Read ignores context
`select` only waits on channels. `conn.Read` is a blocking function call, not a
channel signal, so a `select` on `ctx.Done()` can't interrupt it. Running `Read` in a
separate goroutine and sending the result over a channel doesn't fix this: when `ctx`
fires and we return, that goroutine stays blocked in `Read` forever, which is a leaked
goroutine (goleak catches it).

## Two ways to unblock it
- `conn.SetReadDeadline(t)`: a deadline is an absolute time; it applies to future
  *and currently-blocked* `Read` calls. Once `t` passes, `Read` fails with an error
  wrapping `os.ErrDeadlineExceeded` (check with `errors.Is`); a time that has already
  passed, like `time.Now()`, makes it fail immediately. The connection is still usable
  afterward: set a new deadline in the future and keep going. Used for the idle timeout:
  the handler resets it to `now + IdleTimeout` before every `Read`.
- `conn.Close()`: any blocked `Read` or `Write` returns an error at once, and the
  connection is gone for good. Used for forced shutdown, called from another goroutine.

Source: `net.Conn` doc comments, https://go.dev/src/net/net.go (checked 2026-11-24).

## Read vs io.ReadFull
- `conn.Read(buf)` reads *up to* `len(buf)` bytes: whatever has arrived so far. TCP is a
  byte stream, not messages, so a partial read is normal and you must check `n`.
- `io.ReadFull(conn, buf)` keeps calling `Read` until exactly `len(buf)` bytes arrive, or
  returns an error (`io.ErrUnexpectedEOF` if the stream ends partway). On an error such as a
  deadline it may have filled only part of `buf`, so don't trust `buf` when `err != nil`.
- Echo server uses `Read`: it echoes whatever chunk arrives. Load client uses `ReadFull`: it
  knows exactly how many bytes it sent. Wire protocols (week 3: length prefix, then body)
  need `ReadFull`.

Source: `io` package docs, https://pkg.go.dev/io (checked 2026-11-25).
