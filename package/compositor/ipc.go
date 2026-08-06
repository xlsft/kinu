package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"

	"github.com/xlsft/kinu/package/compositor/comp"
	"github.com/xlsft/kinu/package/ipc"
)

// startIPC registers the compositor on the IPC bus, so it can be
// driven from the CLI during development:
//
//	kinu request compositor '{"surface":"list"}'   window list
//	kinu send compositor '{"cmd":"redraw"}'        force a repaint
//	kinu send compositor '{"cmd":"quit"}'          end the session
//
// A missing broker is not fatal: the compositor works without the bus.
func startIPC(c *comp.Comp, quit func()) {
	cl, err := ipc.Dial()
	if err != nil {
		log.Printf("ipc: %v (running without the bus)", err)
		return
	}
	err = cl.Register("compositor", func(_ context.Context, msg ipc.Message) (any, error) {
		return handleIPC(c, quit, msg.Payload)
	})
	if err != nil {
		log.Printf("ipc: register: %v", err)
		return
	}
	log.Printf("ipc: registered as peer \"compositor\"")
}

func handleIPC(c *comp.Comp, quit func(), payload json.RawMessage) (any, error) {
	var req struct {
		Cmd     string `json:"cmd"`
		Surface string `json:"surface"`
	}
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, err
		}
	}
	switch {
	case req.Surface == "list":
		return c.WindowInfos(), nil
	case req.Cmd == "redraw":
		c.Redraw()
		return "ok", nil
	case req.Cmd == "quit":
		go quit()
		return "ok", nil
	default:
		return nil, errors.New("unknown command")
	}
}
