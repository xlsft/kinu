// Package backend nests the compositor inside the host session: it opens
// one window on the host Wayland compositor and presents the composited
// framebuffer there, forwarding host pointer input back.
package backend

import (
	"errors"
	"fmt"
	"sync"

	neuros "github.com/neurlang/wayland/os"
	"github.com/neurlang/wayland/wl"
	"github.com/neurlang/wayland/wlclient"
	"github.com/neurlang/wayland/xdg"
)

// Backend is the host-side window the compositor renders into.
//
// Callbacks (On*) are invoked from the host dispatch goroutine (Run).
// Present may be called from any goroutine.
type Backend struct {
	// OnFrame fires when the host compositor asks for the next frame.
	OnFrame func(time uint32)
	// OnResize fires when the host window is resized.
	OnResize func(w, h int32)
	// OnMotion fires on pointer motion, in window coordinates.
	OnMotion func(x, y float64, time uint32)
	// OnButton fires on pointer button press/release.
	OnButton func(button, state, time uint32)
	// OnAxis fires on scroll, value in pixels.
	OnAxis func(axis uint32, value float64, time uint32)
	// OnClose fires when the host window close button is pressed.
	OnClose func()

	mu sync.Mutex // serializes host protocol requests

	display    *wl.Display
	registry   *wl.Registry
	compositor *wl.Compositor
	shell      *xdg.WmBase
	shm        *wl.Shm
	seat       *wl.Seat
	pointer    *wl.Pointer

	surface    *wl.Surface
	xdgSurf    *xdg.Surface
	toplevel   *xdg.Toplevel
	callback   *wl.Callback
	buffers    [3]hostBuffer
	configured bool

	W, H int32

	hasXrgb bool
	pending *xdg.Surface // set until first configure
}

type hostBuffer struct {
	buf  *wl.Buffer
	data []byte
	w, h int32
	busy bool
}

// Open connects to the host compositor and creates a window of the given
// size. It returns once the window is configured by the host.
func Open(title string, w, h int32) (*Backend, error) {
	b := &Backend{W: w, H: h}

	dpy, err := wlclient.DisplayConnect(nil)
	if err != nil {
		return nil, fmt.Errorf("host wayland connect: %w", err)
	}
	b.display = dpy

	reg, err := dpy.GetRegistry()
	if err != nil {
		return nil, err
	}
	b.registry = reg
	wlclient.RegistryAddListener(reg, b)
	if err := wlclient.DisplayRoundtrip(dpy); err != nil {
		return nil, err
	}
	if b.shm == nil || b.compositor == nil || b.shell == nil {
		return nil, errors.New("host compositor lacks wl_shm/wl_compositor/xdg_wm_base")
	}
	if err := wlclient.DisplayRoundtrip(dpy); err != nil {
		return nil, err
	}
	if !b.hasXrgb {
		return nil, errors.New("host compositor lacks xrgb8888 shm format")
	}

	if err := b.createWindow(title); err != nil {
		return nil, err
	}
	// Wait for the initial configure before presenting anything.
	for b.pending != nil {
		if err := wlclient.DisplayRoundtrip(dpy); err != nil {
			return nil, err
		}
	}
	return b, nil
}

func (b *Backend) createWindow(title string) error {
	surf, err := b.compositor.CreateSurface()
	if err != nil {
		return err
	}
	b.surface = surf

	xs, err := b.shell.GetSurface(surf)
	if err != nil {
		return err
	}
	b.xdgSurf = xs
	xs.AddListener(b)

	tl, err := xs.GetToplevel()
	if err != nil {
		return err
	}
	b.toplevel = tl
	xdg.ToplevelAddListener(tl, b)
	if err := tl.SetTitle(title); err != nil {
		return err
	}
	if err := tl.SetAppId("compositor"); err != nil {
		return err
	}
	if err := surf.Commit(); err != nil {
		return err
	}
	b.pending = xs
	return nil
}

