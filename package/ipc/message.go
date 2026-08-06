package ipc

import "encoding/json"

// Type identifies the role of a Message on the wire.
type Type string

const (
	// TypeRegister is sent by a long-lived peer to claim a name on the broker.
	TypeRegister Type = "register"
	// TypeSend carries a payload to another peer. If ID is set the sender
	// expects a TypeResponse (or TypeError) with the same ID.
	TypeSend Type = "send"
	// TypeResponse answers a TypeSend with the same ID.
	TypeResponse Type = "response"
	// TypeError reports a failed delivery or a handler error.
	TypeError Type = "error"
	// TypePing asks the broker for a liveness check ("pong" payload).
	TypePing Type = "ping"
	// TypePeers asks the broker for the list of registered peer names.
	TypePeers Type = "peers"
)

// Message is the unit of exchange between peers and the broker.
// Messages are encoded as JSON, one per line (newline-delimited JSON).
type Message struct {
	// ID correlates a request with its response. Empty means fire-and-forget.
	ID string `json:"id,omitempty"`
	// Type is the message role; see the Type* constants.
	Type Type `json:"type"`
	// Name is the peer name, used with TypeRegister.
	Name string `json:"name,omitempty"`
	// From is the sender's peer name, filled in by the broker.
	From string `json:"from,omitempty"`
	// To is the destination peer name for TypeSend.
	To string `json:"to,omitempty"`
	// Payload is the application data.
	Payload json.RawMessage `json:"payload,omitempty"`
	// Err carries the error description for TypeError.
	Err string `json:"error,omitempty"`
}
