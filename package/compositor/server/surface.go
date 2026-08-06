package server

import (
	"sync"

	"github.com/xlsft/kinu/package/compositor/proto"
)

// Compositor is the wl_compositor global.
type Compositor struct {
	srv *Server
}

// Dispatch handles wl_compositor requests: create_surface, create_region.
func (cp *Compositor) Dispatch(c *proto.Conn, op uint16, dec *proto.Decoder) error {
	id, err := dec.Uint32()
	if err != nil {
		return err
	}
	switch op {
	case 0: // create_surface
		c.Add(id, &Surface{srv: cp.srv, id: id, conn: c, scale: 1, pScale: 1})
	case 1: // create_region
		c.Add(id, &Region{id: id})
	default:
		c.Error(id, 0, "wl_compositor: unknown opcode")
	}
	return nil
}

// Rect is an integer rectangle.
type Rect struct {
	X, Y, W, H int32
}

// Contains reports whether point (x, y) lies inside the rectangle.
func (r Rect) Contains(x, y int32) bool {
	return x >= r.X && y >= r.Y && x < r.X+r.W && y < r.Y+r.H
}

// Region is a wl_region.
type Region struct {
	id    uint32
	Rects []Rect
}

// Dispatch handles wl_region requests: destroy, add, subtract.
func (rg *Region) Dispatch(c *proto.Conn, op uint16, dec *proto.Decoder) error {
	switch op {
	case 0: // destroy
		c.Remove(rg.id)
		return nil
	case 1: // add(x, y, w, h)
	case 2: // subtract(x, y, w, h) — unsupported, treated as add
	default:
		c.Error(rg.id, 0, "wl_region: unknown opcode")
		return nil
	}
	x, err := dec.Int32()
	if err != nil {
		return err
	}
	y, err := dec.Int32()
	if err != nil {
		return err
	}
	w, err := dec.Int32()
	if err != nil {
		return err
	}
	h, err := dec.Int32()
	if err != nil {
		return err
	}
	rg.Rects = append(rg.Rects, Rect{x, y, w, h})
	return nil
}

// Surface is a wl_surface with double-buffered state.
type Surface struct {
	srv  *Server
	id   uint32
	conn *proto.Conn

	mu sync.Mutex

	// current state
	buf       *Buffer
	attachX   int32
	attachY   int32
	scale     int32
	transform uint32
	input     *Region // nil means the whole surface

	frames       []*Callback // frame callbacks to fire on next render
	awaitRelease []*Buffer   // replaced buffers pending release

	// pending state
	pAttached bool
	pBuf      *Buffer
	pX, pY    int32
	pScale    int32
	pTrans    uint32
	pInput    *Region
	pInputSet bool
	pFrames   []*Callback

	entered   map[*Pointer]struct{}  // pointers currently inside
	enteredKb map[*Keyboard]struct{} // keyboards currently focused
}

// wl_surface request opcodes.
const (
	surfDestroy = iota
	surfAttach
	surfDamage
	surfFrame
	surfSetOpaqueRegion
	surfSetInputRegion
	surfCommit
	surfSetBufferTransform
	surfSetBufferScale
	surfDamageBuffer
	surfOffset
)

