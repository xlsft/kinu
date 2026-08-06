// Package drm implements a minimal KMS display driver in pure Go: it
// talks to /dev/dri/cardN directly with ioctls (no libdrm), picks the
// first connected connector and its preferred mode, and presents
// xrgb8888 frames through dumb buffers and page flips.
package drm

import (
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"os"
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Ioctl request numbers (Linux drm.h / drm_mode.h). The size nibble of
// each _IOWR matches the mirrored struct below; see the compile-time
// size checks at the bottom of the struct section.
const (
	ioctlSetMaster  = 0x641E
	ioctlDropMaster = 0x641F

	ioctlModeGetResources = 0xC04064A0
	ioctlModeGetCRTC      = 0xC06864A1
	ioctlModeSetCRTC      = 0xC06864A2
	ioctlModeGetEncoder   = 0xC01464A6
	ioctlModeGetConnector = 0xC05064A7
	ioctlModeAddFB        = 0xC01C64AE
	ioctlModeRmFB         = 0xC00464AF
	ioctlModePageFlip     = 0xC01864B0
	ioctlModeCreateDumb   = 0xC02064B2
	ioctlModeMapDumb      = 0xC01064B3
	ioctlModeDestroyDumb  = 0xC00464B4
)

const (
	eventFlipComplete = 0x02 // DRM_EVENT_FLIP_COMPLETE

	modePageFlipEvent = 0x01 // DRM_MODE_PAGE_FLIP_EVENT
	modeConnected     = 1    // DRM_MODE_CONNECTED
	modeTypePreferred = 1 << 3
)

// cardRes mirrors struct drm_mode_card_res.
type cardRes struct {
	fbIDPtr         uint64
	crtcIDPtr       uint64
	connectorIDPtr  uint64
	encoderIDPtr    uint64
	countFbs        uint32
	countCrtcs      uint32
	countConnectors uint32
	countEncoders   uint32
	minWidth        uint32
	maxWidth        uint32
	minHeight       uint32
	maxHeight       uint32
}

// modeInfo mirrors struct drm_mode_modeinfo.
type modeInfo struct {
	clock uint32

	hdisplay   uint16
	hsyncStart uint16
	hsyncEnd   uint16
	htotal     uint16
	hskew      uint16

	vdisplay   uint16
	vsyncStart uint16
	vsyncEnd   uint16
	vtotal     uint16
	vscan      uint16

	vrefresh uint32
	flags    uint32
	typ      uint32
	name     [32]byte
}

// crtc mirrors struct drm_mode_crtc.
type crtc struct {
	setConnectorsPtr uint64
	countConnectors  uint32
	crtcID           uint32
	fbID             uint32
	x                uint32
	y                uint32
	gammaValid       uint32
	modeValid        uint32
	mode             modeInfo
}

// getConnector mirrors struct drm_mode_get_connector.
type getConnector struct {
	encodersPtr     uint64
	modesPtr        uint64
	propsPtr        uint64
	propValuesPtr   uint64
	countModes      uint32
	countProps      uint32
	countEncoders   uint32
	encoderID       uint32
	connectorID     uint32
	connectorType   uint32
	connectorTypeID uint32
	connection      uint32
	mmWidth         uint32
	mmHeight        uint32
	subpixel        uint32
	pad             uint32
}

// getEncoder mirrors struct drm_mode_get_encoder.
type getEncoder struct {
	encoderID      uint32
	encoderType    uint32
	crtcID         uint32
	possibleCrtcs  uint32
	possibleClones uint32
}

// createDumb mirrors struct drm_mode_create_dumb.
type createDumb struct {
	height uint32
	width  uint32
	bpp    uint32
	flags  uint32
	handle uint32
	pitch  uint32
	size   uint64
}

// mapDumb mirrors struct drm_mode_map_dumb.
type mapDumb struct {
	handle uint32
	pad    uint32
	offset uint64
}

// fbCmd mirrors struct drm_mode_fb_cmd.
type fbCmd struct {
	fbID   uint32
	width  uint32
	height uint32
	pitch  uint32
	bpp    uint32
	depth  uint32
	handle uint32
}

// crtcPageFlip mirrors struct drm_mode_crtc_page_flip.
type crtcPageFlip struct {
	crtcID   uint32
	fbID     uint32
	flags    uint32
	reserved uint32
	userData uint64
}

// Compile-time size checks: each struct must match the size nibble of
// its ioctl request number.
var (
	_ [unsafe.Sizeof(cardRes{})]byte      = [64]byte{}
	_ [unsafe.Sizeof(modeInfo{})]byte     = [68]byte{}
	_ [unsafe.Sizeof(crtc{})]byte         = [104]byte{}
	_ [unsafe.Sizeof(getConnector{})]byte = [80]byte{}
	_ [unsafe.Sizeof(getEncoder{})]byte   = [20]byte{}
	_ [unsafe.Sizeof(createDumb{})]byte   = [32]byte{}
	_ [unsafe.Sizeof(mapDumb{})]byte      = [16]byte{}
	_ [unsafe.Sizeof(fbCmd{})]byte        = [28]byte{}
	_ [unsafe.Sizeof(crtcPageFlip{})]byte = [24]byte{}
)

// Device is an open DRM/KMS device driving one connector/crtc pair with
// two dumb buffers flipped back and forth.
//
// Present and RequestFlip may be called from any goroutine; WaitFlip is
// called from the backend event loop.
type Device struct {
	fd *os.File

	connID  uint32
	connEnc uint32 // the connector's current encoder (if any)
	crtcID  uint32
	saved   crtc // crtc state to restore on Close
	mode    modeInfo

	bufs [2]dumbBuffer

	mu          sync.Mutex // guards the fields below
	back        int        // bufs index drawn into and flipped next
	flipped     int        // bufs index of the pending flip
	flipPending bool
}

type dumbBuffer struct {
	handle uint32
	fbID   uint32
	pitch  uint32
	data   []byte
}

// Open opens the DRM device at path, becomes DRM master (logs a warning
// and continues if that fails with EPERM), picks the first connected
// connector with modes and its preferred mode (fallback: first mode),
// and modesets its encoder's crtc (fallback: first crtc) to that mode.
func Open(path string) (dev *Device, err error) {
	f, err := os.OpenFile(path, os.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("drm: open %s: %w", path, err)
	}
	d := &Device{fd: f}
	defer func() {
		if err != nil {
			d.destroyBuffers()
			f.Close()
		}
	}()

	if err := d.SetMaster(); err != nil {
		if !errors.Is(err, unix.EPERM) {
			return nil, fmt.Errorf("drm: set master: %w", err)
		}
		log.Printf("drm: SET_MASTER: %v (continuing without mastership)", err)
	}

	crtcs, conns, err := d.resources()
	if err != nil {
		return nil, err
	}

	if err := d.pickMode(conns); err != nil {
		return nil, err
	}
	if err := d.pickCRTC(crtcs); err != nil {
		return nil, err
	}

	// Save the current crtc state for restore on Close.
	d.saved.crtcID = d.crtcID
	if err := d.ioctl(ioctlModeGetCRTC, unsafe.Pointer(&d.saved)); err != nil {
		return nil, fmt.Errorf("drm: get crtc: %w", err)
	}

	w, h := uint32(d.mode.hdisplay), uint32(d.mode.vdisplay)
	for i := range d.bufs {
		if err := d.createBuffer(&d.bufs[i], w, h); err != nil {
			return nil, fmt.Errorf("drm: create dumb buffer: %w", err)
		}
	}

	if err := d.setCRTC(d.bufs[d.back].fbID, &d.mode); err != nil {
		return nil, fmt.Errorf("drm: set crtc: %w", err)
	}

	log.Printf("drm: %s: %dx%d@%d connector %d crtc %d",
		path, w, h, d.Refresh(), d.connID, d.crtcID)
	return d, nil
}

// resources returns the device's crtc and connector ids (two-call
// pattern: first read counts, then fill the arrays).
func (d *Device) resources() (crtcs, conns []uint32, err error) {
	var res cardRes
	if err := d.ioctl(ioctlModeGetResources, unsafe.Pointer(&res)); err != nil {
		return nil, nil, fmt.Errorf("drm: get resources: %w", err)
	}
	if res.countCrtcs == 0 || res.countConnectors == 0 {
		return nil, nil, errors.New("drm: device has no crtcs/connectors")
	}
	crtcs = make([]uint32, res.countCrtcs)
	conns = make([]uint32, res.countConnectors)
	res.crtcIDPtr = uint64(uintptr(unsafe.Pointer(&crtcs[0])))
	res.connectorIDPtr = uint64(uintptr(unsafe.Pointer(&conns[0])))
	if err := d.ioctl(ioctlModeGetResources, unsafe.Pointer(&res)); err != nil {
		return nil, nil, fmt.Errorf("drm: get resources: %w", err)
	}
	if int(res.countCrtcs) < len(crtcs) {
		crtcs = crtcs[:res.countCrtcs]
	}
	if int(res.countConnectors) < len(conns) {
		conns = conns[:res.countConnectors]
	}
	return crtcs, conns, nil
}

// pickMode selects the first connected connector that has modes and its
// preferred mode (fallback: first mode).
func (d *Device) pickMode(conns []uint32) error {
	for _, id := range conns {
		modes, err := d.connectorModes(id)
		if err != nil {
			log.Printf("drm: connector %d: %v", id, err)
			continue
		}
		if len(modes) == 0 {
			continue
		}
		d.connID = id
		d.mode = modes[0]
		for _, m := range modes {
			if m.typ&modeTypePreferred != 0 {
				d.mode = m
				break
			}
		}
		return nil
	}
	return errors.New("drm: no connected connector with modes")
}

// connectorModes returns the modes of a connector, or nil when it is
// not connected or has none. It also records the connector's current
// encoder id for pickCRTC.
func (d *Device) connectorModes(id uint32) ([]modeInfo, error) {
	var c getConnector
	c.connectorID = id
	if err := d.ioctl(ioctlModeGetConnector, unsafe.Pointer(&c)); err != nil {
		return nil, err
	}
	if c.connection != modeConnected || c.countModes == 0 {
		return nil, nil
	}
	modes := make([]modeInfo, c.countModes)
	c.modesPtr = uint64(uintptr(unsafe.Pointer(&modes[0])))
	if err := d.ioctl(ioctlModeGetConnector, unsafe.Pointer(&c)); err != nil {
		return nil, err
	}
	if int(c.countModes) < len(modes) {
		modes = modes[:c.countModes]
	}
	d.connEnc = c.encoderID
	return modes, nil
}

// pickCRTC selects the crtc of the connector's current encoder, falling
// back to the first crtc of the device.
func (d *Device) pickCRTC(crtcs []uint32) error {
	if d.connEnc != 0 {
		var enc getEncoder
		enc.encoderID = d.connEnc
		if err := d.ioctl(ioctlModeGetEncoder, unsafe.Pointer(&enc)); err != nil {
			log.Printf("drm: get encoder %d: %v", d.connEnc, err)
		} else {
			d.crtcID = enc.crtcID
		}
	}
	if d.crtcID == 0 && len(crtcs) > 0 {
		d.crtcID = crtcs[0]
	}
	if d.crtcID == 0 {
		return errors.New("drm: no crtc available")
	}
	return nil
}

// createBuffer allocates one dumb buffer, registers it as a framebuffer,
// and mmaps it.
func (d *Device) createBuffer(buf *dumbBuffer, w, h uint32) error {
	cr := createDumb{height: h, width: w, bpp: 32}
	if err := d.ioctl(ioctlModeCreateDumb, unsafe.Pointer(&cr)); err != nil {
		return err
	}
	buf.handle = cr.handle
	buf.pitch = cr.pitch

	fb := fbCmd{width: w, height: h, pitch: cr.pitch, bpp: 32, depth: 24, handle: cr.handle}
	if err := d.ioctl(ioctlModeAddFB, unsafe.Pointer(&fb)); err != nil {
		return err
	}
	buf.fbID = fb.fbID

	mp := mapDumb{handle: cr.handle}
	if err := d.ioctl(ioctlModeMapDumb, unsafe.Pointer(&mp)); err != nil {
		return err
	}
	data, err := unix.Mmap(int(d.fd.Fd()), int64(mp.offset), int(cr.size),
		unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
	if err != nil {
		return err
	}
	buf.data = data
	return nil
}

// setCRTC modesets the crtc to mode m displaying framebuffer fbID.
func (d *Device) setCRTC(fbID uint32, m *modeInfo) error {
	c := crtc{
		setConnectorsPtr: uint64(uintptr(unsafe.Pointer(&d.connID))),
		countConnectors:  1,
		crtcID:           d.crtcID,
		fbID:             fbID,
		modeValid:        1,
	}
	if m != nil {
		c.mode = *m
	}
	return d.ioctl(ioctlModeSetCRTC, unsafe.Pointer(&c))
}

// pageFlip queues a page flip to fbID with a completion event.
// Caller holds d.mu.
func (d *Device) pageFlip(fbID uint32) error {
	flip := crtcPageFlip{
		crtcID:   d.crtcID,
		fbID:     fbID,
		flags:    modePageFlipEvent,
		userData: 1,
	}
	return d.ioctl(ioctlModePageFlip, unsafe.Pointer(&flip))
}

// Size returns the current mode's size in pixels.
func (d *Device) Size() (w, h int32) {
	return int32(d.mode.hdisplay), int32(d.mode.vdisplay)
}

// Refresh returns the mode's refresh rate in Hz (60 if unknown).
func (d *Device) Refresh() int {
	if d.mode.vrefresh == 0 {
		return 60
	}
	return int(d.mode.vrefresh)
}

// Present copies fb (xrgb8888, tightly packed Size()*4 bytes) into the
// back dumb buffer and queues a page flip to it. It returns false when
// a flip is still pending; the caller retries on the next frame.
func (d *Device) Present(fb []byte) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.flipPending {
		return false
	}
	w, h := int(d.mode.hdisplay), int(d.mode.vdisplay)
	if len(fb) < w*h*4 {
		return false
	}
	buf := &d.bufs[d.back]
	if int(buf.pitch) == w*4 {
		copy(buf.data, fb[:w*h*4])
	} else {
		for y := 0; y < h; y++ {
			copy(buf.data[y*int(buf.pitch):], fb[y*w*4:(y+1)*w*4])
		}
	}
	if err := d.pageFlip(buf.fbID); err != nil {
		log.Printf("drm: page flip: %v", err)
		return false
	}
	d.flipped = d.back
	d.flipPending = true
	return true
}

// RequestFlip queues a flip of the current front buffer when no flip is
// pending, producing a vblank event that keeps the frame chain alive.
func (d *Device) RequestFlip() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.flipPending {
		return
	}
	if err := d.pageFlip(d.bufs[d.back^1].fbID); err != nil {
		log.Printf("drm: page flip: %v", err)
		return
	}
	d.flipped = d.back ^ 1
	d.flipPending = true
}

