package drmb

import (
	"fmt"
	"os"
	"os/signal"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Console ioctl request numbers (Linux vt.h / kd.h). VT_GETMODE and
// VT_SETMODE take a vtMode pointer; the others take an int by value.
const (
	vtGetmode = 0x5601
	vtSetmode = 0x5602
	vtRelDisp = 0x5605
	vtProcess = 1 // VT_PROCESS: kernel asks before switching

	kdGetMode  = 0x4B3B
	kdSetMode  = 0x4B3A
	kdText     = 0
	kdGraphics = 1

	kdgkbMode = 0x4B44
	kdskbMode = 0x4B45
	kOff      = 4 // K_OFF: keyboard input goes nowhere
)

// vtMode mirrors struct vt_mode (8 bytes: 2 chars + 3 shorts, all
// naturally aligned, no padding).
type vtMode struct {
	mode   int8
	waitv  int8
	relsig int16
	acqsig int16
	frsig  int16
}

var _ [unsafe.Sizeof(vtMode{})]byte = [8]byte{}

// vt owns the controlling terminal while the DRM backend runs: it saves
// the console state, switches the VT to process-controlled graphics
// mode, and relays release/acquire signals.
type vt struct {
	f       *os.File
	oldMode vtMode
	oldKD   int32
	oldKB   int32
	sig     chan os.Signal
}

// setupVT opens ttyPath, saves the console state, and puts the VT into
// process-controlled graphics mode: SIGUSR1 asks the session to release
// (onRelease), SIGUSR2 to re-acquire (onAcquire).
func setupVT(ttyPath string, onRelease, onAcquire func()) (*vt, error) {
	f, err := os.OpenFile(ttyPath, os.O_RDWR|unix.O_CLOEXEC|unix.O_NOCTTY, 0)
	if err != nil {
		return nil, err
	}
	v := &vt{f: f, sig: make(chan os.Signal, 2)}
	defer func() {
		if err != nil {
			signal.Stop(v.sig)
			close(v.sig)
			f.Close()
		}
	}()

	if err = v.ioctl(vtGetmode, unsafe.Pointer(&v.oldMode)); err != nil {
		return nil, fmt.Errorf("VT_GETMODE: %w", err)
	}
	if err = v.ioctl(kdGetMode, unsafe.Pointer(&v.oldKD)); err != nil {
		return nil, fmt.Errorf("KDGETMODE: %w", err)
	}
	if err = v.ioctl(kdgkbMode, unsafe.Pointer(&v.oldKB)); err != nil {
		return nil, fmt.Errorf("KDGKBMODE: %w", err)
	}

	// Arm the signal handlers before VT_SETMODE tells the kernel to
	// send them.
	signal.Notify(v.sig, unix.SIGUSR1, unix.SIGUSR2)
	go func() {
		for s := range v.sig {
			if s == unix.SIGUSR1 {
				onRelease()
			} else {
				onAcquire()
			}
		}
	}()

	mode := vtMode{
		mode:   vtProcess,
		relsig: int16(unix.SIGUSR1),
		acqsig: int16(unix.SIGUSR2),
	}
	if err = v.ioctl(vtSetmode, unsafe.Pointer(&mode)); err != nil {
		return nil, fmt.Errorf("VT_SETMODE: %w", err)
	}
	if err = v.ioctlVal(kdSetMode, kdGraphics); err != nil {
		return nil, fmt.Errorf("KDSETMODE(KD_GRAPHICS): %w", err)
	}
	if err = v.ioctlVal(kdskbMode, kOff); err != nil {
		return nil, fmt.Errorf("KDSKBMODE(K_OFF): %w", err)
	}
	return v, nil
}

// kdMode switches the console between KD_TEXT and KD_GRAPHICS.
func (v *vt) kdMode(mode int32) error {
	return v.ioctlVal(kdSetMode, uintptr(mode))
}

// relDisp acknowledges a VT switch (release or acquire).
func (v *vt) relDisp() {
	_ = v.ioctlVal(vtRelDisp, 1)
}

// restore puts the console back the way it was found and closes the
// terminal.
func (v *vt) restore() {
	signal.Stop(v.sig)
	close(v.sig)
	_ = v.kdMode(v.oldKD)
	_ = v.ioctlVal(kdskbMode, uintptr(v.oldKB))
	_ = v.ioctl(vtSetmode, unsafe.Pointer(&v.oldMode))
	_ = v.f.Close()
}

// ioctl issues an ioctl with a pointer argument.
func (v *vt) ioctl(req uint, arg unsafe.Pointer) error {
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, v.f.Fd(), uintptr(req), uintptr(arg))
	if errno != 0 {
		return errno
	}
	return nil
}

// ioctlVal issues an ioctl with an integer argument passed by value.
func (v *vt) ioctlVal(req uint, val uintptr) error {
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, v.f.Fd(), uintptr(req), val)
	if errno != 0 {
		return errno
	}
	return nil
}