// Dispatch handles wl_surface requests.
func (s *Surface) Dispatch(c *proto.Conn, op uint16, dec *proto.Decoder) error {
	switch op {
	case surfDestroy:
		s.teardown()
		c.Remove(s.id)
	case surfAttach:
		bufID, err := dec.Uint32()
		if err != nil {
			return err
		}
		x, err := dec.Int32()
		if err != nil {
			return err
		}
		y, err := dec.Int32()
		if err != nil {
			return err
		}
		var buf *Buffer
		if bufID != 0 {
			b, ok := c.Get(bufID).(*Buffer)
			if !ok {
				c.Error(s.id, 0, "wl_surface.attach: not a buffer")
				return nil
			}
			buf = b
		}
		s.mu.Lock()
		s.pAttached = true
		s.pBuf = buf
		s.pX, s.pY = x, y
		s.mu.Unlock()
	case surfDamage, surfDamageBuffer:
		// Damage is advisory; the compositor repaints whole surfaces.
		_, _ = dec.Int32()
		_, _ = dec.Int32()
		_, _ = dec.Int32()
		_, _ = dec.Int32()
	case surfFrame:
		id, err := dec.Uint32()
		if err != nil {
			return err
		}
		cb := &Callback{id: id, conn: c}
		c.Add(id, cb)
		s.mu.Lock()
		s.pFrames = append(s.pFrames, cb)
		s.mu.Unlock()
	case surfSetOpaqueRegion:
		// Opaque regions are an optimization hint; ignored.
		_, _ = dec.Uint32()
	case surfSetInputRegion:
		id, err := dec.Uint32()
		if err != nil {
			return err
		}
		var rg *Region
		if id != 0 {
			r, ok := c.Get(id).(*Region)
			if !ok {
				c.Error(s.id, 0, "wl_surface.set_input_region: not a region")
				return nil
			}
			rg = r
		}
		s.mu.Lock()
		s.pInput, s.pInputSet = rg, true
		s.mu.Unlock()
	case surfCommit:
		s.commit()
	case surfSetBufferTransform:
		t, err := dec.Uint32()
		if err != nil {
			return err
		}
		s.mu.Lock()
		s.pTrans = t
		s.mu.Unlock()
	case surfSetBufferScale:
		sc, err := dec.Int32()
		if err != nil {
			return err
		}
		s.mu.Lock()
		s.pScale = sc
		s.mu.Unlock()
	case surfOffset:
		x, err := dec.Int32()
		if err != nil {
			return err
		}
		y, err := dec.Int32()
		if err != nil {
			return err
		}
		s.mu.Lock()
		s.pX, s.pY = x, y
		s.mu.Unlock()
	default:
		c.Error(s.id, 0, "wl_surface: unknown opcode")
	}
	return nil
}

// commit applies pending state, then notifies the compositor core.
func (s *Surface) commit() {
	s.mu.Lock()
	if s.pAttached {
		if s.buf != nil && s.buf != s.pBuf {
			s.awaitRelease = append(s.awaitRelease, s.buf)
		}
		if s.pBuf != nil {
			s.pBuf.pool.Ref()
		}
		s.buf = s.pBuf
		s.attachX, s.attachY = s.pX, s.pY
		s.pAttached = false
		s.pBuf = nil
	}
	if s.pInputSet {
		s.input = s.pInput
		s.pInputSet = false
	}
	s.scale, s.transform = s.pScale, s.pTrans
	s.frames = append(s.frames, s.pFrames...)
	s.pFrames = nil
	hook := s.srv.Hooks.Commit
	s.mu.Unlock()

	if hook != nil {
		hook(s)
	}
}

// teardown releases all buffer references held by the surface.
func (s *Surface) teardown() {
	s.mu.Lock()
	if s.buf != nil {
		s.buf.pool.Unref()
		s.buf = nil
	}
	for _, b := range s.awaitRelease {
		b.pool.Unref()
	}
	s.awaitRelease = nil
	s.frames = nil
	hook := s.srv.Hooks.SurfaceGone
	s.mu.Unlock()

	if hook != nil {
		hook(s)
	}
}

// gone is teardown for a vanished client connection.
func (s *Surface) gone() { s.teardown() }

// ID returns the surface's object id.
func (s *Surface) ID() uint32 { return s.id }

// Mapped reports whether the surface currently has a buffer attached.
func (s *Surface) Mapped() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf != nil
}

// Buffer returns the currently displayed buffer, or nil.
func (s *Surface) Buffer() *Buffer {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf
}

// Size returns the surface size in compositor coordinates.
func (s *Surface) Size() (int32, int32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.buf == nil {
		return 0, 0
	}
	sc := s.scale
	if sc <= 0 {
		sc = 1
	}
	return s.buf.Width / sc, s.buf.Height / sc
}

// AttachOffset returns the offset of the current attach.
func (s *Surface) AttachOffset() (int32, int32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.attachX, s.attachY
}

// InputHit reports whether surface-local point (x, y) accepts input.
func (s *Surface) InputHit(x, y int32) bool {
	s.mu.Lock()
	rg := s.input
	s.mu.Unlock()
	if rg == nil {
		return true
	}
	for _, r := range rg.Rects {
		if r.Contains(x, y) {
			return true
		}
	}
	return false
}

// Rendered is called by the compositor core after the surface's current
// buffer was composited. It releases replaced buffers first and only
// then completes frame callbacks, so a client repainting synchronously
// on frame done already has a free buffer.
func (s *Surface) Rendered(time uint32) {
	s.mu.Lock()
	frames := s.frames
	s.frames = nil
	release := s.awaitRelease
	s.awaitRelease = nil
	s.mu.Unlock()

	for _, b := range release {
		b.Release()
		b.pool.Unref()
	}
	for _, cb := range frames {
		cb.Done(time)
	}
}
