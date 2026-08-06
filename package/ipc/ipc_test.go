package ipc_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/xlsft/kinu/package/ipc"
)

// startBroker brings a broker up on a socket inside t.TempDir.
func startBroker(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.sock")

	s, err := ipc.NewServer(path)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	go func() { _ = s.Serve() }()
	t.Cleanup(func() { _ = s.Close() })
	return path
}

func dial(t *testing.T, path string) *ipc.Client {
	t.Helper()
	c, err := ipc.DialAt(path)
	if err != nil {
		t.Fatalf("DialAt: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func testCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 3*time.Second)
}

func TestPing(t *testing.T) {
	path := startBroker(t)
	c := dial(t, path)

	ctx, cancel := testCtx()
	defer cancel()
	if err := c.Ping(ctx); err != nil {
		t.Fatalf("Ping: %v", err)
	}
}

func TestRequestResponse(t *testing.T) {
	path := startBroker(t)

	echo := dial(t, path)
	if err := echo.Register("echo", func(_ context.Context, msg ipc.Message) (any, error) {
		var v map[string]any
		if err := json.Unmarshal(msg.Payload, &v); err != nil {
			return nil, err
		}
		v["seen-by"] = msg.From
		return v, nil
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	cli := dial(t, path)
	if err := cli.Register("cli", nil); err != nil {
		t.Fatalf("Register cli: %v", err)
	}
	ctx, cancel := testCtx()
	defer cancel()
	resp, err := cli.Request(ctx, "echo", map[string]string{"hello": "world"})
	if err != nil {
		t.Fatalf("Request: %v", err)
	}

	var got map[string]string
	if err := json.Unmarshal(resp, &got); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if got["hello"] != "world" || got["seen-by"] != "cli" {
		t.Fatalf("unexpected response: %s", resp)
	}
}

func TestSendUnknownPeer(t *testing.T) {
	path := startBroker(t)
	c := dial(t, path)

	ctx, cancel := testCtx()
	defer cancel()
	if _, err := c.Request(ctx, "ghost", nil); err == nil {
		t.Fatal("expected error for unknown peer")
	}
}

func TestDuplicateName(t *testing.T) {
	path := startBroker(t)

	first := dial(t, path)
	if err := first.Register("dup", nil); err != nil {
		t.Fatalf("first Register: %v", err)
	}
	second := dial(t, path)
	if err := second.Register("dup", nil); err == nil {
		t.Fatal("expected error for duplicate name")
	}
}

func TestPeersAndSend(t *testing.T) {
	path := startBroker(t)

	received := make(chan ipc.Message, 1)
	sink := dial(t, path)
	if err := sink.Register("sink", func(_ context.Context, msg ipc.Message) (any, error) {
		received <- msg
		return nil, nil
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	cli := dial(t, path)
	ctx, cancel := testCtx()
	defer cancel()

	names, err := cli.Peers(ctx)
	if err != nil {
		t.Fatalf("Peers: %v", err)
	}
	if len(names) != 1 || names[0] != "sink" {
		t.Fatalf("unexpected peers: %v", names)
	}

	if err := cli.Send("sink", map[string]int{"n": 42}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	select {
	case msg := <-received:
		var payload map[string]int
		if err := json.Unmarshal(msg.Payload, &payload); err != nil {
			t.Fatalf("unmarshal payload: %v", err)
		}
		if payload["n"] != 42 {
			t.Fatalf("unexpected payload: %s", msg.Payload)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for message")
	}
}

func TestSecondBrokerRejected(t *testing.T) {
	path := startBroker(t)
	if _, err := ipc.NewServer(path); err == nil {
		t.Fatal("expected error when socket is locked")
	}
}
