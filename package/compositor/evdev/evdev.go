// Package evdev reads pointer and keyboard input from Linux evdev
// device nodes (/dev/input/eventN): relative motion, buttons, scroll
// wheels, and key presses.
package evdev

import (
	"encoding/binary"
	"fmt"
	"log"
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	evSyn = 0 // EV_SYN
	evKey = 1 // EV_KEY
	evRel = 2 // EV_REL
	evAbs = 3 // EV_ABS

	relX      = 0 // REL_X
	relY      = 1 // REL_Y
	relHWheel = 6 // REL_HWHEEL
	relWheel  = 8 // REL_WHEEL

	absX = 0 // ABS_X

	btnLeft = 0x110 // BTN_LEFT
	btnMax  = 0x117 // BTN_TASK: end of the pointer button range

	keyA     = 30    // KEY_A: used to recognize keyboards
	keyEnter = 28    // KEY_ENTER: used to recognize keyboards
	keyMax   = 0x120 // above this: consumer/system control keys, not forwarded

	axisVertical   = 0 // wl_pointer axis: vertical
	axisHorizontal = 1 // wl_pointer axis: horizontal

	// axisStep is the pixel value reported per wheel detent.
	axisStep = 15

	// inputEventSize is sizeof(struct input_event) on 64-bit Linux:
	// int64 sec, int64 usec, u16 type, u16 code, i32 value.
	inputEventSize = 24
)

// Ioctl request numbers (Linux input.h). EVIOCGBIT(ev, 96) reads a
// 96-byte capability bitmask, EVIOCGNAME(256) the device name.
const (
	eviocgBitTypes = 0x80604520 // EVIOCGBIT(EV_SYN, 96): event types
	eviocgBitKey   = 0x80604521 // EVIOCGBIT(EV_KEY, 96)
	eviocgBitRel   = 0x80604522 // EVIOCGBIT(EV_REL, 96)
	eviocgBitAbs   = 0x80604523 // EVIOCGBIT(EV_ABS, 96)
	eviocgName     = 0x81004506 // EVIOCGNAME(256)
)

// PointerEvents delivers pointer input from a Device. Any field may be
// nil. Times are kernel monotonic milliseconds from the event timeval.
type PointerEvents struct {
	// Motion fires on relative motion, batched per SYN_REPORT.
	Motion func(dx, dy float64, time uint32)
	// Button fires on button press/release (BTN_* codes, state 1/0).
	Button func(button, state uint32, time uint32)
	// Axis fires on scroll (axis 0=vertical, 1=horizontal), value in
	// steps of 15 pixels.
	Axis func(axis uint32, value float64, time uint32)
}

// Device is an open evdev input device.
type Device struct {
	fd   *os.File
	path string
	name string
	kind int
}

// Device kinds.
const (
	kindPointer = iota
	kindKeyboard
)

// Scan probes /dev/input/event0..63 and classifies every usable device.
// A device is pointer-like when its EV_KEY capabilities include BTN_LEFT
// and it has REL_X (relative) or ABS_X (absolute) axes; keyboard-like
// when it has KEY_A and KEY_ENTER but not BTN_LEFT. Missing or
// unreadable nodes are skipped.
func Scan() (pointers, keyboards []*Device, err error) {
	for i := 0; i < 64; i++ {
		path := fmt.Sprintf("/dev/input/event%d", i)
		d, err := openDevice(path)
		if err != nil || d == nil {
			continue
		}
		log.Printf("evdev: using %s (%s)", path, d.name)
		switch d.kind {
		case kindPointer:
			pointers = append(pointers, d)
		case kindKeyboard:
			keyboards = append(keyboards, d)
		}
	}
	return pointers, keyboards, nil
}

// openDevice opens path and returns it as a Device when it looks like a
// pointer or a keyboard, or nil (closing the fd) when it looks like
// neither.
func openDevice(path string) (*Device, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}

	var types, keys, rel, abs [96]byte
	if err := ioctl(f.Fd(), eviocgBitTypes, unsafe.Pointer(&types[0])); err != nil {
		f.Close()
		return nil, err
	}
	if !bit(types[:], evKey) {
		f.Close()
		return nil, nil
	}
	if err := ioctl(f.Fd(), eviocgBitKey, unsafe.Pointer(&keys[0])); err != nil {
		f.Close()
		return nil, err
	}
	if bit(types[:], evRel) {
		_ = ioctl(f.Fd(), eviocgBitRel, unsafe.Pointer(&rel[0]))
	}
	if bit(types[:], evAbs) {
		_ = ioctl(f.Fd(), eviocgBitAbs, unsafe.Pointer(&abs[0]))
	}

	kind := -1
	switch {
	case bit(keys[:], btnLeft) && (bit(rel[:], relX) || bit(abs[:], absX)):
		kind = kindPointer
	case bit(keys[:], keyA) && bit(keys[:], keyEnter) && !bit(keys[:], btnLeft):
		kind = kindKeyboard
	default:
		f.Close()
		return nil, nil
	}

	var nameBuf [256]byte
	name := path
	if err := ioctl(f.Fd(), eviocgName, unsafe.Pointer(&nameBuf[0])); err == nil {
		if n := indexByte(nameBuf[:], 0); n > 0 {
			name = string(nameBuf[:n])
		}
	}
	return &Device{fd: f, path: path, name: name, kind: kind}, nil
}

