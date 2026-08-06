package server

import (
	"sync"

	"github.com/xlsft/kinu/package/compositor/proto"
	"golang.org/x/sys/unix"
)

// Shm pixel formats this compositor supports.
const (
	FormatARGB8888 = 0
	FormatXRGB8888 = 1
)

// Shm is the wl_shm global.
type Shm struct {
	id   uint32
	conn *proto.Conn
}

func (s *Shm) advertise() {
	_ = s.conn.Send(s.id, 0, proto.NewEncoder().Uint32(FormatARGB8888))
	_ = s.conn.Send(s.id, 0, proto.NewEncoder().Uint32(FormatXRGB8888))
}

// Dispatch handles wl_shm requests: create_pool.
func (s *Shm) Dispatch(c *proto.Conn, op uint16, dec *proto.Decoder) error {
	if op != 0 {
		c.Error(s.id, 0, "wl_shm: unknown opcode")
		return nil
	}
	id, err := dec.Uint32()
	if err != nil {
		return err
	}
	fd, err := dec.Fd()
	if err != nil {
		return err
	}
	size, err := dec.Int32()
	if err != nil {
		_ = unix.Close(fd)
		return err
	}

	pool, err := newShmPool(id, c, fd, size)
	if err != nil {
		_ = unix.Close(fd)
		c.Error(s.id, 0, "wl_shm: cannot map pool")
		return nil
	}
	// On success the pool owns fd (needed for resize) and closes it when
	// the last mapping is released.
	c.Add(id, pool)
	return nil
}

// ShmPool is a wl_shm_pool: an mmaped shared memory file.
//
// Mapping lifetime: buffers capture their mapping slice at creation, and
// surfaces holding a buffer take a pool reference (see Ref/Unref). All
// mappings are unmapped only once the pool is destroyed and no buffers or
// references remain, matching the protocol's buffer lifetime rules.
type ShmPool struct {
	id   uint32
	conn *proto.Conn

	mu      sync.Mutex
	fd      int
	data    []byte
	oldMaps [][]byte // stale mappings kept alive for old buffers
	size    int32
	dead    bool
	refs    int // surfaces displaying a buffer from this pool

	buffers map[uint32]*Buffer
}

func newShmPool(id uint32, conn *proto.Conn, fd int, size int32) (*ShmPool, error) {
	if size <= 0 {
		return nil, unix.EINVAL
	}
	data, err := unix.Mmap(fd, 0, int(size), unix.PROT_READ, unix.MAP_SHARED)
	if err != nil {
		return nil, err
	}
	return &ShmPool{
		id:      id,
		conn:    conn,
		fd:      fd,
		data:    data,
		size:    size,
		buffers: make(map[uint32]*Buffer),
	}, nil
}

// Dispatch handles wl_shm_pool requests: create_buffer, destroy, resize.
func (p *ShmPool) Dispatch(c *proto.Conn, op uint16, dec *proto.Decoder) error {
	switch op {
	case 0: // create_buffer(new_id, offset, width, height, stride, format)
		id, err := dec.Uint32()
		if err != nil {
			return err
		}
		offset, err := dec.Int32()
		if err != nil {
			return err
		}
		w, err := dec.Int32()
		if err != nil {
			return err
		}
		h, err := dec.Int32()
		if err != nil {
			return err
		}
		stride, err := dec.Int32()
		if err != nil {
			return err
		}
		format, err := dec.Uint32()
		if err != nil {
			return err
		}
		p.createBuffer(c, id, offset, w, h, stride, format)
	case 1: // destroy
		p.mu.Lock()
		p.dead = true
		p.maybeReleaseLocked()
		p.mu.Unlock()
		c.Remove(p.id)
	case 2: // resize(size)
		size, err := dec.Int32()
		if err != nil {
			return err
		}
		p.resize(c, size)
	default:
		c.Error(p.id, 0, "wl_shm_pool: unknown opcode")
	}
	return nil
}

func (p *ShmPool) createBuffer(c *proto.Conn, id uint32, offset, w, h, stride int32, format uint32) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if format != FormatARGB8888 && format != FormatXRGB8888 {
		c.Error(p.id, 1, "wl_shm_pool: unsupported format")
		return
	}
	if p.dead || offset < 0 || w <= 0 || h <= 0 || stride < w*4 ||
		int64(offset)+int64(stride)*int64(h) > int64(p.size) {
		c.Error(p.id, 1, "wl_shm_pool: invalid buffer geometry")
		return
	}
	b := &Buffer{
		id:     id,
		conn:   c,
		pool:   p,
		data:   p.data[offset : offset+stride*h],
		Width:  w,
		Height: h,
		Stride: stride,
		Format: format,
	}
	p.buffers[id] = b
	c.Add(id, b)
}

func (p *ShmPool) resize(c *proto.Conn, size int32) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dead || size <= p.size {
		return
	}
	data, err := unix.Mmap(p.fd, 0, int(size), unix.PROT_READ, unix.MAP_SHARED)
	if err != nil {
		c.Error(p.id, 1, "wl_shm_pool: cannot remap pool")
		return
	}
	// Keep the old mapping alive: live buffers still point into it.
	p.oldMaps = append(p.oldMaps, p.data)
	p.data = data
	p.size = size
}

// Ref marks that a surface displays a buffer from this pool.
func (p *ShmPool) Ref() {
	p.mu.Lock()
	p.refs++
	p.mu.Unlock()
}

// Unref drops a display reference, releasing mappings when possible.
func (p *ShmPool) Unref() {
	p.mu.Lock()
	p.refs--
	p.maybeReleaseLocked()
	p.mu.Unlock()
}

func (p *ShmPool) removeBuffer(b *Buffer) {
	p.mu.Lock()
	delete(p.buffers, b.id)
	p.maybeReleaseLocked()
	p.mu.Unlock()
}

// maybeReleaseLocked unmaps everything once the pool is dead and nothing
// can reference its memory anymore. Caller holds p.mu.
func (p *ShmPool) maybeReleaseLocked() {
	if !p.dead || len(p.buffers) > 0 || p.refs > 0 {
		return
	}
	if p.data != nil {
		_ = unix.Munmap(p.data)
		p.data = nil
	}
	for _, m := range p.oldMaps {
		_ = unix.Munmap(m)
	}
	p.oldMaps = nil
	if p.fd >= 0 {
		_ = unix.Close(p.fd)
		p.fd = -1
	}
}

// Buffer is a wl_buffer: a pixel view into a pool.
type Buffer struct {
	id   uint32
	conn *proto.Conn
	pool *ShmPool

	data   []byte // mapping slice captured at creation
	Width  int32
	Height int32
	Stride int32
	Format uint32

	destroyed bool
}

// Dispatch handles wl_buffer requests: destroy.
func (b *Buffer) Dispatch(c *proto.Conn, op uint16, dec *proto.Decoder) error {
	if op != 0 {
		c.Error(b.id, 0, "wl_buffer: unknown opcode")
		return nil
	}
	b.destroyed = true
	b.pool.removeBuffer(b)
	c.Remove(b.id)
	return nil
}

// Release sends wl_buffer.release, unless the client already destroyed
// the buffer.
func (b *Buffer) Release() {
	if b.destroyed {
		return
	}
	_ = b.conn.Send(b.id, 0, nil)
}

// WithData runs fn with the buffer's pixel bytes. The mapping is kept
// alive by pool references, so no locking is needed here.
func (b *Buffer) WithData(fn func(data []byte, width, height, stride int32)) {
	fn(b.data, b.Width, b.Height, b.Stride)
}
