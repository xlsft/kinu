// Command compositor is a minimal Wayland compositor in pure Go. It runs
// nested inside an existing Wayland session: it opens one host window and
// displays client windows inside it.
//
// Run it, then start clients with the printed WAYLAND_DISPLAY socket.
package main

import (
	"fmt"
	"log"
	"os"

	"github.com/xlsft/kinu/package/compositor/backend"
	"github.com/xlsft/kinu/package/compositor/comp"
	"github.com/xlsft/kinu/package/compositor/server"
)

func main() {
	srv, err := server.Listen(2)
	if err != nil {
		log.Fatalf("listen: %v", err)
	}

	be, err := backend.Open("compositor", 1280, 800)
	if err != nil {
		log.Fatalf("backend: %v", err)
	}

	c := comp.New(srv, be)
	be.OnClose = func() { os.Exit(0) }

	fmt.Printf("compositor listening on %s\n", srv.SocketName())
	fmt.Printf("start clients with:  WAYLAND_DISPLAY=%s foot\n", srv.SocketName())
	fmt.Printf("move windows by dragging their title bar, resize by edges\n")

	c.Render()
	be.Run()
}
