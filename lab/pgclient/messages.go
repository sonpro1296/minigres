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
	sentBytes := make([]byte, 5+len(body))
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

func (r *reader) int16() int16 {
	if r.err != nil {
		return 0
	}
	if len(r.b) < 2 {
		r.err = fmt.Errorf("pgclient: int16: not enough bytes")
		return 0
	}
	v := int16(binary.BigEndian.Uint16(r.b[:2]))
	r.b = r.b[2:]
	return v
}
func (r *reader) int32() int32 {
	if r.err != nil {
		return 0
	}
	if len(r.b) < 4 {
		r.err = fmt.Errorf("pgclient: int32: not enough bytes")
		return 0
	}
	v := int32(binary.BigEndian.Uint32(r.b[:4]))
	r.b = r.b[4:]
	return v
} // signed: DataRow uses -1 for NULL (Q5)
func (r *reader) uint32() uint32 {
	if r.err != nil {
		return 0
	}
	if len(r.b) < 4 {
		r.err = fmt.Errorf("pgclient: int32: not enough bytes")
		return 0
	}
	v := binary.BigEndian.Uint32(r.b[:4])
	r.b = r.b[4:]
	return v
}
func (r *reader) cstring() string {
	// TODO: read up to the next \0, and skip the \0.
	for i := 0; i < len(r.b); i++ {
		if r.b[i] == 0 {
			s := string(r.b[:i])
			r.b = r.b[i+1:]
			return s
		}
	}
	r.err = fmt.Errorf("pgclient: cstring not null-terminated")
	return ""
}
func (r *reader) bytes(n int) []byte {
	if r.err != nil {
		return nil
	}
	if n < 0 || len(r.b) < n {
		r.err = fmt.Errorf("pgclient: bytes: not enough bytes")
		return nil
	}
	v := r.b[:n]
	r.b = r.b[n:]
	return v
}

// decodeRowDescription: Int16 count, then per column:
// name (cstring), table OID (Int32), column number (Int16), type OID (Int32),
// type size (Int16), type modifier (Int32), format code (Int16).
func decodeRowDescription(body []byte) ([]Column, error) {
	// panic("TODO: decodeRowDescription")
	r := &reader{b: body}
	numFields := r.int16()
	if numFields < 0 {
		return nil, fmt.Errorf("bad RowDescription: negative field count %d", numFields)
	}
	if r.err != nil {
		return nil, fmt.Errorf("bad RowDescription: %w", r.err)
	}
	cols := make([]Column, numFields)
	for i := 0; i < int(numFields); i++ {
		cols[i].Name = r.cstring()
		r.uint32() // TableOID
		r.int16()  // ColumnNumber
		cols[i].TypeOID = r.uint32()
		r.int16() // TypeSize
		r.int32() // TypeModifier
		r.int16() // FormatCode
		if r.err != nil {
			return nil, fmt.Errorf("bad RowDescription: %w", r.err)
		}
	}
	if len(r.b) != 0 {
		return nil, fmt.Errorf("bad RowDescription: %d extra bytes", len(r.b))
	}
	return cols, nil

}

// decodeDataRow: Int16 count, then per column: Int32 length (-1 = NULL), then bytes (Q5).
func decodeDataRow(body []byte) ([]sql.NullString, error) {
	r := &reader{b: body}
	numCols := r.int16()
	if numCols < 0 {
		return nil, fmt.Errorf("bad DataRow: negative column count %d", numCols)
	}
	if r.err != nil {
		return nil, fmt.Errorf("bad DataRow: %w", r.err)
	}
	row := make([]sql.NullString, numCols)
	for i := 0; i < int(numCols); i++ {
		length := r.int32()
		if r.err != nil {
			return nil, fmt.Errorf("bad DataRow: %w", r.err)
		}
		if length == -1 {
			row[i] = sql.NullString{Valid: false}
		} else {
			data := r.bytes(int(length))
			if r.err != nil {
				return nil, fmt.Errorf("bad DataRow: %w", r.err)
			}
			row[i] = sql.NullString{String: string(data), Valid: true}
		}
	}
	if len(r.b) != 0 {
		return nil, fmt.Errorf("bad DataRow: %d extra bytes", len(r.b))
	}
	return row, nil
}

// decodeError: a list of fields, each a type byte + cstring, ended by a \0 byte.
// Keep 'S' severity, 'C' SQLSTATE, 'M' message; skip the rest.
func decodeError(body []byte) *PgError {
	r := &reader{b: body}
	var pgErr PgError
	for {
		typ := r.bytes(1)
		if r.err != nil || typ[0] == 0 {
			break
		}
		value := r.cstring()
		switch typ[0] {
		case 'S':
			pgErr.Severity = value
		case 'C':
			pgErr.Code = value
		case 'M':
			pgErr.Message = value
		}
	}
	return &pgErr
}
