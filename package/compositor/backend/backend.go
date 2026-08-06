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
	"golang.org/x/sys/unix"

	"github.com/xlsft/kinu/package/compositor/output"
)

// Backend is the host-side window the compositor renders into.
//
// Callbacks are invoked from the host dispatch goroutine (Run).
// Present may be called from any goroutine.
type Backend struct {
	cb output.Callbacks

	mu sync.Mutex // serializes host protocol requests

	display    *wl.Display
	registry   *wl.Registry
	compositor *wl.Compositor
	shell      *xdg.WmBase
	shm        *wl.Shm
	seat       *wl.Seat
	pointer    *wl.Pointer
	keyboard   *wl.Keyboard
	keymap     []byte // host keymap, captured from wl_keyboard.keymap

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

// Size returns the host window size in pixels.
func (b *Backend) Size() (int32, int32) { return b.W, b.H }

// SetCallbacks installs the event callbacks.
func (b *Backend) SetCallbacks(cb *output.Callbacks) { b.cb = *cb }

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
// should retry on the next Frame callback.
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

// HandleSeatCapabilities grabs the host pointer and keyboard when they
// appear.
func (b *Backend) HandleSeatCapabilities(ev wl.SeatCapabilitiesEvent) {
	const (
		capPointer  = 1
		capKeyboard = 2
	)
	if ev.Capabilities&capPointer != 0 && b.pointer == nil {
		p, err := b.seat.GetPointer()
		if err == nil {
			b.pointer = p
			wlclient.PointerAddListener(p, b)
		}
	}
	if ev.Capabilities&capKeyboard != 0 && b.keyboard == nil {
		k, err := b.seat.GetKeyboard()
		if err == nil {
			b.keyboard = k
			wlclient.KeyboardAddListener(k, b)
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
	if b.cb.Resize != nil {
		b.cb.Resize(ev.Width, ev.Height)
	}
}

// HandleToplevelClose forwards host close requests.
func (b *Backend) HandleToplevelClose(xdg.ToplevelCloseEvent) {
	if b.cb.Close != nil {
		b.cb.Close()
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
	if b.cb.Frame != nil {
		b.cb.Frame(ev.CallbackData)
	}
}

// --- pointer handlers ---

// HandlePointerEnter forwards the initial pointer position.
func (b *Backend) HandlePointerEnter(ev wl.PointerEnterEvent) {
	if b.cb.Motion != nil {
		b.cb.Motion(float64(ev.SurfaceX), float64(ev.SurfaceY), 0)
	}
}

// HandlePointerLeave is unused.
func (b *Backend) HandlePointerLeave(wl.PointerLeaveEvent) {}

// HandlePointerMotion forwards pointer motion.
func (b *Backend) HandlePointerMotion(ev wl.PointerMotionEvent) {
	if b.cb.Motion != nil {
		b.cb.Motion(float64(ev.SurfaceX), float64(ev.SurfaceY), ev.Time)
	}
}

// HandlePointerButton forwards pointer buttons.
func (b *Backend) HandlePointerButton(ev wl.PointerButtonEvent) {
	if b.cb.Button != nil {
		b.cb.Button(ev.Button, ev.State, ev.Time)
	}
}

// HandlePointerAxis forwards scroll events.
func (b *Backend) HandlePointerAxis(ev wl.PointerAxisEvent) {
	if b.cb.Axis != nil {
		b.cb.Axis(ev.Axis, float64(ev.Value), ev.Time)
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

// --- keyboard handlers ---

// Keymap returns the host compositor's XKB keymap, captured during
// Open's roundtrips (the host sends wl_keyboard.keymap right after the
// keyboard is bound). It returns nil if the host sent none yet.
func (b *Backend) Keymap() []byte { return b.keymap }

// HandleKeyboardKeymap captures the host keymap for forwarding to the
// compositor's own clients.
func (b *Backend) HandleKeyboardKeymap(ev wl.KeyboardKeymapEvent) {
	if ev.FdError != nil || ev.Format != wl.KeyboardKeymapFormatXkbV1 {
		return
	}
	fd := int(ev.Fd)
	defer unix.Close(fd)
	data := make([]byte, 0, ev.Size)
	var buf [4096]byte
	for uint32(len(data)) < ev.Size {
		n, err := unix.Read(fd, buf[:])
		if n > 0 {
			data = append(data, buf[:n]...)
		}
		if err != nil || n == 0 {
			break
		}
	}
	if len(data) > 0 {
		b.keymap = data
	}
}

// HandleKeyboardEnter is unused: comp computes its own focus.
func (b *Backend) HandleKeyboardEnter(wl.KeyboardEnterEvent) {}

// HandleKeyboardLeave is unused: comp computes its own focus.
func (b *Backend) HandleKeyboardLeave(wl.KeyboardLeaveEvent) {}

// HandleKeyboardKey forwards raw key codes; comp tracks modifiers and
// focus itself.
func (b *Backend) HandleKeyboardKey(ev wl.KeyboardKeyEvent) {
	if b.cb.Key != nil {
		b.cb.Key(ev.Key, ev.State, ev.Time)
	}
}

// HandleKeyboardModifiers is unused: comp tracks its own modifiers.
func (b *Backend) HandleKeyboardModifiers(wl.KeyboardModifiersEvent) {}

// HandleKeyboardRepeatInfo is unused: key repeat is not implemented.
func (b *Backend) HandleKeyboardRepeatInfo(wl.KeyboardRepeatInfoEvent) {}
