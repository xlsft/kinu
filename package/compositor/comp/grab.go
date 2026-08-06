package comp

import (
	"github.com/xlsft/kinu/package/compositor/server"
)

// grab is an interactive move or resize in progress, driven by pointer
// motion until the initiating button is released.
type grab struct {
	win   *Window
	edges uint32 // 0 for move, server.Edge* for resize

	startPX, startPY float64 // pointer position at grab start
	startX, startY   int32   // window position at grab start
	startW, startH   int32   // window size at grab start
}

const minWinSize = 64

func (c *Comp) onMove(t *server.Toplevel) {
	c.mu.Lock()
	defer c.mu.Unlock()
	w := c.findToplevel(t)
	if w == nil {
		return
	}
	g := w.Tl.Geometry()
	c.grab = &grab{
		win:     w,
		startPX: c.px, startPY: c.py,
		startX: w.X, startY: w.Y,
		startW: g.W, startH: g.H,
	}
}

func (c *Comp) onResize(t *server.Toplevel, edges uint32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	w := c.findToplevel(t)
	if w == nil || edges == server.EdgeNone {
		return
	}
	g := w.Tl.Geometry()
	c.grab = &grab{
		win: w, edges: edges,
		startPX: c.px, startPY: c.py,
		startX: w.X, startY: w.Y,
		startW: g.W, startH: g.H,
	}
}

func (c *Comp) findToplevel(t *server.Toplevel) *Window {
	for _, w := range c.windows {
		if w.Tl == t {
			return w
		}
	}
	return nil
}

// grabMotion applies the current pointer position to the grab. Caller
// holds c.mu.
func (c *Comp) grabMotion() {
	g := c.grab
	dx := int32(c.px - g.startPX)
	dy := int32(c.py - g.startPY)

	if g.edges == 0 { // move
		g.win.X = g.startX + dx
		g.win.Y = g.startY + dy
		// Popups ride along with their parent.
		for _, o := range c.windows {
			if o.Pop != nil && o.Pop.ParentSurface() == g.win.Surface() {
				rx, ry := o.Pop.RelPos()
				o.X, o.Y = g.win.X+rx, g.win.Y+ry
			}
		}
		c.dirty = true
		return
	}

	// Resize: adjust the window's geometry and ask the client for a new
	// buffer size; the client applies it on its next commit.
	w, h := g.startW, g.startH
	x, y := g.startX, g.startY

	switch g.edges {
	case server.EdgeRight, server.EdgeTopRight, server.EdgeBottomRight:
		w = g.startW + dx
	case server.EdgeLeft, server.EdgeTopLeft, server.EdgeBottomLeft:
		w = g.startW - dx
		x = g.startX + dx
	}
	switch g.edges {
	case server.EdgeBottom, server.EdgeBottomLeft, server.EdgeBottomRight:
		h = g.startH + dy
	case server.EdgeTop, server.EdgeTopLeft, server.EdgeTopRight:
		h = g.startH - dy
		y = g.startY + dy
	}
	if w < minWinSize {
		if g.edges == server.EdgeLeft || g.edges == server.EdgeTopLeft || g.edges == server.EdgeBottomLeft {
			x += w - minWinSize
		}
		w = minWinSize
	}
	if h < minWinSize {
		if g.edges == server.EdgeTop || g.edges == server.EdgeTopLeft || g.edges == server.EdgeTopRight {
			y += h - minWinSize
		}
		h = minWinSize
	}

	g.win.X, g.win.Y = x, y
	g.win.Tl.Configure(w, h, nil)
	c.dirty = true
}
