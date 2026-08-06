// Package drmb is the full-session backend: it drives a DRM/KMS output
// directly, reads pointer and keyboard input from evdev, handles VT
// switching, and draws a software cursor over the composited frame.
package drmb

import (
	"log"
	"sync"

	"github.com/xlsft/kinu/package/compositor/drm"
	"github.com/xlsft/kinu/package/compositor/evdev"
	"github.com/xlsft/kinu/package/compositor/output"
)

// Backend is a DRM/KMS session backend.
//
// Frame callbacks are invoked from the event loop goroutine (Run),
// pointer callbacks from the evdev reader goroutines. Present may be
// called from any goroutine.
type Backend struct {
	cb   output.Callbacks
	dev  *drm.Device
	vt   *vt
	ptrs []*evdev.Device
	kbds []*evdev.Device

	w, h int32

	mu      sync.Mutex // guards the fields below
	lastFB  []byte     // last composited frame, without the cursor
	scratch []byte     // lastFB plus cursor, handed to drm.Present
	px, py  float64    // pointer position in output coordinates
}

// Open starts a DRM session on devicePath (e.g. /dev/dri/card0) using
// ttyPath for VT setup. VT setup and pointer discovery failures are
// logged and skipped; a display failure is fatal.
func Open(devicePath, ttyPath string) (*Backend, error) {
	dev, err := drm.Open(devicePath)
	if err != nil {
		return nil, err
	}
	w, h := dev.Size()
	b := &Backend{
		dev:     dev,
		w:       w,
		h:       h,
		lastFB:  make([]byte, int(w*h)*4),
		scratch: make([]byte, int(w*h)*4),
		px:      float64(w) / 2,
		py:      float64(h) / 2,
	}

	v, err := setupVT(ttyPath, b.onVTRelease, b.onVTAcquire)
	if err != nil {
		log.Printf("drmb: vt setup: %v (VT switching disabled)", err)
	} else {
		b.vt = v
	}

	ptrs, kbds, err := evdev.Scan()
	if err != nil {
		log.Printf("drmb: evdev scan: %v", err)
	}
	b.ptrs = ptrs
	if len(ptrs) == 0 {
		log.Printf("drmb: no pointer devices found")
	}
	b.kbds = kbds
	if len(kbds) == 0 {
		log.Printf("drmb: no keyboard devices found")
	}
	return b, nil
}

// Size returns the output size in pixels.
func (b *Backend) Size() (w, h int32) { return b.w, b.h }

// SetCallbacks installs the event callbacks.
func (b *Backend) SetCallbacks(cb *output.Callbacks) { b.cb = *cb }

// Present shows a composited xrgb8888 framebuffer with the software
// cursor drawn on top. The caller's fb is never mutated. It returns
// false while a page flip is still pending.
func (b *Backend) Present(fb []byte) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(fb) != len(b.lastFB) {
		return false
	}
	copy(b.lastFB, fb)
	copy(b.scratch, fb)
	compositeCursor(b.scratch, int(b.w), int(b.h), int(b.px), int(b.py))
	return b.dev.Present(b.scratch)
}

// RequestFrame asks for a Frame callback when idle, keeping the render
// loop alive between paints.
func (b *Backend) RequestFrame() { b.dev.RequestFlip() }

// Run starts the input readers and drives the frame loop: each
// completed page flip produces one Frame callback.
func (b *Backend) Run() {
	for _, p := range b.ptrs {
		go p.Run(evdev.PointerEvents{
			Motion: b.onRelMotion,
			Button: b.onButton,
			Axis:   b.onAxis,
		})
	}
	for _, k := range b.kbds {
		go k.RunKeyboard(evdev.KeyboardEvents{Key: b.onKey})
	}
	for {
		ms := b.dev.WaitFlip()
		if b.cb.Frame != nil {
			b.cb.Frame(ms)
		}
	}
}

// Close tears down input devices, the VT state, and the DRM device.
func (b *Backend) Close() {
	for _, p := range b.ptrs {
		p.Close()
	}
	for _, k := range b.kbds {
		k.Close()
	}
	if b.vt != nil {
		b.vt.restore()
	}
	b.dev.Close()
}

// --- evdev pointer input (reader goroutines) ---

func (b *Backend) onRelMotion(dx, dy float64, time uint32) {
	b.mu.Lock()
	b.px = clamp(b.px+dx, 0, float64(b.w-1))
	b.py = clamp(b.py+dy, 0, float64(b.h-1))
	x, y := b.px, b.py
	b.mu.Unlock()

	if b.cb.Motion != nil {
		b.cb.Motion(x, y, time)
	}
	// The cursor moved without a new frame: re-present the last frame
	// with the cursor at the new position (no-op while a flip is
	// pending).
	b.Present(b.lastFB)
}

func (b *Backend) onButton(button, state uint32, time uint32) {
	if b.cb.Button != nil {
		b.cb.Button(button, state, time)
	}
}

func (b *Backend) onAxis(axis uint32, value float64, time uint32) {
	if b.cb.Axis != nil {
		b.cb.Axis(axis, value, time)
	}
}

// --- evdev keyboard input (reader goroutines) ---

func (b *Backend) onKey(key, state uint32, time uint32) {
	if b.cb.Key != nil {
		b.cb.Key(key, state, time)
	}
}

// --- VT switching (signal goroutine) ---

// onVTRelease drops DRM mastership and acknowledges the switch away.
func (b *Backend) onVTRelease() {
	if err := b.dev.DropMaster(); err != nil {
		log.Printf("drmb: drop master: %v", err)
	}
	if b.vt != nil {
		b.vt.kdMode(kdText)
		b.vt.relDisp()
	}
}

// onVTAcquire acknowledges the switch back, re-acquires mastership, and
// forces a redraw.
func (b *Backend) onVTAcquire() {
	if b.vt != nil {
		b.vt.relDisp()
	}
	if err := b.dev.SetMaster(); err != nil {
		log.Printf("drmb: set master: %v", err)
	}
	if b.vt != nil {
		b.vt.kdMode(kdGraphics)
	}
	b.Present(b.lastFB)
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
