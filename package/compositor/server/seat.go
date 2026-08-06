package server

import (
	"github.com/xlsft/kinu/package/compositor/proto"
)

// Seat capabilities advertised to clients.
const (
	capPointer  = 1
	capKeyboard = 2
)

// Pointer button states.
const (
	ButtonReleased = 0
	ButtonPressed  = 1
)

// Seat is a wl_seat global.
type Seat struct {
	srv     *Server
	id      uint32
	conn    *proto.Conn
	version uint32
}

func (s *Seat) advertise() {
	// The keyboard is only offered when the server has a keymap to send.
	caps := uint32(capPointer)
	if s.srv.HasKeymap() {
		caps |= capKeyboard
	}
	_ = s.conn.Send(s.id, 0, proto.NewEncoder().Uint32(caps))
	if s.version >= 2 {
		_ = s.conn.Send(s.id, 1, proto.NewEncoder().String("seat0"))
	}
}

// Dispatch handles wl_seat requests: get_pointer, get_keyboard,
// get_touch, release.
func (s *Seat) Dispatch(c *proto.Conn, op uint16, dec *proto.Decoder) error {
	switch op {
	case 0: // get_pointer(new_id)
		id, err := dec.Uint32()
		if err != nil {
			return err
		}
		c.Add(id, &Pointer{seat: s, id: id, conn: c, version: s.version})
	case 1: // get_keyboard(new_id)
		id, err := dec.Uint32()
		if err != nil {
			return err
		}
		if s.srv.HasKeymap() {
			newKeyboard(s, c, id)
		} else {
			c.Add(id, &inert{id: id})
		}
	case 2: // get_touch — inert, not advertised
		id, err := dec.Uint32()
		if err != nil {
			return err
		}
		c.Add(id, &inert{id: id})
	case 3: // release (v5)
		c.Remove(s.id)
	default:
		c.Error(s.id, 0, "wl_seat: unknown opcode")
	}
	return nil
}

// inert is a placeholder protocol object that ignores everything except
// a destroy-style request on opcode 0.
type inert struct{ id uint32 }

func (i *inert) Dispatch(c *proto.Conn, op uint16, _ *proto.Decoder) error {
	if op == 0 {
		c.Remove(i.id)
	}
	return nil
}

// Pointer is a wl_pointer object.
type Pointer struct {
	seat    *Seat
	id      uint32
	conn    *proto.Conn
	version uint32
}

// Dispatch handles wl_pointer requests: set_cursor, release.
func (p *Pointer) Dispatch(c *proto.Conn, op uint16, dec *proto.Decoder) error {
	switch op {
	case 0: // set_cursor(serial, surface, hotspot_x, hotspot_y)
		// Client cursors are not composited yet; the host cursor stays.
		_, _ = dec.Uint32()
		_, _ = dec.Uint32()
		_, _ = dec.Int32()
		_, _ = dec.Int32()
	case 1: // release (v3)
		c.Remove(p.id)
	default:
		c.Error(p.id, 0, "wl_pointer: unknown opcode")
	}
	return nil
}

// pointersOf returns every wl_pointer object owned by conn.
func pointersOf(conn *proto.Conn) []*Pointer {
	var out []*Pointer
	for _, obj := range conn.Objects() {
		if p, ok := obj.(*Pointer); ok {
			out = append(out, p)
		}
	}
	return out
}

// PointerEnter moves the pointer focus onto the surface at surface-local
// coordinates (x, y).
func (s *Surface) PointerEnter(serial uint32, x, y float64) {
	for _, p := range pointersOf(s.conn) {
		e := proto.NewEncoder().Uint32(serial).Uint32(s.id).Fixed(x).Fixed(y)
		_ = p.conn.Send(p.id, 0, e)
	}
	s.mu.Lock()
	if s.entered == nil {
		s.entered = make(map[*Pointer]struct{})
	}
	for _, p := range pointersOf(s.conn) {
		s.entered[p] = struct{}{}
	}
	s.mu.Unlock()
}

// PointerLeave moves the pointer focus off the surface.
func (s *Surface) PointerLeave(serial uint32) {
	s.mu.Lock()
	entered := s.entered
	s.entered = nil
	s.mu.Unlock()
	for p := range entered {
		_ = p.conn.Send(p.id, 1, proto.NewEncoder().Uint32(serial).Uint32(s.id))
	}
}

// PointerMotion delivers pointer motion at surface-local (x, y).
func (s *Surface) PointerMotion(time uint32, x, y float64) {
	s.mu.Lock()
	entered := s.entered
	s.mu.Unlock()
	for p := range entered {
		e := proto.NewEncoder().Uint32(time).Fixed(x).Fixed(y)
		_ = p.conn.Send(p.id, 2, e)
		p.sendFrame()
	}
}

// PointerButton delivers a pointer button press or release.
func (s *Surface) PointerButton(serial, time, button, state uint32) {
	s.mu.Lock()
	entered := s.entered
	s.mu.Unlock()
	for p := range entered {
		e := proto.NewEncoder().Uint32(serial).Uint32(time).Uint32(button).Uint32(state)
		_ = p.conn.Send(p.id, 3, e)
		p.sendFrame()
	}
}

// PointerAxis delivers scroll axis motion (value in surface coordinates).
func (s *Surface) PointerAxis(time, axis uint32, value float64, discrete int32) {
	s.mu.Lock()
	entered := s.entered
	s.mu.Unlock()
	for p := range entered {
		e := proto.NewEncoder().Uint32(time).Uint32(axis).Fixed(value)
		_ = p.conn.Send(p.id, 4, e)
		if p.version >= 5 {
			_ = p.conn.Send(p.id, 6, proto.NewEncoder().Uint32(0)) // axis_source: wheel
			if discrete != 0 {
				e := proto.NewEncoder().Uint32(axis).Int32(discrete)
				_ = p.conn.Send(p.id, 8, e) // axis_discrete
			}
		}
		p.sendFrame()
	}
}

func (p *Pointer) sendFrame() {
	if p.version >= 5 {
		_ = p.conn.Send(p.id, 5, nil) // frame
	}
}