// FlipPending reports whether a page flip is still awaiting completion.
func (d *Device) FlipPending() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.flipPending
}

// WaitFlip blocks until a page flip completes and returns its timestamp
// in milliseconds. It is called by the backend event loop.
func (d *Device) WaitFlip() (timeMS uint32) {
	fds := []unix.PollFd{{Fd: int32(d.fd.Fd()), Events: unix.POLLIN}}
	for {
		n, err := unix.Poll(fds, -1)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			log.Printf("drm: poll: %v", err)
			return 0
		}
		if n > 0 {
			break
		}
	}

	var buf [256]byte
	n, err := d.fd.Read(buf[:])
	if err != nil {
		log.Printf("drm: read: %v", err)
		return 0
	}

	var ms uint32
	for off := 0; off+8 <= n; {
		typ := binary.LittleEndian.Uint32(buf[off:])
		length := int(binary.LittleEndian.Uint32(buf[off+4:]))
		if length < 8 || off+length > n {
			break
		}
		// drm_event_vblank: type/length, user_data, tv_sec, tv_usec, ...
		if typ == eventFlipComplete && length >= 24 {
			sec := binary.LittleEndian.Uint32(buf[off+16:])
			usec := binary.LittleEndian.Uint32(buf[off+20:])
			ms = sec*1000 + usec/1000
			d.mu.Lock()
			d.flipPending = false
			if d.flipped == d.back {
				// The back buffer went on screen; draw into the
				// other one next.
				d.back ^= 1
			}
			d.mu.Unlock()
		}
		off += length
	}
	return ms
}

