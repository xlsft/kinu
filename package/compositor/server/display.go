package server

import (
	"github.com/xlsft/kinu/package/compositor/proto"
)

// Global is an entry advertised through wl_registry.
type Global struct {
	Name    uint32
	Iface   string
	Version uint32
}

// globals lists every interface this compositor implements.
var globals = []Global{
	{Name: 1, Iface: "wl_compositor", Version: 4},
	{Name: 2, Iface: "wl_shm", Version: 1},
	{Name: 3, Iface: "xdg_wm_base", Version: 2},
	{Name: 4, Iface: "wl_seat", Version: 5},
	{Name: 5, Iface: "wl_output", Version: 3},
}

// Display is the wl_display object, always id 1.
type Display struct {
	srv *Server
}

// Dispatch handles wl_display requests: sync and get_registry.
func (d *Display) Dispatch(c *proto.Conn, op uint16, dec *proto.Decoder) error {
	switch op {
	case 0: // sync(new_id callback)
		id, err := dec.Uint32()
		if err != nil {
			return err
		}
		cb := &Callback{id: id, conn: c}
		c.Add(id, cb)
		cb.Done(d.srv.Serial())
	case 1: // get_registry(new_id registry)
		id, err := dec.Uint32()
		if err != nil {
			return err
		}
		r := &Registry{srv: d.srv, id: id, conn: c}
		c.Add(id, r)
		r.advertise()
	default:
		c.Error(proto.DisplayID, 0, "wl_display: unknown opcode")
	}
	return nil
}

// Callback is a wl_callback; it carries a single done event.
type Callback struct {
	id   uint32
	conn *proto.Conn
}

// Dispatch implements proto.Object; wl_callback has no requests.
func (cb *Callback) Dispatch(_ *proto.Conn, _ uint16, _ *proto.Decoder) error {
	return nil
}

// Done emits the done event and deletes the object, as the protocol
// requires for callbacks.
func (cb *Callback) Done(data uint32) {
	_ = cb.conn.Send(cb.id, 0, proto.NewEncoder().Uint32(data))
	_ = cb.conn.Send(proto.DisplayID, 1, proto.NewEncoder().Uint32(cb.id))
	cb.conn.Remove(cb.id)
}

// Registry is a wl_registry object.
type Registry struct {
	srv  *Server
	id   uint32
	conn *proto.Conn
}

// Dispatch handles wl_registry requests: bind.
func (r *Registry) Dispatch(c *proto.Conn, op uint16, dec *proto.Decoder) error {
	if op != 0 {
		c.Error(r.id, 0, "wl_registry: unknown opcode")
		return nil
	}
	name, err := dec.Uint32()
	if err != nil {
		return err
	}
	iface, err := dec.String()
	if err != nil {
		return err
	}
	version, err := dec.Uint32()
	if err != nil {
		return err
	}
	id, err := dec.Uint32()
	if err != nil {
		return err
	}
	r.bind(name, iface, version, id)
	return nil
}

func (r *Registry) advertise() {
	for _, g := range globals {
		e := proto.NewEncoder().Uint32(g.Name).String(g.Iface).Uint32(g.Version)
		_ = r.conn.Send(r.id, 0, e)
	}
}

func (r *Registry) bind(name uint32, iface string, version, id uint32) {
	c := r.conn
	s := r.srv

	bound := false
	for _, g := range globals {
		if g.Name == name && g.Iface == iface {
			bound = true
			if version > g.Version {
				version = g.Version
			}
		}
	}
	if !bound {
		c.Error(r.id, 0, "wl_registry: no such global")
		return
	}

	switch iface {
	case "wl_compositor":
		c.Add(id, &Compositor{srv: s})
	case "wl_shm":
		shm := &Shm{id: id, conn: c}
		c.Add(id, shm)
		shm.advertise()
	case "xdg_wm_base":
		c.Add(id, &WmBase{srv: s, id: id, conn: c, version: version})
	case "wl_seat":
		seat := &Seat{srv: s, id: id, conn: c, version: version}
		c.Add(id, seat)
		seat.advertise()
	case "wl_output":
		out := &Output{id: id, conn: c, version: version, srv: s}
		c.Add(id, out)
		out.advertise()
	}
}
