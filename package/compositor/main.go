// Command compositor is a minimal Wayland compositor in pure Go. It runs
// nested inside an existing Wayland session (one host window) or
// standalone on a DRM/KMS output from a VT.
//
// Run it, then start clients with the printed WAYLAND_DISPLAY socket.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"

	"github.com/xlsft/kinu/package/compositor/backend"
	"github.com/xlsft/kinu/package/compositor/comp"
	"github.com/xlsft/kinu/package/compositor/drmb"
	"github.com/xlsft/kinu/package/compositor/output"
	"github.com/xlsft/kinu/package/compositor/server"
)

func main() {
	beName := flag.String("backend", "nested", `display backend: "nested" or "drm"`)
	drmDevice := flag.String("drm-device", "", "DRM device node (default: first existing of /dev/dri/card0..card15)")
	tty := flag.String("tty", "/dev/tty", "controlling terminal for VT switching (drm backend)")
	flag.Parse()

	var srv *server.Server
	var be output.Backend
	var err error

	switch *beName {
	case "nested":
		srv, err = server.Listen(2)
		if err != nil {
			log.Fatalf("listen: %v", err)
		}
		nb, err := backend.Open("compositor", 1280, 800)
		if err != nil {
			log.Fatalf("backend: %v", err)
		}
		// The host keymap arrives during Open's roundtrips; forward it
		// to the compositor's own clients.
		if km := nb.Keymap(); km != nil {
			srv.SetKeymap(km)
		}
		be = nb
	case "drm":
		dev := *drmDevice
		if dev == "" {
			dev = findDRMDevice()
			if dev == "" {
				log.Fatal("no /dev/dri/card* device found; pass -drm-device")
			}
		}
		srv, err = server.Listen(0)
		if err != nil {
			log.Fatalf("listen: %v", err)
		}
		srv.SetKeymap([]byte(server.KeymapUS))
		be, err = drmb.Open(dev, *tty)
		if err != nil {
			log.Fatalf("drm backend: %v (run from a VT as root, or free the device from another compositor)", err)
		}
	default:
		log.Fatalf("unknown backend %q (want \"nested\" or \"drm\")", *beName)
	}

	c := comp.New(srv, be, func() { os.Exit(0) })
	startIPC(c, func() { os.Exit(0) })

	fmt.Printf("compositor listening on %s\n", srv.SocketName())
	fmt.Printf("start clients with:  WAYLAND_DISPLAY=%s foot\n", srv.SocketName())
	fmt.Printf("move windows by dragging their title bar, resize by edges\n")

	c.Render()
	be.Run()
}

// findDRMDevice returns the first existing /dev/dri/cardN node.
func findDRMDevice() string {
	for i := 0; i < 16; i++ {
		path := fmt.Sprintf("/dev/dri/card%d", i)
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}
	return ""
}