// SetMaster makes the device DRM master (required for modeset/flip).
func (d *Device) SetMaster() error {
	return d.ioctl(ioctlSetMaster, nil)
}

// DropMaster releases DRM mastership (VT switch away).
func (d *Device) DropMaster() error {
	return d.ioctl(ioctlDropMaster, nil)
}

// Close restores the saved crtc state, drops mastership, and releases
// the dumb buffers and the device fd.
func (d *Device) Close() {
	if d.saved.modeValid != 0 {
		d.saved.setConnectorsPtr = uint64(uintptr(unsafe.Pointer(&d.connID)))
		d.saved.countConnectors = 1
		if err := d.ioctl(ioctlModeSetCRTC, unsafe.Pointer(&d.saved)); err != nil {
			log.Printf("drm: restore crtc: %v", err)
		}
	}
	if err := d.DropMaster(); err != nil {
		log.Printf("drm: drop master: %v", err)
	}
	d.destroyBuffers()
	_ = d.fd.Close()
}

// destroyBuffers unmaps and destroys both dumb buffers.
func (d *Device) destroyBuffers() {
	for i := range d.bufs {
		buf := &d.bufs[i]
		if buf.data != nil {
			_ = unix.Munmap(buf.data)
			buf.data = nil
		}
		if buf.fbID != 0 {
			_ = d.ioctl(ioctlModeRmFB, unsafe.Pointer(&buf.fbID))
			buf.fbID = 0
		}
		if buf.handle != 0 {
			_ = d.ioctl(ioctlModeDestroyDumb, unsafe.Pointer(&buf.handle))
			buf.handle = 0
		}
	}
}

// ioctl issues a raw ioctl on the device fd.
func (d *Device) ioctl(req uint, arg unsafe.Pointer) error {
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, d.fd.Fd(), uintptr(req), uintptr(arg))
	if errno != 0 {
		return errno
	}
	return nil
}
