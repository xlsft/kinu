// Package comp is the compositor core: it tracks windows, composites
// their buffers into the output framebuffer, and routes pointer input.
//
// Threading: protocol hooks run on client connection goroutines, backend
// callbacks on the host dispatch goroutine. All Comp state is guarded by
// one mutex; host protocol traffic happens only from backend callbacks.
package comp

import (
	"sync"

	"github.com/xlsft/kinu/package/compositor/output"
	"github.com/xlsft/kinu/package/compositor/server"
)

// Window is a mapped client surface: an xdg_toplevel or xdg_popup.
type Window struct {
	Tl  *server.Toplevel // exactly one of Tl/Pop is non-nil
	Pop *server.Popup

	X, Y int32 // surface origin in output coordinates
}

// Surface returns the window's wl_surface.
func (w *Window) Surface() *server.Surface {
	if w.Tl != nil {
		return w.Tl.Surface()
	}
	return w.Pop.Surface()
}

// Comp is the compositor.
type Comp struct {
	srv *server.Server
	be  output.Backend

	mu      sync.Mutex
	windows []*Window // stacking order, bottom first
	focus   *Window
	px, py  float64 // pointer position in output coordinates

	kbFocus   *Window         // keyboard focus, independent of pointer hover
	kbMods    uint32          // current modifier mask (xkb indices)
	kbPressed map[uint32]bool // evdev codes currently held down

	grab *grab // interactive move/resize in progress

	W, H    int32
	fb      []byte
	dirty   bool
	cascade int
}

// New wires the compositor to the server hooks and backend callbacks.
// onClose is invoked when the backend session ends; it may be nil.
func New(srv *server.Server, be output.Backend, onClose func()) *Comp {
	w, h := be.Size()
	c := &Comp{srv: srv, be: be, W: w, H: h}
	c.fb = make([]byte, c.W*c.H*4)
	c.dirty = true

	srv.SetOutputSize(c.W, c.H)
	srv.Hooks = server.Hooks{
		Commit:       c.onCommit,
		SurfaceGone:  c.onSurfaceGone,
		NewToplevel:  c.onNewToplevel,
		ToplevelGone: c.onToplevelGone,
		Move:         c.onMove,
		Resize:       c.onResize,
		NewPopup:     c.onNewPopup,
		PopupGone:    c.onPopupGone,
	}

	be.SetCallbacks(&output.Callbacks{
		Frame:  c.render,
		Resize: c.onBackendResize,
		Motion: c.onMotion,
		Button: c.onButton,
		Axis:   c.onAxis,
		Key:    c.onKey,
		Close:  onClose,
	})
	return c
}

// Render performs the initial paint before the backend dispatch loop
// starts; call it once from main.
func (c *Comp) Render() { c.render(0) }

// --- server hooks (client connection goroutines) ---

func (c *Comp) onCommit(s *server.Surface) {
	c.mu.Lock()
	c.dirty = true
	c.mu.Unlock()
}

func (c *Comp) onSurfaceGone(s *server.Surface) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.windows = removeIf(c.windows, func(w *Window) bool {
		return w.Surface() == s
	})
	if c.kbFocus != nil && c.kbFocus.Surface() == s {
		c.kbFocus = nil
	}
	c.dirty = true
}

func (c *Comp) onNewToplevel(t *server.Toplevel) {
	c.mu.Lock()
	defer c.mu.Unlock()
	off := int32(60 + c.cascade*36)
	c.cascade = (c.cascade + 1) % 8
	w := &Window{Tl: t, X: off, Y: off}
	c.windows = append(c.windows, w)
	c.dirty = true
}

func (c *Comp) onToplevelGone(t *server.Toplevel) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.windows = removeIf(c.windows, func(w *Window) bool { return w.Tl == t })
	if c.focus != nil && c.focus.Tl == t {
		c.focus = nil
	}
	if c.kbFocus != nil && c.kbFocus.Tl == t {
		c.kbFocus = nil
	}
	if c.grab != nil && c.grab.win.Tl == t {
		c.grab = nil
	}
	// Popups of the dead toplevel go away with it.
	c.windows = removeIf(c.windows, func(w *Window) bool {
		return w.Pop != nil && w.Pop.ParentSurface() == t.Surface()
	})
	c.dirty = true
}

func (c *Comp) onNewPopup(p *server.Popup) {
	c.mu.Lock()
	defer c.mu.Unlock()
	px, py := c.surfacePos(p.ParentSurface())
	rx, ry := p.RelPos()
	w := &Window{Pop: p, X: px + rx, Y: py + ry}
	// Insert directly above the parent window.
	idx := len(c.windows)
	for i := len(c.windows) - 1; i >= 0; i-- {
		if c.windows[i].Surface() == p.ParentSurface() {
			idx = i + 1
			break
		}
	}
	c.windows = insert(c.windows, idx, w)
	c.dirty = true
}

func (c *Comp) onPopupGone(p *server.Popup) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.windows = removeIf(c.windows, func(w *Window) bool { return w.Pop == p })
	if c.focus != nil && c.focus.Pop == p {
		c.focus = nil
	}
	if c.kbFocus != nil && c.kbFocus.Pop == p {
		c.kbFocus = nil
	}
	c.dirty = true
}

