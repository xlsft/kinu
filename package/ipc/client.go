package ipc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"
)

// Handler processes an incoming message addressed to this peer.
// The returned value is marshalled as the response payload when the
// incoming message carries an ID; an error is sent back as TypeError.
type Handler func(ctx context.Context, msg Message) (any, error)

// Client is a connection to the broker. It is safe for concurrent use.
type Client struct {
	conn net.Conn
	enc  *json.Encoder

	wmu     sync.Mutex // guards enc
	pendMu  sync.Mutex
	pending map[string]chan Message

	handler Handler

	done     chan struct{}
	readErr  error
	readOnce sync.Once
}

// Dial connects to the broker at SocketPath.
func Dial() (*Client, error) {
	return DialAt(SocketPath())
}

// DialAt connects to the broker at the given socket path.
func DialAt(path string) (*Client, error) {
	conn, err := net.Dial("unix", path)
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", path, err)
	}
	c := &Client{
		conn:    conn,
		enc:     json.NewEncoder(conn),
		pending: make(map[string]chan Message),
		done:    make(chan struct{}),
	}
	go c.readLoop()
	return c, nil
}

// Close shuts the connection down.
func (c *Client) Close() error {
	return c.conn.Close()
}

// Register claims a name on the broker and installs the handler invoked for
// every incoming TypeSend. Register once; claiming a taken name fails.
func (c *Client) Register(name string, h Handler) error {
	c.handler = h
	_, err := c.roundTrip(context.Background(), &Message{
		ID:   newID(),
		Type: TypeRegister,
		Name: name,
	})
	return err
}

// Send delivers payload to a peer without waiting for a response.
func (c *Client) Send(to string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return c.write(&Message{Type: TypeSend, To: to, Payload: raw})
}

// Request delivers payload to a peer and waits for its response until ctx
// is done. The response payload is returned; a peer or broker error is
// returned as error.
func (c *Client) Request(ctx context.Context, to string, payload any) (json.RawMessage, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return c.roundTrip(ctx, &Message{ID: newID(), Type: TypeSend, To: to, Payload: raw})
}

// Ping checks that the broker is alive.
func (c *Client) Ping(ctx context.Context) error {
	_, err := c.roundTrip(ctx, &Message{ID: newID(), Type: TypePing})
	return err
}

// Peers returns the names registered on the broker.
func (c *Client) Peers(ctx context.Context) ([]string, error) {
	raw, err := c.roundTrip(ctx, &Message{ID: newID(), Type: TypePeers})
	if err != nil {
		return nil, err
	}
	var names []string
	if err := json.Unmarshal(raw, &names); err != nil {
		return nil, err
	}
	return names, nil
}

// roundTrip sends a message carrying an ID and waits for the reply.
func (c *Client) roundTrip(ctx context.Context, msg *Message) (json.RawMessage, error) {
	ch := make(chan Message, 1)
	c.pendMu.Lock()
	c.pending[msg.ID] = ch
	c.pendMu.Unlock()
	defer func() {
		c.pendMu.Lock()
		delete(c.pending, msg.ID)
		c.pendMu.Unlock()
	}()

	if err := c.write(msg); err != nil {
		return nil, err
	}

	select {
	case resp := <-ch:
		if resp.Type == TypeError {
			return nil, errors.New(resp.Err)
		}
		return resp.Payload, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.done:
		return nil, fmt.Errorf("connection closed: %w", c.readErr)
	}
}

// readLoop demultiplexes incoming messages: responses go to the waiting
// roundTrip, incoming sends go to the handler.
func (c *Client) readLoop() {
	defer close(c.done)
	dec := json.NewDecoder(c.conn)
	for {
		var msg Message
		if err := dec.Decode(&msg); err != nil {
			c.readOnce.Do(func() { c.readErr = err })
			c.failPending()
			return
		}
		switch msg.Type {
		case TypeResponse, TypeError:
			c.pendMu.Lock()
			ch, ok := c.pending[msg.ID]
			c.pendMu.Unlock()
			if ok {
				ch <- msg
			}
		case TypeSend:
			go c.dispatch(&msg)
		}
	}
}

func (c *Client) dispatch(msg *Message) {
	if c.handler == nil {
		if msg.ID != "" {
			_ = c.write(&Message{ID: msg.ID, Type: TypeError, Err: "peer has no handler"})
		}
		return
	}
	payload, err := c.handler(context.Background(), *msg)
	if msg.ID == "" {
		return
	}
	if err != nil {
		_ = c.write(&Message{ID: msg.ID, Type: TypeError, Err: err.Error()})
		return
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		_ = c.write(&Message{ID: msg.ID, Type: TypeError, Err: fmt.Sprintf("marshal response: %v", err)})
		return
	}
	_ = c.write(&Message{ID: msg.ID, Type: TypeResponse, Payload: raw})
}

func (c *Client) failPending() {
	c.pendMu.Lock()
	for id, ch := range c.pending {
		ch <- Message{Type: TypeError, Err: "connection closed"}
		delete(c.pending, id)
	}
	c.pendMu.Unlock()
}

func (c *Client) write(msg *Message) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	return c.enc.Encode(msg)
}

func newID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
