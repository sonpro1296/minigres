// Package pgclient is a tiny Postgres client with no driver: Week 3 of minigres.
// It speaks protocol 3.0: startup with trust auth, then simple Query.
// Design notes: docs/notes/wire-protocol.md. (Qn) tags refer to the Session A questions.
package pgclient

import (
	"database/sql"
	"fmt"
	"net"
	"time"
)

// protocolVersion30 is major 3, minor 0: 3<<16 | 0 = 196608 (Q3).
const protocolVersion30 = 3 << 16

// maxMessageLen caps the length field before we allocate. The value is our own
// sanity limit, not part of the protocol (Q1).
const maxMessageLen = 64 << 20 // 64 MiB

// Conn is one connection to a Postgres server, after a successful startup.
type Conn struct {
	nc     net.Conn
	params map[string]string // ParameterStatus values: server_version, TimeZone, ...
	pid    uint32            // from BackendKeyData (only needed to cancel queries)
	secret uint32
	status byte // last ReadyForQuery status: 'I' idle, 'T' in transaction, 'E' failed transaction
}

// Column describes one result column, from RowDescription.
type Column struct {
	Name    string
	TypeOID uint32 // e.g. 23 = int4, 25 = text
}

// Result is everything one statement returned.
type Result struct {
	Columns []Column
	Rows    [][]sql.NullString // Valid == false means NULL (Q5)
	Tag     string             // CommandComplete tag, e.g. "SELECT 1000"
}

// PgError is an ErrorResponse from the server.
type PgError struct {
	Severity string // field 'S'
	Code     string // field 'C': the SQLSTATE, e.g. "42601" (syntax error)
	Message  string // field 'M'
}

func (e *PgError) Error() string {
	return fmt.Sprintf("%s %s: %s", e.Severity, e.Code, e.Message)
}

// Connect dials addr, sends the startup message, and reads until ReadyForQuery.
func Connect(addr, user, database string, timeout time.Duration) (*Conn, error) {
	// TODO: dial with a timeout.
	// TODO (Q3): send the startup message: no type byte.
	// TODO: read messages until 'Z':
	//   'R' AuthenticationOk: body is Int32 0; any other code -> error (we only do trust)
	//   'S' ParameterStatus:  two null-terminated strings -> c.params
	//   'K' BackendKeyData:   Int32 pid, Int32 secret
	//   'E' ErrorResponse:    start-up failed; return it as *PgError
	//   'N' NoticeResponse:   ignore (or print)
	//   'Z' ReadyForQuery:    save the status byte; done
	//   anything else:        error and close (Q4)
	conn, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return nil, fmt.Errorf("dial: %w", err)
	}
	conn.SetDeadline(time.Now().Add(timeout))

	c := &Conn{
		nc:     conn,
		params: make(map[string]string),
	}

	startupMsg := startupMessage(user, database)
	_, err = conn.Write(startupMsg)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("write startup message: %w", err)
	}

	for {
		msgType, body, err := readMessage(conn)
		r := &reader{b: body}
		if err != nil {
			conn.Close()
			return nil, fmt.Errorf("read message: %w", err)
		}
		switch msgType {
		case 'R':
			authCode := r.uint32()
			if r.err != nil {
				conn.Close()
				return nil, fmt.Errorf("bad R message: %w", r.err)
			}
			if authCode != 0 {
				conn.Close()
				return nil, fmt.Errorf("unsupported auth method: code %d", authCode)
			}
		case 'S':
			key := r.cstring()
			value := r.cstring()
			if r.err != nil {
				conn.Close()
				return nil, fmt.Errorf("bad S message: %w", r.err)
			}
			c.params[key] = value
		case 'K':
			c.pid = r.uint32()
			c.secret = r.uint32()
			if r.err != nil {
				conn.Close()
				return nil, fmt.Errorf("bad K message: %w", r.err)
			}
		case 'E':
			pgErr := decodeError(body)
			conn.Close()
			return nil, pgErr
		case 'N':
			// Ignore notice
		case 'Z':
			st := r.bytes(1)
			if r.err != nil {
				conn.Close()
				return nil, fmt.Errorf("bad Z message: %w", r.err)
			}
			c.status = st[0]
			conn.SetDeadline(time.Time{})
			return c, nil
		default:
			conn.Close()
			return nil, fmt.Errorf("unexpected message type: %c", msgType)
		}
		// fmt.Printf("%c  %q\n", msgType, body)

	}

}

