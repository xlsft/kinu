package server

import (
	"github.com/xlsft/kinu/package/compositor/proto"
)

// Output is a wl_output global describing the (single) compositor screen.
type Output struct {
	srv     *Server
	id      uint32
	conn    *proto.Conn
	version uint32
}

func (o *Output) advertise() {
	w, h := o.srv.OutputSize()

	// geometry(x, y, phys_w_mm, phys_h_mm, subpixel, make, model, transform)
	geo := proto.NewEncoder().
		Int32(0).Int32(0).
		Int32(w * 254 / 100).Int32(h * 254 / 100).
		Int32(0).String("kinu").String("compositor").Int32(0)
	_ = o.conn.Send(o.id, 0, geo)

	// mode(flags, width, height, refresh_mhz): current | preferred
	mode := proto.NewEncoder().Uint32(3).Int32(w).Int32(h).Int32(60000)
	_ = o.conn.Send(o.id, 1, mode)

	if o.version >= 2 {
		_ = o.conn.Send(o.id, 2, nil)                         // done
		_ = o.conn.Send(o.id, 3, proto.NewEncoder().Int32(1)) // scale
	}
}

// Dispatch handles wl_output requests: release (v3).
func (o *Output) Dispatch(c *proto.Conn, op uint16, dec *proto.Decoder) error {
	if op == 0 && o.version >= 3 {
		c.Remove(o.id)
		return nil
	}
	c.Error(o.id, 0, "wl_output: unknown opcode")
	return nil
}