// surfacePos returns the output coordinates of a surface's origin.
func (c *Comp) surfacePos(s *server.Surface) (int32, int32) {
	for _, w := range c.windows {
		if w.Surface() == s {
			return w.X, w.Y
		}
	}
	return 0, 0
}

// --- rendering (host dispatch goroutine) ---

func (c *Comp) render(time uint32) {
	c.mu.Lock()
	if !c.dirty {
		c.mu.Unlock()
		// Keep the frame chain alive so later commits get rendered.
		c.be.RequestFrame()
		return
	}
	c.dirty = false

	paintBackground(c.fb, c.W, c.H)

	var rendered []*server.Surface
	for _, w := range c.windows {
		s := w.Surface()
		if s == nil || !s.Mapped() {
			if s != nil {
				rendered = append(rendered, s)
			}
			continue
		}
		buf := s.Buffer()
		if buf == nil {
			continue
		}
		ox, oy := s.AttachOffset()
		x, y := w.X-ox, w.Y-oy
		buf.WithData(func(data []byte, bw, bh, stride int32) {
			blit(c.fb, c.W, c.H, data, bw, bh, stride, x, y,
				buf.Format == server.FormatARGB8888)
		})
		rendered = append(rendered, s)
	}
	c.mu.Unlock()

	// Complete frame callbacks and release replaced buffers.
	for _, s := range rendered {
		s.Rendered(time)
	}

	if !c.be.Present(c.fb) {
		// All host buffers busy: repaint on the next frame.
		c.mu.Lock()
		c.dirty = true
		c.mu.Unlock()
	}
}

func (c *Comp) onBackendResize(w, h int32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.W, c.H = w, h
	c.fb = make([]byte, w*h*4)
	c.srv.SetOutputSize(w, h)
	c.dirty = true
}

// --- input routing (host dispatch goroutine) ---

func (c *Comp) onMotion(x, y float64, time uint32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.px, c.py = x, y

	if c.grab != nil {
		c.grabMotion()
		return
	}

	w := c.windowAt(int32(x), int32(y))
	if w != c.focus {
		serial := c.srv.Serial()
		if c.focus != nil {
			c.focus.Surface().PointerLeave(serial)
		}
		c.focus = w
		if w != nil {
			lx, ly := c.local(w, x, y)
			w.Surface().PointerEnter(serial, lx, ly)
		}
	}
	// The first hovered window also gets keyboard focus, so typing works
	// before the first click.
	if c.kbFocus == nil && c.focus != nil {
		c.setKbFocus(c.focus)
	}
	if c.focus != nil {
		lx, ly := c.local(c.focus, x, y)
		c.focus.Surface().PointerMotion(time, lx, ly)
	}
}

func (c *Comp) onButton(button, state, time uint32) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.grab != nil {
		if state == server.ButtonReleased {
			c.grab = nil
		}
		return
	}

	w := c.windowAt(int32(c.px), int32(c.py))
	if w != nil && state == server.ButtonPressed {
		if w.Tl != nil {
			c.raise(w)
		}
		c.setKbFocus(w)
	}
	if c.focus != nil {
		c.focus.Surface().PointerButton(c.srv.Serial(), time, button, state)
	}
}

func (c *Comp) onAxis(axis uint32, value float64, time uint32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.focus != nil {
		discrete := int32(0)
		if value != 0 {
			discrete = int32(1)
			if value < 0 {
				discrete = -1
			}
		}
		c.focus.Surface().PointerAxis(time, axis, value*10, discrete)
	}
}

// setKbFocus moves keyboard focus to w (nil clears it), sending the
// matching wl_keyboard leave/enter events. Caller holds c.mu.
func (c *Comp) setKbFocus(w *Window) {
	if w == c.kbFocus {
		return
	}
	serial := c.srv.Serial()
	if c.kbFocus != nil {
		c.kbFocus.Surface().KeyboardLeave(serial)
	}
	c.kbFocus = w
	if w != nil {
		w.Surface().KeyboardEnter(serial)
		w.Surface().KeyboardModifiers(c.srv.Serial(),
			c.kbMods&^kbLockBits, 0, c.kbMods&kbLockBits, 0)
	}
}

// Keyboard modifier bits, matching the xkb indices in the keymaps this
// compositor ships (see server.KeymapUS).
const (
	kbModShift = 1 << 0
	kbModCaps  = 1 << 1
	kbModCtrl  = 1 << 2
	kbModAlt   = 1 << 3
	kbModNum   = 1 << 4
	kbModSuper = 1 << 6

	// kbLockBits are the locking modifiers reported via the "locked"
	// field of wl_keyboard.modifiers instead of "depressed".
	kbLockBits = kbModCaps | kbModNum
)

// evdev scancodes of the modifier keys.
const (
	keyLeftShift  = 42
	keyRightShift = 54
	keyCapsLock   = 58
	keyLeftCtrl   = 29
	keyRightCtrl  = 97
	keyLeftAlt    = 56
	keyRightAlt   = 100
	keyLeftSuper  = 125
	keyRightSuper = 126
	keyNumLock    = 69
)

