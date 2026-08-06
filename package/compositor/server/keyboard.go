package server

import (
	"log"

	"github.com/xlsft/kinu/package/compositor/proto"
	"golang.org/x/sys/unix"
)

// Key states for wl_keyboard.key.
const (
	KeyReleased = 0
	KeyPressed  = 1
)

// newKeyboard creates a wl_keyboard object and sends the initial event
// burst (keymap, repeat info).
func newKeyboard(s *Seat, c *proto.Conn, id uint32) {
	k := &Keyboard{seat: s, id: id, conn: c, version: s.version}
	c.Add(id, k)
	k.hello(s.srv.Keymap())
}

// Keyboard is a wl_keyboard object.
type Keyboard struct {
	seat    *Seat
	id      uint32
	conn    *proto.Conn
	version uint32
}

// Dispatch handles wl_keyboard requests: release (v3).
func (k *Keyboard) Dispatch(c *proto.Conn, op uint16, dec *proto.Decoder) error {
	if op == 0 && k.version >= 3 {
		c.Remove(k.id)
		return nil
	}
	c.Error(k.id, 0, "wl_keyboard: unknown opcode")
	return nil
}

// hello sends the initial event burst: keymap and repeat info.
func (k *Keyboard) hello(keymap []byte) {
	k.sendKeymap(keymap)
	if k.version >= 4 {
		// repeat_info(rate, delay): 0/0 disables repeat for now
		e := proto.NewEncoder().Int32(0).Int32(0)
		_ = k.conn.Send(k.id, 5, e)
	}
}

// sendKeymap ships the keymap text in a memfd (keymap event: format, fd,
// size). SCM_RIGHTS duplicates the fd, so our copy is closed after send.
func (k *Keyboard) sendKeymap(keymap []byte) {
	fd, err := unix.MemfdCreate("compositor-keymap", 0)
	if err != nil {
		log.Printf("server: memfd: %v", err)
		return
	}
	defer func() { _ = unix.Close(fd) }()
	if _, err := unix.Write(fd, keymap); err != nil {
		log.Printf("server: keymap write: %v", err)
		return
	}
	e := proto.NewEncoder().Uint32(KeymapFormatXkbV1).Fd(fd).Uint32(uint32(len(keymap)))
	_ = k.conn.Send(k.id, 0, e)
}

// keyboardsOf returns every wl_keyboard object owned by conn.
func keyboardsOf(conn *proto.Conn) []*Keyboard {
	var out []*Keyboard
	for _, obj := range conn.Objects() {
		if k, ok := obj.(*Keyboard); ok {
			out = append(out, k)
		}
	}
	return out
}

// KeyboardEnter moves the keyboard focus onto the surface.
func (s *Surface) KeyboardEnter(serial uint32) {
	for _, k := range keyboardsOf(s.conn) {
		e := proto.NewEncoder().Uint32(serial).Uint32(s.id).Array(nil)
		_ = k.conn.Send(k.id, 1, e)
	}
	s.mu.Lock()
	if s.enteredKb == nil {
		s.enteredKb = make(map[*Keyboard]struct{})
	}
	for _, k := range keyboardsOf(s.conn) {
		s.enteredKb[k] = struct{}{}
	}
	s.mu.Unlock()
}

// KeyboardLeave moves the keyboard focus off the surface.
func (s *Surface) KeyboardLeave(serial uint32) {
	s.mu.Lock()
	entered := s.enteredKb
	s.enteredKb = nil
	s.mu.Unlock()
	for k := range entered {
		_ = k.conn.Send(k.id, 2, proto.NewEncoder().Uint32(serial).Uint32(s.id))
	}
}

// KeyboardKey delivers a key press or release. key is the evdev scancode;
// clients add 8 to index the keymap.
func (s *Surface) KeyboardKey(serial, time, key, state uint32) {
	s.mu.Lock()
	entered := s.enteredKb
	s.mu.Unlock()
	for k := range entered {
		e := proto.NewEncoder().Uint32(serial).Uint32(time).Uint32(key).Uint32(state)
		_ = k.conn.Send(k.id, 3, e)
	}
}

// KeyboardModifiers delivers a modifier state change.
func (s *Surface) KeyboardModifiers(serial, depressed, latched, locked, group uint32) {
	s.mu.Lock()
	entered := s.enteredKb
	s.mu.Unlock()
	for k := range entered {
		e := proto.NewEncoder().
			Uint32(serial).Uint32(depressed).Uint32(latched).
			Uint32(locked).Uint32(group)
		_ = k.conn.Send(k.id, 4, e)
	}
}
