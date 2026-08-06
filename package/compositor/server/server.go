// Package server implements the server side of the Wayland protocol a
// compositor speaks to its clients: the core globals (wl_display,
// wl_registry, wl_compositor, wl_shm, wl_surface, wl_seat, wl_output)
// and xdg-shell window management.
package server

import (
	"sync"
	"sync/atomic"

	"github.com/xlsft/kinu/package/compositor/proto"
)

// Server listens for Wayland clients and tracks their protocol objects.
type Server struct {
	ln *proto.Listener

	mu     sync.Mutex
	conns  map[*proto.Conn]struct{}
	keymap []byte // XKB keymap for wl_keyboard, nil until SetKeymap

	serial atomic.Uint32

	outW atomic.Int32
	outH atomic.Int32

	// Hooks is how the compositor core observes protocol-side changes.
	// All hooks run on client connection goroutines; implementations must
	// synchronize their own state.
	Hooks Hooks
}

// Hooks are callbacks into the compositor core. Any of them may be nil.
type Hooks struct {
	// Commit fires after a wl_surface.commit applied new state.
	Commit func(s *Surface)
	// SurfaceGone fires when a surface is destroyed or its client died.
	SurfaceGone func(s *Surface)
	// NewToplevel fires when an xdg_toplevel is created.
	NewToplevel func(t *Toplevel)
	// ToplevelGone fires when an xdg_toplevel is destroyed.
	ToplevelGone func(t *Toplevel)
	// TitleChanged fires when a toplevel title or app_id changes.
	TitleChanged func(t *Toplevel)
	// Move requests an interactive move for the toplevel.
	Move func(t *Toplevel)
	// Resize requests an interactive resize with the given edge mask.
	Resize func(t *Toplevel, edges uint32)
	// NewPopup fires when an xdg_popup is created.
	NewPopup func(p *Popup)
	// PopupGone fires when an xdg_popup is destroyed.
	PopupGone func(p *Popup)
}

// Listen binds the first free wayland-N socket and returns the server.
func Listen(startAt int) (*Server, error) {
	s := &Server{conns: make(map[*proto.Conn]struct{})}
	ln, err := proto.Listen(startAt, s.onConnect)
	if err != nil {
		return nil, err
	}
	s.ln = ln
	return s, nil
}

// SocketName returns the bound socket name (e.g. "wayland-2") for clients
// to use as WAYLAND_DISPLAY.
func (s *Server) SocketName() string { return s.ln.Name() }

// Serial returns the next event serial number.
func (s *Server) Serial() uint32 { return s.serial.Add(1) }

// SetOutputSize records the compositor screen size advertised through
// wl_output.
func (s *Server) SetOutputSize(w, h int32) {
	s.outW.Store(w)
	s.outH.Store(h)
}

// OutputSize returns the compositor screen size set with SetOutputSize.
func (s *Server) OutputSize() (int32, int32) {
	return s.outW.Load(), s.outH.Load()
}

// Close stops listening for new clients.
func (s *Server) Close() error { return s.ln.Close() }

// SetKeymap installs the XKB keymap (text format) sent to wl_keyboard
// objects. Call it before clients connect.
func (s *Server) SetKeymap(data []byte) {
	s.mu.Lock()
	s.keymap = data
	s.mu.Unlock()
}

// HasKeymap reports whether a keymap was installed with SetKeymap. The
// keyboard capability is only advertised when one exists.
func (s *Server) HasKeymap() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.keymap != nil
}

// Keymap returns the keymap installed with SetKeymap, or nil.
func (s *Server) Keymap() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.keymap
}

func (s *Server) onConnect(c *proto.Conn) {
	c.Add(proto.DisplayID, &Display{srv: s})
	c.OnClose = s.onClose
	s.mu.Lock()
	s.conns[c] = struct{}{}
	s.mu.Unlock()
}

func (s *Server) onClose(c *proto.Conn) {
	// Tear down surfaces and window roles whose client vanished, so the
	// compositor can unmap their windows.
	for _, obj := range c.Objects() {
		switch o := obj.(type) {
		case *Surface:
			o.gone()
		case *Toplevel:
			o.gone()
		case *Popup:
			o.gone()
		}
	}
	s.mu.Lock()
	delete(s.conns, c)
	s.mu.Unlock()
}
