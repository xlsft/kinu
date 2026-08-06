package ipc

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"sync"
	"time"
)

// pendingTTL is how long the broker remembers an unanswered request before
// sweeping it. Requests abandoned by a disconnected sender are dropped on
// delivery instead.
const pendingTTL = 5 * time.Minute

// Server is the IPC broker. It accepts peers on a unix socket, routes
// messages between named peers, and answers ping/peers requests itself.
type Server struct {
	ln   *net.UnixListener
	lock *os.File

	mu      sync.RWMutex
	peers   map[string]*peer
	pending map[string]*pendingReq // request ID -> origin
	closed  bool
}

type peer struct {
	conn net.Conn
	enc  *json.Encoder
	wmu  sync.Mutex
	name string // empty until TypeRegister
}

type pendingReq struct {
	origin *peer
	at     time.Time
}

// NewServer binds a unix socket at path and takes an exclusive lock on
// path+".lock" so only one broker runs per socket.
func NewServer(path string) (*Server, error) {
	lock, err := tryLock(path + ".lock")
	if err != nil {
		return nil, fmt.Errorf("another broker holds %s: %w", path, err)
	}
	_ = os.Remove(path)

	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		_ = lock.Close()
		return nil, fmt.Errorf("listen %s: %w", path, err)
	}
	ln.SetUnlinkOnClose(true)

	s := &Server{
		ln:      ln,
		lock:    lock,
		peers:   make(map[string]*peer),
		pending: make(map[string]*pendingReq),
	}
	return s, nil
}

// ListenAndServe binds a socket at SocketPath and serves until Close.
func ListenAndServe() error {
	s, err := NewServer(SocketPath())
	if err != nil {
		return err
	}
	log.Printf("ipc: broker listening on %s", SocketPath())
	return s.Serve()
}

// Serve accepts connections until the listener is closed.
func (s *Server) Serve() error {
	go s.sweepLoop()
	for {
		conn, err := s.ln.AcceptUnix()
		if err != nil {
			if s.isClosed() {
				return nil
			}
			return err
		}
		go s.serveConn(&peer{conn: conn, enc: json.NewEncoder(conn)})
	}
}

// Close stops accepting, disconnects all peers and releases the socket.
func (s *Server) Close() error {
	s.mu.Lock()
	s.closed = true
	peers := make([]*peer, 0, len(s.peers))
	for _, p := range s.peers {
		peers = append(peers, p)
	}
	s.mu.Unlock()

	for _, p := range peers {
		_ = p.conn.Close()
	}
	err := s.ln.Close()
	_ = s.lock.Close()
	return err
}

func (s *Server) isClosed() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.closed
}

func (s *Server) serveConn(p *peer) {
	defer func() {
		s.unregister(p)
		_ = p.conn.Close()
	}()

	dec := json.NewDecoder(p.conn)
	for {
		var msg Message
		if err := dec.Decode(&msg); err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
				log.Printf("ipc: decode from %q: %v", p.name, err)
			}
			return
		}
		s.handle(p, &msg)
	}
}

func (s *Server) handle(p *peer, msg *Message) {
	switch msg.Type {
	case TypeRegister:
		s.register(p, msg)
	case TypePing:
		s.reply(p, msg.ID, json.RawMessage(`"pong"`))
	case TypePeers:
		s.reply(p, msg.ID, s.peerNames())
	case TypeSend:
		s.route(p, msg)
	case TypeResponse, TypeError:
		s.deliver(p, msg)
	default:
		s.replyErr(p, msg.ID, fmt.Sprintf("unknown message type %q", msg.Type))
	}
}

func (s *Server) register(p *peer, msg *Message) {
	if msg.Name == "" {
		s.replyErr(p, msg.ID, "register requires a name")
		return
	}
	s.mu.Lock()
	if _, taken := s.peers[msg.Name]; taken {
		s.mu.Unlock()
		s.replyErr(p, msg.ID, fmt.Sprintf("name %q is already registered", msg.Name))
		return
	}
	p.name = msg.Name
	s.peers[msg.Name] = p
	s.mu.Unlock()
	log.Printf("ipc: peer %q registered", msg.Name)
	s.reply(p, msg.ID, json.RawMessage(`"ok"`))
}

func (s *Server) unregister(p *peer) {
	if p.name == "" {
		return
	}
	s.mu.Lock()
	if s.peers[p.name] == p {
		delete(s.peers, p.name)
	}
	s.mu.Unlock()
	log.Printf("ipc: peer %q gone", p.name)
}

// route forwards a TypeSend to its destination. With an ID set the exchange
// is a request: the broker remembers the origin so the response finds its
// way back.
func (s *Server) route(from *peer, msg *Message) {
	s.mu.RLock()
	dst := s.peers[msg.To]
	s.mu.RUnlock()

	if dst == nil {
		s.replyErr(from, msg.ID, fmt.Sprintf("peer %q is not registered", msg.To))
		return
	}

	if msg.ID != "" {
		s.mu.Lock()
		s.pending[msg.ID] = &pendingReq{origin: from, at: time.Now()}
		s.mu.Unlock()
	}

	out := *msg
	out.From = from.name
	if err := dst.write(&out); err != nil {
		s.mu.Lock()
		delete(s.pending, msg.ID)
		s.mu.Unlock()
		s.replyErr(from, msg.ID, fmt.Sprintf("deliver to %q: %v", msg.To, err))
	}
}

// deliver forwards a response back to the origin of the request.
func (s *Server) deliver(from *peer, msg *Message) {
	s.mu.Lock()
	req, ok := s.pending[msg.ID]
	if ok {
		delete(s.pending, msg.ID)
	}
	s.mu.Unlock()

	if !ok {
		log.Printf("ipc: dropping response with unknown id %q from %q", msg.ID, from.name)
		return
	}
	out := *msg
	out.From = from.name
	if err := req.origin.write(&out); err != nil {
		log.Printf("ipc: deliver response %q: %v", msg.ID, err)
	}
}

func (s *Server) reply(p *peer, id string, payload json.RawMessage) {
	if id == "" {
		return
	}
	_ = p.write(&Message{ID: id, Type: TypeResponse, From: "broker", Payload: payload})
}

func (s *Server) replyErr(p *peer, id, err string) {
	if id == "" {
		log.Printf("ipc: %s", err)
		return
	}
	_ = p.write(&Message{ID: id, Type: TypeError, From: "broker", Err: err})
}

func (s *Server) peerNames() json.RawMessage {
	s.mu.RLock()
	names := make([]string, 0, len(s.peers))
	for name := range s.peers {
		names = append(names, name)
	}
	s.mu.RUnlock()
	raw, _ := json.Marshal(names)
	return raw
}

func (p *peer) write(msg *Message) error {
	p.wmu.Lock()
	defer p.wmu.Unlock()
	return p.enc.Encode(msg)
}

// sweepLoop drops stale pending requests so a silent peer cannot leak them.
func (s *Server) sweepLoop() {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for range ticker.C {
		if s.isClosed() {
			return
		}
		s.mu.Lock()
		for id, req := range s.pending {
			if time.Since(req.at) > pendingTTL {
				delete(s.pending, id)
			}
		}
		s.mu.Unlock()
	}
}
