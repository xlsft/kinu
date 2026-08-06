// Command kinu is the console front-end for the kinu IPC broker.
//
// Usage:
//
//	kinu serve                    run the IPC broker in the foreground
//	kinu send <peer> <json>       deliver a payload, fire-and-forget
//	kinu request <peer> <json>    deliver a payload and print the response
//	kinu listen <name>            register as <name> and print incoming messages
//	kinu ping                     check that the broker is alive
//	kinu peers                    list registered peer names
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/xlsft/kinu/package/ipc"
)

func main() {
	log.SetPrefix("kinu: ")
	log.SetFlags(0)

	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}

	var err error
	switch cmd := os.Args[1]; cmd {
	case "serve":
		err = serve()
	case "send":
		err = send(os.Args[2:])
	case "request":
		err = request(os.Args[2:])
	case "listen":
		err = listen(os.Args[2:])
	case "ping":
		err = ping()
	case "peers":
		err = peers()
	default:
		usage()
		fmt.Fprintf(os.Stderr, "unknown command %q\n", cmd)
		os.Exit(2)
	}
	if err != nil {
		log.Fatal(err)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `usage: kinu <command> [args]

commands:
  serve                    run the IPC broker in the foreground
  send <peer> <json>       deliver a payload, fire-and-forget
  request <peer> <json>    deliver a payload and print the response
  listen <name>            register as <name> and print incoming messages
  ping                     check that the broker is alive
  peers                    list registered peer names
`)
}

func serve() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	s, err := ipc.NewServer(ipc.SocketPath())
	if err != nil {
		return err
	}
	go func() {
		<-ctx.Done()
		_ = s.Close()
	}()

	log.Printf("broker listening on %s", ipc.SocketPath())
	return s.Serve()
}

func send(args []string) error {
	to, payload, err := sendArgs(args)
	if err != nil {
		return err
	}
	c, err := ipc.Dial()
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	return c.Send(to, payload)
}

func request(args []string) error {
	to, payload, err := sendArgs(args)
	if err != nil {
		return err
	}
	c, err := ipc.Dial()
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	resp, err := c.Request(ctx, to, payload)
	if err != nil {
		return err
	}
	fmt.Println(string(resp))
	return nil
}

// sendArgs parses "<peer> <json>"; the JSON payload may also come from stdin.
func sendArgs(args []string) (string, json.RawMessage, error) {
	if len(args) < 1 {
		return "", nil, fmt.Errorf("missing peer name")
	}
	var raw json.RawMessage
	switch {
	case len(args) >= 2:
		raw = json.RawMessage(args[1])
	default:
		data, err := io.ReadAll(os.Stdin)
		if err != nil {
			return "", nil, err
		}
		raw = data
	}
	if !json.Valid(raw) {
		return "", nil, fmt.Errorf("payload is not valid JSON")
	}
	return args[0], raw, nil
}

func listen(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("missing peer name")
	}
	c, err := ipc.Dial()
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()

	err = c.Register(args[0], func(_ context.Context, msg ipc.Message) (any, error) {
		out, _ := json.Marshal(map[string]any{
			"from":    msg.From,
			"payload": msg.Payload,
		})
		fmt.Println(string(out))
		return nil, nil
	})
	if err != nil {
		return err
	}

	log.Printf("listening as %q, ctrl-c to stop", args[0])
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()
	return nil
}

func ping() error {
	c, err := ipc.Dial()
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := c.Ping(ctx); err != nil {
		return err
	}
	fmt.Println("pong")
	return nil
}

func peers() error {
	c, err := ipc.Dial()
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	names, err := c.Peers(ctx)
	if err != nil {
		return err
	}
	for _, name := range names {
		fmt.Println(name)
	}
	return nil
}