// onKey routes a key press/release to the focused window, tracking
// modifier state on the way. Caller is the backend event goroutine.
func (c *Comp) onKey(key, state, time uint32) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.kbPressed == nil {
		c.kbPressed = make(map[uint32]bool)
	}
	if state == server.KeyPressed {
		c.kbPressed[key] = true
	} else {
		delete(c.kbPressed, key)
	}

	// Locking modifiers toggle on press, not on hold.
	if state == server.KeyPressed {
		switch key {
		case keyCapsLock:
			c.kbMods ^= kbModCaps
		case keyNumLock:
			c.kbMods ^= kbModNum
		}
	}

	mods := c.modifiers()
	if mods != c.kbMods {
		c.kbMods = mods
		if c.kbFocus != nil {
			c.kbFocus.Surface().KeyboardModifiers(c.srv.Serial(),
				mods&^kbLockBits, 0, mods&kbLockBits, 0)
		}
	}

	if c.kbFocus == nil {
		return
	}
	c.kbFocus.Surface().KeyboardKey(c.srv.Serial(), time, key, state)
}

// modifiers computes the modifier mask from the pressed keys and the
// current lock state. Caller holds c.mu.
func (c *Comp) modifiers() uint32 {
	mods := c.kbMods & kbLockBits
	if c.kbPressed[keyLeftShift] || c.kbPressed[keyRightShift] {
		mods |= kbModShift
	}
	if c.kbPressed[keyLeftCtrl] || c.kbPressed[keyRightCtrl] {
		mods |= kbModCtrl
	}
	if c.kbPressed[keyLeftAlt] || c.kbPressed[keyRightAlt] {
		mods |= kbModAlt
	}
	if c.kbPressed[keyLeftSuper] || c.kbPressed[keyRightSuper] {
		mods |= kbModSuper
	}
	return mods
}

// windowAt returns the topmost window accepting input at (x, y).
func (c *Comp) windowAt(x, y int32) *Window {
	for i := len(c.windows) - 1; i >= 0; i-- {
		w := c.windows[i]
		s := w.Surface()
		if s == nil || !s.Mapped() {
			continue
		}
		g := c.geom(w)
		lx, ly := x-w.X-g.X, y-w.Y-g.Y
		if lx < 0 || ly < 0 || lx >= g.W || ly >= g.H {
			continue
		}
		if s.InputHit(lx, ly) {
			return w
		}
	}
	return nil
}

// geom returns the window geometry rect (surface-relative).
func (c *Comp) geom(w *Window) server.Rect {
	if w.Tl != nil {
		return w.Tl.Geometry()
	}
	s := w.Surface()
	sw, sh := s.Size()
	return server.Rect{W: sw, H: sh}
}

// local converts output coordinates to surface-local coordinates.
func (c *Comp) local(w *Window, x, y float64) (float64, float64) {
	g := c.geom(w)
	return x - float64(w.X+g.X), y - float64(w.Y+g.Y)
}

// raise moves a toplevel window (and its popups) to the top.
func (c *Comp) raise(w *Window) {
	var pops []*Window
	for _, o := range c.windows {
		if o.Pop != nil && o.Pop.ParentSurface() == w.Surface() {
			pops = append(pops, o)
		}
	}
	c.windows = removeIf(c.windows, func(o *Window) bool {
		if o == w {
			return true
		}
		for _, p := range pops {
			if o == p {
				return true
			}
		}
		return false
	})
	c.windows = append(c.windows, w)
	c.windows = append(c.windows, pops...)
	c.dirty = true
}

// --- helpers ---

func removeIf(wins []*Window, pred func(*Window) bool) []*Window {
	out := wins[:0]
	for _, w := range wins {
		if !pred(w) {
			out = append(out, w)
		}
	}
	return out
}

func insert(wins []*Window, idx int, w *Window) []*Window {
	wins = append(wins, nil)
	copy(wins[idx+1:], wins[idx:])
	wins[idx] = w
	return wins
}

// WindowInfo describes a managed window for external introspection.
type WindowInfo struct {
	Title string `json:"title"`
	AppID string `json:"app_id,omitempty"`
	Popup bool   `json:"popup,omitempty"`
	X     int32  `json:"x"`
	Y     int32  `json:"y"`
	W     int32  `json:"w"`
	H     int32  `json:"h"`
}

// WindowInfos returns the current window list, bottom first.
func (c *Comp) WindowInfos() []WindowInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]WindowInfo, 0, len(c.windows))
	for _, w := range c.windows {
		g := c.geom(w)
		info := WindowInfo{X: w.X, Y: w.Y, W: g.W, H: g.H}
		if w.Tl != nil {
			info.Title = w.Tl.Title()
			info.AppID = w.Tl.AppID()
		} else {
			info.Popup = true
		}
		out = append(out, info)
	}
	return out
}

// Redraw schedules a repaint at the next frame.
func (c *Comp) Redraw() {
	c.mu.Lock()
	c.dirty = true
	c.mu.Unlock()
}
