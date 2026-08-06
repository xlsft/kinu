package proto

import (
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"sync"

	"golang.org/x/sys/unix"
)

// Object is a Wayland protocol object living on a client connection.
// Dispatch handles an incoming request; opcode is the request index and d
// decodes its arguments.
type Object interface {
	Dispatch(c *Conn, opcode uint16, d *Decoder) error
}

// DisplayID is the object id of wl_display on every connection.
const DisplayID = 1

// Conn is a single client connection with its object registry.
type Conn struct {
	sock *net.UnixConn

	mu      sync.Mutex // guards writes and the object map
	objects map[uint32]Object

	// OnClose is invoked once when the connection terminates, after all
	// objects were removed. The server uses it to tear down client state.
	OnClose func(c *Conn)

	closed sync.Once
}

func newConn(sock *net.UnixConn) *Conn {
	return &Conn{sock: sock, objects: make(map[uint32]Object)}
}

// Add registers obj under id on this connection.
func (c *Conn) Add(id uint32, obj Object) {
	c.mu.Lock()
	c.objects[id] = obj
	c.mu.Unlock()
}

// Get returns the object registered under id, or nil.
func (c *Conn) Get(id uint32) Object {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.objects[id]
}

// Remove deletes the object registered under id.
func (c *Conn) Remove(id uint32) {
	c.mu.Lock()
	delete(c.objects, id)
	c.mu.Unlock()
}

// Objects returns a snapshot of all live object ids and objects.
func (c *Conn) Objects() map[uint32]Object {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[uint32]Object, len(c.objects))
	for id, o := range c.objects {
		out[id] = o
	}
	return out
}

// Send posts an event on object id with the given opcode. The encoder holds
// the event arguments; it may be nil for argument-less events.
func (c *Conn) Send(id uint32, opcode uint16, e *Encoder) error {
	if e == nil {
		e = NewEncoder()
	}
	data, fds := e.build(id, opcode)

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sock == nil {
		return errors.New("proto: write on closed connection")
	}
	var oob []byte
	if len(fds) > 0 {
		oob = unix.UnixRights(fds...)
	}
	for len(data) > 0 {
		n, _, err := c.sock.WriteMsgUnix(data, oob, nil)
		if err != nil {
			return err
		}
		data = data[n:]
		oob = nil
	}
	return nil
}

// Error posts a wl_display.error event (objectID=DisplayID, opcode=0) and
// logs it. It does not terminate the connection.
func (c *Conn) Error(objectID uint32, code uint32, msg string) {
	log.Printf("proto: client error on object %d code %d: %s", objectID, code, msg)
	e := NewEncoder().Uint32(objectID).Uint32(code).String(msg)
	_ = c.Send(DisplayID, 0, e)
}

// Close shuts the connection down, running OnClose exactly once.
func (c *Conn) Close() {
	c.closed.Do(func() {
		c.mu.Lock()
		sock := c.sock
		c.sock = nil
		c.mu.Unlock()
		if sock != nil {
			_ = sock.Close()
		}
		if c.OnClose != nil {
			c.OnClose(c)
		}
	})
}

// Serve runs the read/dispatch loop until the connection breaks.
func (c *Conn) Serve() {
	defer c.Close()

	buf := make([]byte, 0, 16384)
	tmp := make([]byte, 16384)
	oob := make([]byte, 256)

	for {
		n, oobn, _, _, err := c.sock.ReadMsgUnix(tmp, oob)
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
				log.Printf("proto: read: %v", err)
			}
			return
		}

		var fds []int
		if oobn > 0 {
			fds = parseRights(oob[:oobn])
		}
		buf = append(buf, tmp[:n]...)

		var errDispatch error
		buf, fds, errDispatch = c.drain(buf, fds)
		if errDispatch != nil {
			log.Printf("proto: dispatch: %v", errDispatch)
			return
		}
	}
}

// drain parses and dispatches every complete message in buf, returning the
// leftover bytes and unconsumed fds.
func (c *Conn) drain(buf []byte, fds []int) ([]byte, []int, error) {
	for len(buf) >= 8 {
		id := le32(buf[0:])
		size := int(le32(buf[4:]) >> 16)
		op := uint16(le32(buf[4:]) & 0xffff)
		if size < 8 || size > MaxMessageSize {
			return buf, fds, fmt.Errorf("invalid message size %d", size)
		}
		if len(buf) < size {
			break
		}

		body := buf[8:size]
		d := NewDecoder(body, fds)
		obj := c.Get(id)
		if obj == nil {
			c.Error(id, 0, "no such object")
		} else if err := obj.Dispatch(c, op, d); err != nil {
			return buf, fds, fmt.Errorf("object %d opcode %d: %w", id, op, err)
		}
		// Fds consumed by the decoder were claimed by the handler; close
		// any that arrived with this message but were never decoded.
		fds = append([]int(nil), fds[d.fdPos:]...)

		buf = buf[size:]
	}
	return buf, fds, nil
}

func parseRights(oob []byte) []int {
	msgs, err := unix.ParseSocketControlMessage(oob)
	if err != nil {
		return nil
	}
	var fds []int
	for _, m := range msgs {
		got, err := unix.ParseUnixRights(&m)
		if err != nil {
			continue
		}
		fds = append(fds, got...)
	}
	return fds
}

func le32(b []byte) uint32 {
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24
}