// Name returns the device name reported by EVIOCGNAME.
func (d *Device) Name() string { return d.name }

// Run reads and dispatches input events until the fd fails or is
// closed. Relative deltas accumulate until SYN_REPORT, then flush.
func (d *Device) Run(ev PointerEvents) {
	var buf [inputEventSize * 32]byte
	var dx, dy, wheel, hwheel int32
	for {
		n, err := d.fd.Read(buf[:])
		if err != nil {
			log.Printf("evdev: %s: %v", d.path, err)
			return
		}
		for off := 0; off+inputEventSize <= n; off += inputEventSize {
			sec := int64(binary.LittleEndian.Uint64(buf[off:]))
			usec := int64(binary.LittleEndian.Uint64(buf[off+8:]))
			typ := binary.LittleEndian.Uint16(buf[off+16:])
			code := binary.LittleEndian.Uint16(buf[off+18:])
			val := int32(binary.LittleEndian.Uint32(buf[off+20:]))
			time := uint32(sec*1000 + usec/1000)

			switch typ {
			case evSyn:
				if (dx != 0 || dy != 0) && ev.Motion != nil {
					ev.Motion(float64(dx), float64(dy), time)
				}
				if wheel != 0 && ev.Axis != nil {
					ev.Axis(axisVertical, float64(wheel*axisStep), time)
				}
				if hwheel != 0 && ev.Axis != nil {
					ev.Axis(axisHorizontal, float64(hwheel*axisStep), time)
				}
				dx, dy, wheel, hwheel = 0, 0, 0, 0
			case evRel:
				switch code {
				case relX:
					dx += val
				case relY:
					dy += val
				case relWheel:
					wheel += val
				case relHWheel:
					hwheel += val
				}
			case evKey:
				if code >= btnLeft && code <= btnMax && ev.Button != nil {
					ev.Button(uint32(code), uint32(val), time)
				}
			}
		}
	}
}

// KeyboardEvents delivers key input from a Device. Any field may be
// nil. Times are kernel monotonic milliseconds from the event timeval.
type KeyboardEvents struct {
	// Key fires on key press/release (evdev code, state 1/0). Autorepeat
	// events (value 2) are dropped.
	Key func(key, state uint32, time uint32)
}

// RunKeyboard reads and dispatches EV_KEY events until the fd fails or
// is closed. Key codes below keyMax are forwarded with their state;
// autorepeat (value 2) is dropped.
func (d *Device) RunKeyboard(ev KeyboardEvents) {
	var buf [inputEventSize * 32]byte
	for {
		n, err := d.fd.Read(buf[:])
		if err != nil {
			log.Printf("evdev: %s: %v", d.path, err)
			return
		}
		for off := 0; off+inputEventSize <= n; off += inputEventSize {
			sec := int64(binary.LittleEndian.Uint64(buf[off:]))
			usec := int64(binary.LittleEndian.Uint64(buf[off+8:]))
			typ := binary.LittleEndian.Uint16(buf[off+16:])
			code := binary.LittleEndian.Uint16(buf[off+18:])
			val := int32(binary.LittleEndian.Uint32(buf[off+20:]))
			time := uint32(sec*1000 + usec/1000)

			if typ == evKey && code < keyMax && val != 2 && ev.Key != nil {
				ev.Key(uint32(code), uint32(val), time)
			}
		}
	}
}

// Close closes the device fd, ending Run.
func (d *Device) Close() { _ = d.fd.Close() }

// bit reports whether bit n is set in an evdev capability bitmask.
func bit(mask []byte, n uint) bool {
	if int(n/8) >= len(mask) {
		return false
	}
	return mask[n/8]>>(n%8)&1 != 0
}

// indexByte returns the index of the first 0 byte, or -1.
func indexByte(b []byte, c byte) int {
	for i, x := range b {
		if x == c {
			return i
		}
	}
	return -1
}

// ioctl issues a raw ioctl on fd.
func ioctl(fd uintptr, req uint, arg unsafe.Pointer) error {
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, fd, uintptr(req), uintptr(arg))
	if errno != 0 {
		return errno
	}
	return nil
}
