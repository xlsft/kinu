// Package proto implements the Wayland wire protocol: message
// encoding/decoding, unix socket transport with fd passing, and the
// per-connection object model a compositor needs to talk to clients.
package proto

import (
	"encoding/binary"
	"fmt"
	"math"
)

// MaxMessageSize is the largest wire message accepted from a client.
const MaxMessageSize = 64 * 1024

// Decoder decodes request arguments from a message body. File descriptor
// arguments consume no space in the body; they are pulled in order from
// the ancillary fd list received alongside the message.
type Decoder struct {
	buf   []byte
	pos   int
	fds   []int
	fdPos int
}

// NewDecoder returns a Decoder over a message body (header excluded).
func NewDecoder(buf []byte, fds []int) *Decoder {
	return &Decoder{buf: buf, fds: fds}
}

// Err reports a decoding failure.
func (d *Decoder) Err(what string) error {
	return fmt.Errorf("proto: cannot decode %s at offset %d", what, d.pos)
}

func (d *Decoder) word() (uint32, error) {
	if d.pos+4 > len(d.buf) {
		return 0, d.Err("uint32")
	}
	v := binary.LittleEndian.Uint32(d.buf[d.pos:])
	d.pos += 4
	return v, nil
}

// Uint32 decodes a uint or new_id argument.
func (d *Decoder) Uint32() (uint32, error) { return d.word() }

// Int32 decodes an int argument.
func (d *Decoder) Int32() (int32, error) {
	v, err := d.word()
	return int32(v), err
}

// Fixed decodes a 24.8 fixed point argument.
func (d *Decoder) Fixed() (float64, error) {
	v, err := d.Int32()
	return float64(v) / 256.0, err
}

// String decodes a NUL-terminated, 4-byte aligned string argument.
func (d *Decoder) String() (string, error) {
	n, err := d.word()
	if err != nil {
		return "", err
	}
	if n == 0 || d.pos+int(n) > len(d.buf) {
		return "", d.Err("string")
	}
	b := d.buf[d.pos : d.pos+int(n)]
	d.pos += int(align4(n))
	if b[n-1] != 0 {
		return "", d.Err("string NUL")
	}
	return string(b[:n-1]), nil
}

// Array decodes a 4-byte aligned byte array argument.
func (d *Decoder) Array() ([]byte, error) {
	n, err := d.word()
	if err != nil {
		return nil, err
	}
	if d.pos+int(n) > len(d.buf) {
		return nil, d.Err("array")
	}
	b := d.buf[d.pos : d.pos+int(n)]
	d.pos += int(align4(n))
	return b, nil
}

// Fd decodes a file descriptor argument from the ancillary fd list.
func (d *Decoder) Fd() (int, error) {
	if d.fdPos >= len(d.fds) {
		return -1, d.Err("fd")
	}
	fd := d.fds[d.fdPos]
	d.fdPos++
	return fd, nil
}

// Remaining returns the number of undecoded bytes left in the body.
func (d *Decoder) Remaining() int { return len(d.buf) - d.pos }

func align4(n uint32) uint32 { return (n + 3) &^ 3 }

// Encoder builds event message bodies. File descriptors added with Fd are
// sent out-of-band in message order.
type Encoder struct {
	buf []byte
	fds []int
}

// NewEncoder returns an empty Encoder.
func NewEncoder() *Encoder { return &Encoder{} }

// Uint32 appends a uint, object or new_id argument.
func (e *Encoder) Uint32(v uint32) *Encoder {
	e.buf = binary.LittleEndian.AppendUint32(e.buf, v)
	return e
}

// Int32 appends an int argument.
func (e *Encoder) Int32(v int32) *Encoder { return e.Uint32(uint32(v)) }

// Fixed appends a 24.8 fixed point argument.
func (e *Encoder) Fixed(v float64) *Encoder {
	return e.Int32(int32(math.Round(v * 256.0)))
}

// String appends a NUL-terminated, aligned string argument.
func (e *Encoder) String(s string) *Encoder {
	n := uint32(len(s) + 1)
	e.Uint32(n)
	e.buf = append(e.buf, s...)
	e.buf = append(e.buf, 0)
	e.pad()
	return e
}

// Array appends an aligned byte array argument.
func (e *Encoder) Array(b []byte) *Encoder {
	e.Uint32(uint32(len(b)))
	e.buf = append(e.buf, b...)
	e.pad()
	return e
}

// Fd appends a file descriptor argument (sent out-of-band).
func (e *Encoder) Fd(fd int) *Encoder {
	e.fds = append(e.fds, fd)
	return e
}

func (e *Encoder) pad() {
	for len(e.buf)%4 != 0 {
		e.buf = append(e.buf, 0)
	}
}

// build wraps the body in a message header for (objectID, opcode) and
// returns the wire bytes and the ancillary fds.
func (e *Encoder) build(objectID uint32, opcode uint16) ([]byte, []int) {
	size := uint32(8 + len(e.buf))
	out := make([]byte, 0, size)
	out = binary.LittleEndian.AppendUint32(out, objectID)
	out = binary.LittleEndian.AppendUint32(out, size<<16|uint32(opcode))
	out = append(out, e.buf...)
	return out, e.fds
}
