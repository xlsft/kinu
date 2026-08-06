package proto

import (
	"fmt"

	"net"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// Listener accepts Wayland clients on a socket in $XDG_RUNTIME_DIR.
type Listener struct {
	ln   *net.UnixListener
	name string // socket name, e.g. "wayland-2"

	// OnConnect is called for every accepted connection; it must register
	// the wl_display object (id DisplayID) and may set Conn.OnClose.
	OnConnect func(c *Conn)
}

// Listen binds the first free wayland-N socket starting at the given
// display number. The chosen name is available via Name.
func Listen(startAt int, onConnect func(c *Conn)) (*Listener, error) {
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		return nil, fmt.Errorf("XDG_RUNTIME_DIR is not set")
	}

	for i := startAt; i < startAt+64; i++ {
		name := fmt.Sprintf("wayland-%d", i)
		path := filepath.Join(dir, name)

		lock, err := tryLock(path + ".lock")
		if err != nil {
			continue
		}
		_ = os.Remove(path)

		addr := &net.UnixAddr{Name: path, Net: "unix"}
		ln, err := net.ListenUnix("unix", addr)
		if err != nil {
			_ = lock.Close()
			continue
		}
		l := &Listener{ln: ln, name: name, OnConnect: onConnect}
		l.ln.SetUnlinkOnClose(true)
		go l.acceptLoop(lock)
		return l, nil
	}
	return nil, fmt.Errorf("no free wayland-N socket in %s", dir)
}

// Name returns the bound socket name, to be exported as WAYLAND_DISPLAY
// for clients.
func (l *Listener) Name() string { return l.name }

// Close stops accepting and removes the socket.
func (l *Listener) Close() error { return l.ln.Close() }

func (l *Listener) acceptLoop(lock *os.File) {
	defer func() { _ = lock.Close() }()
	for {
		sock, err := l.ln.AcceptUnix()
		if err != nil {
			return
		}
		c := newConn(sock)
		if l.OnConnect != nil {
			l.OnConnect(c)
		}
		go c.Serve()
	}
}

// tryLock takes an exclusive flock on path, keeping the file open.
func tryLock(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}
