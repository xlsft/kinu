package server

import (
	"sync"
	"sync/atomic"

	"github.com/xlsft/kinu/package/compositor/proto"
)

// xdg_toplevel resize edge masks (from xdg-shell).
const (
	EdgeNone        = 0
	EdgeTop         = 1
	EdgeBottom      = 2
	EdgeLeft        = 4
	EdgeTopLeft     = 5
	EdgeBottomLeft  = 6
	EdgeTopRight    = 7
	EdgeBottomRight = 8
	EdgeRight       = 9
)

// WmBase is the xdg_wm_base global.
type WmBase struct {
	srv     *Server
	id      uint32
	conn    *proto.Conn
	version uint32
}

// Dispatch handles xdg_wm_base requests: destroy, create_positioner,
// get_xdg_surface, pong.
func (w *WmBase) Dispatch(c *proto.Conn, op uint16, dec *proto.Decoder) error {
	switch op {
	case 0: // destroy
		c.Remove(w.id)
	case 1: // create_positioner(new_id)
		id, err := dec.Uint32()
		if err != nil {
			return err
		}
		c.Add(id, &Positioner{id: id})
	case 2: // get_xdg_surface(new_id, surface)
		id, err := dec.Uint32()
		if err != nil {
			return err
		}
		surfID, err := dec.Uint32()
		if err != nil {
			return err
		}
		surf, ok := c.Get(surfID).(*Surface)
		if !ok {
			c.Error(w.id, 0, "xdg_wm_base.get_xdg_surface: not a surface")
			return nil
		}
		xs := &XdgSurface{
			srv:     w.srv,
			id:      id,
			conn:    c,
			version: w.version,
			surface: surf,
		}
		c.Add(id, xs)
	case 3: // pong(serial)
		_, _ = dec.Uint32()
	default:
		c.Error(w.id, 0, "xdg_wm_base: unknown opcode")
	}
	return nil
}

// Positioner is an xdg_positioner describing popup placement.
type Positioner struct {
	id uint32

	W, H    int32
	Rect    Rect
	Anchor  uint32
	Gravity uint32
	OffsetX int32
	OffsetY int32
}

// Dispatch handles xdg_positioner requests.
func (p *Positioner) Dispatch(c *proto.Conn, op uint16, dec *proto.Decoder) error {
	pair := func(a, b *int32) error {
		x, err := dec.Int32()
		if err != nil {
			return err
		}
		y, err := dec.Int32()
		if err != nil {
			return err
		}
		*a, *b = x, y
		return nil
	}
	one := func(v *uint32) error {
		x, err := dec.Uint32()
		if err != nil {
			return err
		}
		*v = x
		return nil
	}

	var err error
	switch op {
	case 0: // destroy
		c.Remove(p.id)
	case 1: // set_size
		err = pair(&p.W, &p.H)
	case 2: // set_anchor_rect
		if err = pair(&p.Rect.X, &p.Rect.Y); err == nil {
			err = pair(&p.Rect.W, &p.Rect.H)
		}
	case 3: // set_anchor
		err = one(&p.Anchor)
	case 4: // set_gravity
		err = one(&p.Gravity)
	case 5: // set_constraint_adjustment
		var v uint32
		err = one(&v)
	case 6: // set_offset
		err = pair(&p.OffsetX, &p.OffsetY)
	case 7, 8, 9: // reactive/parent hints (v3): parsed, unused
		if op == 8 {
			var w, h int32
			err = pair(&w, &h)
		} else {
			var v uint32
			err = one(&v)
		}
	default:
		c.Error(p.id, 0, "xdg_positioner: unknown opcode")
	}
	return err
}

// XdgSurface is an xdg_surface: the window-management view of a surface.
type XdgSurface struct {
	srv     *Server
	id      uint32
	conn    *proto.Conn
	version uint32

	surface *Surface

	mu      sync.Mutex
	geom    Rect
	geomSet bool
	serial  uint32 // last configure serial sent
	acked   uint32 // last configure serial acked

	serialSeq atomic.Uint32

	role any // *Toplevel or *Popup
}