// Present copies fb (xrgb8888, W*H*4 bytes) into a free host buffer and
// commits it. It returns false when every host buffer is busy; the caller
// should retry on the next OnFrame.
func (b *Backend) Present(fb []byte) bool {
	b.mu.Lock()
	defer b.mu.Unlock()

	hb := b.freeBuffer()
	if hb == nil {
		return false
	}
	if hb.buf == nil || hb.w != b.W || hb.h != b.H {
		b.destroyBuffer(hb)
		if err := b.createBuffer(hb, b.W, b.H); err != nil {
			return false
		}
	}

	copy(hb.data, fb)

	_ = b.surface.Attach(hb.buf, 0, 0)
	_ = b.surface.Damage(0, 0, b.W, b.H)
	b.requestFrameLocked()
	_ = b.surface.Commit()
	hb.busy = true
	return true
}

// RequestFrame re-arms the host frame callback if none is pending, so the
// render loop keeps being driven even when nothing was presented.
func (b *Backend) RequestFrame() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.requestFrameLocked()
	_ = b.surface.Commit()
}

// requestFrameLocked asks for a frame callback unless one is pending.
// Caller holds b.mu.
func (b *Backend) requestFrameLocked() {
	if b.callback != nil {
		return
	}
	cb, err := b.surface.Frame()
	if err == nil {
		b.callback = cb
		wlclient.CallbackAddListener(cb, b)
	}
}

func (b *Backend) freeBuffer() *hostBuffer {
	for i := range b.buffers {
		if !b.buffers[i].busy {
			return &b.buffers[i]
		}
	}
	return nil
}

func (b *Backend) createBuffer(hb *hostBuffer, w, h int32) error {
	stride := w * 4
	size := int(stride * h)

	fd, err := neuros.CreateAnonymousFile(int64(size))
	if err != nil {
		return err
	}
	defer fd.Close()

	data, err := neuros.Mmap(int(fd.Fd()), 0, size,
		neuros.ProtRead|neuros.ProtWrite, neuros.MapShared)
	if err != nil {
		return err
	}

	pool, err := b.shm.CreatePool(fd.Fd(), int32(size))
	if err != nil {
		return err
	}
	buf, err := pool.CreateBuffer(0, w, h, stride, wl.ShmFormatXrgb8888)
	if err != nil {
		return err
	}
	if err := pool.Destroy(); err != nil {
		return err
	}

	hb.buf = buf
	hb.data = data
	hb.w, hb.h = w, h
	wlclient.BufferAddListener(buf, hb)
	return nil
}

func (b *Backend) destroyBuffer(hb *hostBuffer) {
	if hb.buf != nil {
		_ = hb.buf.Destroy()
		hb.buf = nil
	}
	if hb.data != nil {
		_ = neuros.Munmap(hb.data)
		hb.data = nil
	}
}

// Run dispatches host events until the connection drops.
func (b *Backend) Run() {
	for {
		if err := wlclient.DisplayDispatch(b.display); err != nil &&
			err != wl.ErrContextRunProxyNil {
			return
		}
	}
}

// Close tears down the host connection.
func (b *Backend) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := range b.buffers {
		b.destroyBuffer(&b.buffers[i])
	}
}

// --- registry handlers ---

// HandleRegistryGlobal binds host globals.
func (b *Backend) HandleRegistryGlobal(ev wl.RegistryGlobalEvent) {
	switch ev.Interface {
	case "wl_compositor":
		b.compositor = wlclient.RegistryBindCompositorInterface(b.registry, ev.Name, 1)
	case "xdg_wm_base":
		b.shell = wlclient.RegistryBindWmBaseInterface(b.registry, ev.Name, 1)
		xdg.WmBaseAddListener(b.shell, b)
	case "wl_shm":
		b.shm = wlclient.RegistryBindShmInterface(b.registry, ev.Name, 1)
		wlclient.ShmAddListener(b.shm, b)
	case "wl_seat":
		b.seat = wlclient.RegistryBindSeatInterface(b.registry, ev.Name, 5)
		wlclient.SeatAddListener(b.seat, b)
	}
}

// HandleRegistryGlobalRemove is unused.
func (b *Backend) HandleRegistryGlobalRemove(wl.RegistryGlobalRemoveEvent) {}

// HandleShmFormat notes supported shm formats.
func (b *Backend) HandleShmFormat(ev wl.ShmFormatEvent) {
	if ev.Format == wl.ShmFormatXrgb8888 {
		b.hasXrgb = true
	}
}

