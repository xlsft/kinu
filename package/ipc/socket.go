package ipc

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// SocketPath returns the path of the broker unix socket.
//
// Resolution order:
//  1. $KINU_IPC_SOCKET, if set;
//  2. $XDG_RUNTIME_DIR/kinu-ipc.sock;
//  3. <os tmp dir>/kinu-ipc-<uid>.sock.
func SocketPath() string {
	if p := os.Getenv("KINU_IPC_SOCKET"); p != "" {
		return p
	}
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		return filepath.Join(dir, "kinu-ipc.sock")
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("kinu-ipc-%d.sock", os.Getuid()))
}

// tryLock takes an exclusive non-blocking flock on path, keeping the file
// open for the lifetime of the returned handle.
func tryLock(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}
