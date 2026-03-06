package proto

import (
	"encoding/binary"
	"io"
)

const ProtocolID = "/s2h/1.0.0"

// Frame types.
const (
	TypeAuth     byte = 0x01 // client -> server: JSON auth payload
	TypeAuthOK   byte = 0x02 // server -> client: auth accepted (empty payload)
	TypeAuthFail byte = 0x03 // server -> client: auth rejected (error string payload)
	TypeData     byte = 0x04 // bidirectional: raw terminal data
	TypeResize   byte = 0x05 // client -> server: 4 bytes (uint16 cols, uint16 rows)
)

// WriteFrame writes a length-prefixed frame.
// Format: [type:1][length:4][payload:length]
func WriteFrame(w io.Writer, typ byte, payload []byte) error {
	header := make([]byte, 5)
	header[0] = typ
	binary.BigEndian.PutUint32(header[1:], uint32(len(payload)))
	if _, err := w.Write(header); err != nil {
		return err
	}
	if len(payload) > 0 {
		_, err := w.Write(payload)
		return err
	}
	return nil
}

// ReadFrame reads one frame from r.
func ReadFrame(r io.Reader) (typ byte, payload []byte, err error) {
	header := make([]byte, 5)
	if _, err = io.ReadFull(r, header); err != nil {
		return
	}
	typ = header[0]
	length := binary.BigEndian.Uint32(header[1:])
	if length == 0 {
		return
	}
	payload = make([]byte, length)
	_, err = io.ReadFull(r, payload)
	return
}

// ResizePayload encodes a terminal resize event.
func ResizePayload(cols, rows uint16) []byte {
	b := make([]byte, 4)
	binary.BigEndian.PutUint16(b[0:], cols)
	binary.BigEndian.PutUint16(b[2:], rows)
	return b
}

// ParseResize decodes a resize payload.
func ParseResize(payload []byte) (cols, rows uint16) {
	if len(payload) < 4 {
		return 80, 24
	}
	cols = binary.BigEndian.Uint16(payload[0:])
	rows = binary.BigEndian.Uint16(payload[2:])
	return
}
