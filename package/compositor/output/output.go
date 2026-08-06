// Package output defines the interface between the compositor core and
// display backends (nested host window, DRM/KMS, ...).
package output

// Callbacks are invoked by a backend to deliver display and input events.
// All fields may be nil. Backends invoke callbacks from their own event
// goroutine(s); implementations must be safe for concurrent use.
type Callbacks struct {
	// Frame fires when the display is ready for the next frame.
	Frame func(time uint32)
	// Resize fires when the output mode changes.
	Resize func(w, h int32)
	// Motion fires on pointer motion, in output coordinates.
	Motion func(x, y float64, time uint32)
	// Button fires on pointer button press/release (state 1/0).
	Button func(button, state, time uint32)
	// Axis fires on scroll, value in pixels.
	Axis func(axis uint32, value float64, time uint32)
	// Key fires on key press/release (evdev scancode, state 1/0).
	Key func(key, state, time uint32)
	// Close fires when the session should terminate.
	Close func()
}

// Backend presents composited frames and delivers input.
type Backend interface {
	// Size returns the output size in pixels.
	Size() (w, h int32)
	// Present shows a composited xrgb8888 framebuffer (Size()*4 bytes).
	// It returns false when the display is not ready; the caller retries
	// on the next Frame callback.
	Present(fb []byte) bool
	// RequestFrame asks for a Frame callback when idle, keeping the
	// render loop alive between paints.
	RequestFrame()
	// SetCallbacks installs the event callbacks before Run.
	SetCallbacks(*Callbacks)
	// Run drives the backend event loop; it blocks until the session ends.
	Run()
}