// HandleWmBasePing answers host pings.
func (b *Backend) HandleWmBasePing(ev xdg.WmBasePingEvent) {
	_ = b.shell.Pong(ev.Serial)
}

// HandleSeatCapabilities grabs the host pointer when it appears.
func (b *Backend) HandleSeatCapabilities(ev wl.SeatCapabilitiesEvent) {
	const capPointer = 1
	if ev.Capabilities&capPointer != 0 && b.pointer == nil {
		p, err := b.seat.GetPointer()
		if err == nil {
			b.pointer = p
			wlclient.PointerAddListener(p, b)
		}
	}
}

// HandleSeatName is unused.
func (b *Backend) HandleSeatName(wl.SeatNameEvent) {}

// --- xdg window handlers ---

// HandleSurfaceConfigure acks host configures and re-arms the frame
// callback (the host may have paused frames while occluded).
func (b *Backend) HandleSurfaceConfigure(ev xdg.SurfaceConfigureEvent) {
	_ = b.xdgSurf.AckConfigure(ev.Serial)
	b.mu.Lock()
	b.pending = nil
	b.mu.Unlock()
	b.RequestFrame()
}

// HandleToplevelConfigure tracks host window resizes.
func (b *Backend) HandleToplevelConfigure(ev xdg.ToplevelConfigureEvent) {
	if ev.Width <= 0 || ev.Height <= 0 {
		return
	}
	if ev.Width == b.W && ev.Height == b.H {
		return
	}
	b.W, b.H = ev.Width, ev.Height
	if b.OnResize != nil {
		b.OnResize(ev.Width, ev.Height)
	}
}

// HandleToplevelClose forwards host close requests.
func (b *Backend) HandleToplevelClose(xdg.ToplevelCloseEvent) {
	if b.OnClose != nil {
		b.OnClose()
	}
}

// --- buffer / frame handlers ---

// HandleBufferRelease marks a host buffer reusable.
func (hb *hostBuffer) HandleBufferRelease(wl.BufferReleaseEvent) {
	hb.busy = false
}

// HandleCallbackDone drives the frame loop.
func (b *Backend) HandleCallbackDone(ev wl.CallbackDoneEvent) {
	b.mu.Lock()
	if b.callback == ev.C {
		b.callback = nil
	}
	b.mu.Unlock()
	if b.OnFrame != nil {
		b.OnFrame(ev.CallbackData)
	}
}

// --- pointer handlers ---

// HandlePointerEnter forwards the initial pointer position.
func (b *Backend) HandlePointerEnter(ev wl.PointerEnterEvent) {
	if b.OnMotion != nil {
		b.OnMotion(float64(ev.SurfaceX), float64(ev.SurfaceY), 0)
	}
}

// HandlePointerLeave is unused.
func (b *Backend) HandlePointerLeave(wl.PointerLeaveEvent) {}

// HandlePointerMotion forwards pointer motion.
func (b *Backend) HandlePointerMotion(ev wl.PointerMotionEvent) {
	if b.OnMotion != nil {
		b.OnMotion(float64(ev.SurfaceX), float64(ev.SurfaceY), ev.Time)
	}
}

// HandlePointerButton forwards pointer buttons.
func (b *Backend) HandlePointerButton(ev wl.PointerButtonEvent) {
	if b.OnButton != nil {
		b.OnButton(ev.Button, ev.State, ev.Time)
	}
}

// HandlePointerAxis forwards scroll events.
func (b *Backend) HandlePointerAxis(ev wl.PointerAxisEvent) {
	if b.OnAxis != nil {
		b.OnAxis(ev.Axis, float64(ev.Value), ev.Time)
	}
}

// HandlePointerFrame is unused.
func (b *Backend) HandlePointerFrame(wl.PointerFrameEvent) {}

// HandlePointerAxisSource is unused.
func (b *Backend) HandlePointerAxisSource(wl.PointerAxisSourceEvent) {}

// HandlePointerAxisStop is unused.
func (b *Backend) HandlePointerAxisStop(wl.PointerAxisStopEvent) {}

// HandlePointerAxisDiscrete is unused.
func (b *Backend) HandlePointerAxisDiscrete(wl.PointerAxisDiscreteEvent) {}