// Dispatch handles xdg_surface requests.
func (x *XdgSurface) Dispatch(c *proto.Conn, op uint16, dec *proto.Decoder) error {
	switch op {
	case 0: // destroy
		x.destroyRole()
		c.Remove(x.id)
	case 1: // get_toplevel(new_id)
		id, err := dec.Uint32()
		if err != nil {
			return err
		}
		t := &Toplevel{id: id, conn: c, xdg: x, version: x.version, srv: x.srv}
		x.setRole(t)
		c.Add(id, t)
		t.hello()
	case 2: // get_popup(new_id, parent, positioner)
		id, err := dec.Uint32()
		if err != nil {
			return err
		}
		parentID, err := dec.Uint32()
		if err != nil {
			return err
		}
		posID, err := dec.Uint32()
		if err != nil {
			return err
		}
		parent, _ := c.Get(parentID).(*XdgSurface)
		pos, _ := c.Get(posID).(*Positioner)
		if pos == nil {
			c.Error(x.id, 0, "xdg_surface.get_popup: not a positioner")
			return nil
		}
		p := &Popup{
			id: id, conn: c, xdg: x, version: x.version,
			parent: parent, srv: x.srv,
		}
		p.place(pos)
		x.setRole(p)
		c.Add(id, p)
		p.hello()
	case 3: // set_window_geometry(x, y, w, h)
		gx, err := dec.Int32()
		if err != nil {
			return err
		}
		gy, err := dec.Int32()
		if err != nil {
			return err
		}
		gw, err := dec.Int32()
		if err != nil {
			return err
		}
		gh, err := dec.Int32()
		if err != nil {
			return err
		}
		x.mu.Lock()
		x.geom = Rect{gx, gy, gw, gh}
		x.geomSet = true
		x.mu.Unlock()
	case 4: // ack_configure(serial)
		serial, err := dec.Uint32()
		if err != nil {
			return err
		}
		x.mu.Lock()
		x.acked = serial
		x.mu.Unlock()
	default:
		c.Error(x.id, 0, "xdg_surface: unknown opcode")
	}
	return nil
}

func (x *XdgSurface) setRole(role any) {
	x.mu.Lock()
	x.role = role
	x.mu.Unlock()
}

func (x *XdgSurface) destroyRole() {
	x.mu.Lock()
	role := x.role
	x.role = nil
	x.mu.Unlock()
	switch r := role.(type) {
	case *Toplevel:
		r.gone()
	case *Popup:
		r.gone()
	}
}

// Surface returns the underlying wl_surface.
func (x *XdgSurface) Surface() *Surface { return x.surface }

// Geometry returns the window geometry, falling back to the full buffer.
func (x *XdgSurface) Geometry() Rect {
	x.mu.Lock()
	g, set := x.geom, x.geomSet
	x.mu.Unlock()
	if set && g.W > 0 && g.H > 0 {
		return g
	}
	w, h := x.surface.Size()
	return Rect{0, 0, w, h}
}

// Configure emits xdg_surface.configure with a fresh serial.
func (x *XdgSurface) Configure() {
	serial := x.serialSeq.Add(1)
	x.mu.Lock()
	x.serial = serial
	x.mu.Unlock()
	_ = x.conn.Send(x.id, 0, proto.NewEncoder().Uint32(serial))
}

// Toplevel is an xdg_toplevel: an application window.
type Toplevel struct {
	srv     *Server
	id      uint32
	conn    *proto.Conn
	version uint32

	xdg *XdgSurface

	mu     sync.Mutex
	title  string
	appID  string
	parent *Toplevel
	minW   int32
	minH   int32
	maxW   int32
	maxH   int32
}

// hello sends the initial event burst: capabilities (v2) and the first
// configure with a 0x0 size hint, letting the client pick its size.
func (t *Toplevel) hello() {
	if t.version >= 2 {
		// wm_capabilities: none supported beyond the basics
		_ = t.conn.Send(t.id, 3, proto.NewEncoder().Array(nil))
	}
	t.Configure(0, 0, nil)
	if hook := t.srv.Hooks.NewToplevel; hook != nil {
		hook(t)
	}
}