// Query runs one simple Query and returns one Result per statement in sql.
// On an ErrorResponse it still reads up to ReadyForQuery before returning
// the error, so the connection stays in sync (Q4).
func (c *Conn) Query(sql string) ([]*Result, error) {
	// TODO: send 'Q' with the query string, null-terminated.
	// TODO (Q4): loop until 'Z', not 'C':
	//   'T' start a new Result, decode columns
	//   'D' append a decoded row to the current Result
	//   'C' set the current Result's Tag; one statement done
	//   'I' EmptyQueryResponse: nothing to do
	//   'E' remember the error, KEEP READING
	//   'N' ignore (or print)
	//   'Z' save status; return results and any remembered error
	//   anything else: error and close the connection
	err := writeMessage(c.nc, 'Q', append([]byte(sql), 0))
	if err != nil {
		c.nc.Close()
		return nil, fmt.Errorf("write Q message: %w", err)
	}

	var results []*Result
	var currentResult *Result
	var pgErr *PgError

	for {
		msgType, body, err := readMessage(c.nc)
		if err != nil {
			c.nc.Close()
			return nil, fmt.Errorf("read message: %w", err)
		}
		r := &reader{b: body}
		switch msgType {
		case 'T':
			cols, err := decodeRowDescription(body)
			if err != nil {
				c.nc.Close()
				return nil, fmt.Errorf("decode row description: %w", err)
			}
			results = append(results, &Result{Columns: cols})
			currentResult = results[len(results)-1]
		case 'D':
			if currentResult == nil {
				c.nc.Close()
				return nil, fmt.Errorf("received D message without T")
			}
			row, err := decodeDataRow(body)
			if len(row) != len(currentResult.Columns) {
				c.nc.Close()
				return nil, fmt.Errorf("bad DataRow: expected %d columns, got %d", len(currentResult.Columns), len(row))
			}
			if err != nil {
				c.nc.Close()
				return nil, fmt.Errorf("decode data row: %w", err)
			}
			currentResult.Rows = append(currentResult.Rows, row)
		case 'C':
			if currentResult == nil {
				// c.nc.Close()
				// return nil, fmt.Errorf("received C message without T")
				result := &Result{}
				results = append(results, result)
				currentResult = results[len(results)-1]
			}
			if len(body) < 1 {
				c.nc.Close()
				return nil, fmt.Errorf("bad C message: too short")
			}
			currentResult.Tag = string(body[:len(body)-1])
			currentResult = nil

		case 'I':
			// EmptyQueryResponse: nothing to do
		case 'E':
			pgErr = decodeError(body)
		case 'N':
			// Ignore notice
		case 'Z':
			st := r.bytes(1)
			if r.err != nil {
				c.nc.Close()
				return nil, fmt.Errorf("bad Z message: %w", r.err)
			}
			c.status = st[0]
			if pgErr != nil {
				return results, pgErr
			}
			return results, nil
		default:
			c.nc.Close()
			return nil, fmt.Errorf("unexpected message type: %c", msgType)
		}
	}
}

// Close sends Terminate ('X') and closes the connection.
func (c *Conn) Close() error {
	// TODO: send 'X' with an empty body (length 4), then close nc.
	err := writeMessage(c.nc, 'X', nil)
	if err != nil {
		c.nc.Close()
		return fmt.Errorf("write X message: %w", err)
	}
	return c.nc.Close()
}

// Status returns the transaction status from the last ReadyForQuery.
// You will need this in week 8.
func (c *Conn) Status() byte { return c.status }

func (c *Conn) Param(name string) string { return c.params[name] }
