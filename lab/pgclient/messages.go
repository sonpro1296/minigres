package pgclient

import (
	"database/sql"
	"encoding/binary"
	"fmt"
	"io"
)

// ---------------------------------------------------------------------------
// Framing (Q1, Q2)
// ---------------------------------------------------------------------------

// readMessage reads one regular message: type byte, Int32 length, body.
func readMessage(r io.Reader) (typ byte, body []byte, err error) {
	// TODO (Q1): ReadFull 5 bytes: type + length.
	// TODO (Q2): length is big-endian and counts itself, not the type byte.
	// TODO (Q1): validate 4 <= length <= maxMessageLen BEFORE allocating.
	// TODO (Q1): ReadFull length-4 bytes of body.
	hdr := make([]byte, 5)
	_, err = io.ReadFull(r, hdr)
	if err != nil {
		return 0, nil, err
	}
	typ = hdr[0]
	length := int32(hdr[1])<<24 | int32(hdr[2])<<16 | int32(hdr[3])<<8 | int32(hdr[4])
	if length < 4 || length > maxMessageLen {
		return 0, nil, fmt.Errorf("pgclient: invalid message length %d (type %q)", length, typ)
	}
	body = make([]byte, length-4)
	_, err = io.ReadFull(r, body)
	if err != nil {
		return 0, nil, err
	}
	return typ, body, nil
}

// writeMessage writes one regular message: type byte, Int32 length, body.
func writeMessage(w io.Writer, typ byte, body []byte) error {
	// TODO (Q2): length = 4 + len(body), big-endian. Send it as ONE Write.
	length := int32(4 + len(body))
	sentBytes := make([]byte, 5 + len(body))
	sentBytes[0] = typ
	sentBytes[1] = byte(length >> 24)
	sentBytes[2] = byte(length >> 16)
	sentBytes[3] = byte(length >> 8)
	sentBytes[4] = byte(length)
	copy(sentBytes[5:], body)
	_, err := w.Write(sentBytes)
	if err != nil {
		return err
	}
	return nil	
}

// startupMessage builds the startup packet: Int32 length, Int32 version,
// then name/value pairs as null-terminated strings, then a final \0.
// No type byte (Q3).
func startupMessage(user, database string) []byte {
	// TODO (Q3): version = protocolVersion30; pairs "user", user, "database", database.
	buf := make([]byte, 4)
	buf = binary.BigEndian.AppendUint32(buf, uint32(protocolVersion30))
	buf = append(buf, []byte("user")...)
	buf = append(buf, 0)
	buf = append(buf, []byte(user)...)
	buf = append(buf, 0)
	buf = append(buf, []byte("database")...)
	buf = append(buf, 0)
	buf = append(buf, []byte(database)...)
	buf = append(buf, 0)
	buf = append(buf, 0) // final \0
	binary.BigEndian.PutUint32(buf[0:4], uint32(len(buf)))
	return buf
	
}

// ---------------------------------------------------------------------------
// Decoding message bodies
// ---------------------------------------------------------------------------

// reader is a small helper for walking through a message body.
// Every method should fail safely (return an error) if the body is too short:
// the bytes come from the network, so never trust them.
type reader struct {
	b   []byte
	err error
}

func (r *reader) int16() int16   { panic("TODO: int16") }
func (r *reader) int32() int32   { panic("TODO: int32") } // signed: DataRow uses -1 for NULL (Q5)
func (r *reader) uint32() uint32 { panic("TODO: uint32") }
func (r *reader) cstring() string {
	// TODO: read up to the next \0, and skip the \0.
	panic("TODO: cstring")
}
func (r *reader) bytes(n int) []byte { panic("TODO: bytes") }

// decodeRowDescription: Int16 count, then per column:
// name (cstring), table OID (Int32), column number (Int16), type OID (Int32),
// type size (Int16), type modifier (Int32), format code (Int16).
func decodeRowDescription(body []byte) ([]Column, error) {
	panic("TODO: decodeRowDescription")
}

// decodeDataRow: Int16 count, then per column: Int32 length (-1 = NULL), then bytes (Q5).
func decodeDataRow(body []byte) ([]sql.NullString, error) {
	panic("TODO: decodeDataRow")
}

// decodeError: a list of fields, each a type byte + cstring, ended by a \0 byte.
// Keep 'S' severity, 'C' SQLSTATE, 'M' message; skip the rest.
func decodeError(body []byte) *PgError {
	panic("TODO: decodeError")
}