// Dispatch handles xdg_toplevel requests.
func (t *Toplevel) Dispatch(c *proto.Conn, op uint16, dec *proto.Decoder) error {
	switch op {
	case 0: // destroy
		t.gone()
		c.Remove(t.id)
	case 1: // set_parent(parent)
		id, err := dec.Uint32()
		if err != nil {
			return err
		}
		parent, _ := c.Get(id).(*Toplevel)
		t.mu.Lock()
		t.parent = parent
		t.mu.Unlock()
	case 2: // set_title(title)
		s, err := dec.String()
		if err != nil {
			return err
		}
		t.mu.Lock()
		t.title = s
		t.mu.Unlock()
		if hook := t.srv.Hooks.TitleChanged; hook != nil {
			hook(t)
		}
	case 3: // set_app_id(app_id)
		s, err := dec.String()
		if err != nil {
			return err
		}
		t.mu.Lock()
		t.appID = s
		t.mu.Unlock()
		if hook := t.srv.Hooks.TitleChanged; hook != nil {
			hook(t)
		}
	case 4: // show_window_menu(seat, serial, x, y)
		_, _ = dec.Uint32()
		_, _ = dec.Uint32()
		_, _ = dec.Int32()
		_, _ = dec.Int32()
	case 5: // move(seat, serial)
		_, _ = dec.Uint32()
		_, _ = dec.Uint32()
		if hook := t.srv.Hooks.Move; hook != nil {
			hook(t)
		}
	case 6: // resize(seat, serial, edges)
		_, _ = dec.Uint32()
		_, _ = dec.Uint32()
		edges, err := dec.Uint32()
		if err != nil {
			return err
		}
		if hook := t.srv.Hooks.Resize; hook != nil {
			hook(t, edges)
		}
	case 7, 8: // set_max_size / set_min_size
		w, err := dec.Int32()
		if err != nil {
			return err
		}
		h, err := dec.Int32()
		if err != nil {
			return err
		}
		t.mu.Lock()
		if op == 7 {
			t.maxW, t.maxH = w, h
		} else {
			t.minW, t.minH = w, h
		}
		t.mu.Unlock()
	case 9, 10, 11, 12, 13:
		// (un)set_maximized / (un)set_fullscreen / set_minimized.
		// State changes are not supported; answer with a configure that
		// keeps the current size and state, as clients expect one.
		if op == 11 || op == 12 {
			_, _ = dec.Uint32() // output
		}
		g := t.xdg.Geometry()
		t.Configure(g.W, g.H, nil)
	default:
		c.Error(t.id, 0, "xdg_toplevel: unknown opcode")
	}
	return nil
}

// gone notifies the compositor core that this window vanished.
func (t *Toplevel) gone() {
	if hook := t.srv.Hooks.ToplevelGone; hook != nil {
		hook(t)
	}
}

// Surface returns the window's wl_surface.
func (t *Toplevel) Surface() *Surface { return t.xdg.Surface() }

// Xdg returns the wrapping xdg surface.
func (t *Toplevel) Xdg() *XdgSurface { return t.xdg }

// Title returns the window title.
func (t *Toplevel) Title() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.title
}

// AppID returns the window application id.
func (t *Toplevel) AppID() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.appID
}

// Geometry returns the window geometry.
func (t *Toplevel) Geometry() Rect { return t.xdg.Geometry() }

// Configure asks the client to resize to (w, h) with the given state ids,
// followed by the xdg_surface configure.
func (t *Toplevel) Configure(w, h int32, states []uint32) {
	e := proto.NewEncoder().Int32(w).Int32(h).Array(u32s(states))
	_ = t.conn.Send(t.id, 0, e)
	t.xdg.Configure()
}

// Close asks the client to close the window.
func (t *Toplevel) Close() {
	_ = t.conn.Send(t.id, 1, nil)
}

// Popup is an xdg_popup: a transient child surface (menus, tooltips).
type Popup struct {
	srv     *Server
	id      uint32
	conn    *proto.Conn
	version uint32

	xdg    *XdgSurface
	parent *XdgSurface // nil for parent-less popups

	// placement relative to the parent surface's origin
	relX, relY int32
	W, H       int32
}

