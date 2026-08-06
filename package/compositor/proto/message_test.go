package proto

import (
	"bytes"
	"testing"
)

// roundTrip encodes args as an event and decodes them back from the
// message body.
func roundTrip(t *testing.T, build func(e *Encoder), fds []int) *Decoder {
	t.Helper()
	e := NewEncoder()
	build(e)
	data, gotFds := e.build(7, 3)

	if len(data) < 8 {
		t.Fatalf("message too short: %d bytes", len(data))
	}
	if id := le32(data[0:]); id != 7 {
		t.Fatalf("object id = %d, want 7", id)
	}
	size := int(le32(data[4:]) >> 16)
	if size != len(data) {
		t.Fatalf("size field = %d, want %d", size, len(data))
	}
	if op := uint16(le32(data[4:]) & 0xffff); op != 3 {
		t.Fatalf("opcode = %d, want 3", op)
	}
	if len(gotFds) != len(fds) {
		t.Fatalf("fds = %v, want %v", gotFds, fds)
	}
	return NewDecoder(data[8:], gotFds)
}

func TestCodecScalars(t *testing.T) {
	d := roundTrip(t, func(e *Encoder) {
		e.Uint32(0xdeadbeef).Int32(-123).Fixed(1.5).Fixed(-2.25)
	}, nil)

	if v, err := d.Uint32(); err != nil || v != 0xdeadbeef {
		t.Fatalf("uint32 = %#x, %v", v, err)
	}
	if v, err := d.Int32(); err != nil || v != -123 {
		t.Fatalf("int32 = %d, %v", v, err)
	}
	if v, err := d.Fixed(); err != nil || v != 1.5 {
		t.Fatalf("fixed = %v, %v", v, err)
	}
	if v, err := d.Fixed(); err != nil || v != -2.25 {
		t.Fatalf("fixed = %v, %v", v, err)
	}
	if d.Remaining() != 0 {
		t.Fatalf("%d undecoded bytes left", d.Remaining())
	}
}

func TestCodecStringArray(t *testing.T) {
	d := roundTrip(t, func(e *Encoder) {
		e.String("wl_compositor").String("").Array([]byte{1, 2, 3, 4, 5})
	}, nil)

	if v, err := d.String(); err != nil || v != "wl_compositor" {
		t.Fatalf("string = %q, %v", v, err)
	}
	if v, err := d.String(); err != nil || v != "" {
		t.Fatalf("string = %q, %v", v, err)
	}
	v, err := d.Array()
	if err != nil || !bytes.Equal(v, []byte{1, 2, 3, 4, 5}) {
		t.Fatalf("array = %v, %v", v, err)
	}
	if d.Remaining() != 0 {
		t.Fatalf("%d undecoded bytes left", d.Remaining())
	}
}

func TestCodecFds(t *testing.T) {
	d := roundTrip(t, func(e *Encoder) {
		e.Uint32(1).Fd(10).Uint32(2).Fd(20)
	}, []int{10, 20})

	for _, want := range []uint32{1, 2} {
		if v, err := d.Uint32(); err != nil || v != want {
			t.Fatalf("uint32 = %d, %v", v, err)
		}
		fd, err := d.Fd()
		if err != nil {
			t.Fatal(err)
		}
		if fd != []int{10, 20}[want-1] {
			t.Fatalf("fd = %d", fd)
		}
	}
}

// recorder is a test Object that records dispatches.
type recorder struct {
	ops  []uint16
	body []byte
	fds  []int
}

func (r *recorder) Dispatch(_ *Conn, op uint16, d *Decoder) error {
	r.ops = append(r.ops, op)
	body := make([]byte, d.Remaining())
	copy(body, d.buf[d.pos:])
	r.body = append(r.body, body...)
	for {
		fd, err := d.Fd()
		if err != nil {
			break
		}
		r.fds = append(r.fds, fd)
	}
	return nil
}

func encodeMsg(id uint32, op uint16, body []byte) []byte {
	e := &Encoder{buf: body}
	data, _ := e.build(id, op)
	return data
}

func TestDrainFraming(t *testing.T) {
	c := newConn(nil)
	rec := &recorder{}
	c.Add(42, rec)

	m1 := encodeMsg(42, 1, nil)
	m2 := encodeMsg(42, 2, NewEncoder().Uint32(99).buf)

	// A partial message is not dispatched.
	rest, fds, err := c.drain(m1[:5], nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.ops) != 0 || len(rest) != 5 || len(fds) != 0 {
		t.Fatalf("partial: ops=%v rest=%d", rec.ops, len(rest))
	}

	// Complete it and append a second message: both dispatch.
	buf := append(rest, m1[5:]...)
	buf = append(buf, m2...)
	rest, _, err = c.drain(buf, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rest) != 0 {
		t.Fatalf("%d bytes left", len(rest))
	}
	if len(rec.ops) != 2 || rec.ops[0] != 1 || rec.ops[1] != 2 {
		t.Fatalf("ops = %v", rec.ops)
	}
	if le32(rec.body) != 99 {
		t.Fatalf("body = %d, want 99", le32(rec.body))
	}
}

func TestDrainUnknownObject(t *testing.T) {
	c := newConn(nil)
	// No object registered: the message is skipped, framing survives.
	m1 := encodeMsg(77, 0, nil)
	m2 := encodeMsg(78, 0, nil)
	rest, _, err := c.drain(append(m1, m2...), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rest) != 0 {
		t.Fatalf("%d bytes left", len(rest))
	}
}

func TestDrainFdSplit(t *testing.T) {
	c := newConn(nil)
	rec := &recorder{}
	c.Add(1, rec)

	// Two messages share one ancillary fd list; each decoder consumes
	// its own fds in order.
	m := encodeMsg(1, 0, nil)
	_, _, err := c.drain(append(m, m...), []int{100, 200})
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.fds) != 2 || rec.fds[0] != 100 || rec.fds[1] != 200 {
		t.Fatalf("fds = %v", rec.fds)
	}
}