// hello sends the initial configure sequence.
func (p *Popup) hello() {
	e := proto.NewEncoder().Int32(p.relX).Int32(p.relY).Int32(p.W).Int32(p.H)
	_ = p.conn.Send(p.id, 0, e)
	p.xdg.Configure()
	if hook := p.srv.Hooks.NewPopup; hook != nil {
		hook(p)
	}
}

// place computes parent-relative coordinates from the positioner,
// implementing the common anchor/gravity combinations.
func (p *Popup) place(pos *Positioner) {
	r := pos.Rect

	// anchor point on the anchor rect
	ax, ay := r.X, r.Y
	switch pos.Anchor {
	case 1, 2: // top / bottom: horizontally centered
		ax = r.X + r.W/2
		if pos.Anchor == 2 {
			ay = r.Y + r.H
		}
	case 3, 4: // left / right: vertically centered
		ay = r.Y + r.H/2
		if pos.Anchor == 4 {
			ax = r.X + r.W
		}
	case 5: // top_left
	case 6: // bottom_left
		ay = r.Y + r.H
	case 7: // top_right
		ax = r.X + r.W
	case 8: // bottom_right
		ax = r.X + r.W
		ay = r.Y + r.H
	}

	// popup corner relative to the anchor point, per gravity
	x, y := ax, ay
	switch pos.Gravity {
	case 1: // top
		x, y = ax-pos.W/2, ay-pos.H
	case 2: // bottom
		x, y = ax-pos.W/2, ay
	case 3: // left
		x, y = ax-pos.W, ay-pos.H/2
	case 4: // right
		x, y = ax, ay-pos.H/2
	case 5: // top_left
		x, y = ax-pos.W, ay-pos.H
	case 6: // bottom_left
		x, y = ax-pos.W, ay
	case 7: // top_right
		x, y = ax, ay-pos.H
	case 8: // bottom_right
	}

	p.relX = x + pos.OffsetX
	p.relY = y + pos.OffsetY
	p.W, p.H = pos.W, pos.H
}

// Dispatch handles xdg_popup requests: destroy, grab, reposition.
func (p *Popup) Dispatch(c *proto.Conn, op uint16, dec *proto.Decoder) error {
	switch op {
	case 0: // destroy
		p.gone()
		c.Remove(p.id)
	case 1: // grab(seat, serial) — accepted, grab semantics unsupported
		_, _ = dec.Uint32()
		_, _ = dec.Uint32()
	case 2: // reposition(positioner, token) (v3)
		posID, err := dec.Uint32()
		if err != nil {
			return err
		}
		token, err := dec.Uint32()
		if err != nil {
			return err
		}
		if pos, ok := c.Get(posID).(*Positioner); ok {
			p.place(pos)
			e := proto.NewEncoder().Int32(p.relX).Int32(p.relY).Int32(p.W).Int32(p.H)
			_ = p.conn.Send(p.id, 0, e)
			p.xdg.Configure()
			if p.version >= 3 {
				_ = p.conn.Send(p.id, 2, proto.NewEncoder().Uint32(token))
			}
		}
	default:
		c.Error(p.id, 0, "xdg_popup: unknown opcode")
	}
	return nil
}

// gone notifies the compositor core that this popup vanished.
func (p *Popup) gone() {
	if hook := p.srv.Hooks.PopupGone; hook != nil {
		hook(p)
	}
}

// Surface returns the popup's wl_surface.
func (p *Popup) Surface() *Surface { return p.xdg.Surface() }

// ParentSurface returns the parent wl_surface, or nil.
func (p *Popup) ParentSurface() *Surface {
	if p.parent == nil {
		return nil
	}
	return p.parent.Surface()
}

// RelPos returns the popup position relative to the parent surface origin.
func (p *Popup) RelPos() (int32, int32) { return p.relX, p.relY }

// Done dismisses the popup (popup_done).
func (p *Popup) Done() {
	_ = p.conn.Send(p.id, 1, nil)
}

func u32s(v []uint32) []byte {
	out := make([]byte, 0, len(v)*4)
	for _, x := range v {
		out = append(out, byte(x), byte(x>>8), byte(x>>16), byte(x>>24))
	}
	return out
}
