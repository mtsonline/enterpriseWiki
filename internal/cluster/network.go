package cluster

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"sync"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/safe"
)

// Limits of the network between nodes.
const (
	// MaxFrame is the largest frame: one message of live editing (see
	// collab.MaxMessage) with room for its envelope.
	MaxFrame = 4<<20 + 4096
	// sendQueue is the number of frames waiting per connection. A peer that
	// cannot keep up is disconnected instead of holding up the others; it
	// connects again and the rooms catch up through their own protocol.
	sendQueue = 4096
	// frameRate and byteRate bound what one peer may send per second (a
	// node out of control must not flood the others).
	frameRate = 50000
	byteRate  = 256 << 20
	// dialMin and dialMax bound the wait before connecting again.
	dialMin = 100 * time.Millisecond
	dialMax = 5 * time.Second
)

// Node is another node of the cluster as the list of nodes names it.
type Node struct {
	ID   int64
	Addr string // host:port of its cluster listener
}

// Handler receives a frame of a channel from node from. It must not block:
// it runs on the reading loop of the connection.
type Handler func(from int64, payload []byte)

// Network keeps one connection to every other node and carries frames on
// channels between them. The node with the smaller number connects to the
// one with the larger number, so every pair has one connection.
type Network struct {
	ID       int64
	Identity *Identity
	// Nodes returns the other nodes that are alive (the list of nodes).
	Nodes func(ctx context.Context) ([]Node, error)
	// OnPeer is told when the connection to a node comes up or goes down
	// (live editing announces its rooms again on up).
	OnPeer func(id int64, up bool)
	Log    *slog.Logger

	mu       sync.Mutex
	peers    map[int64]*conn
	handlers map[byte]Handler
	dialing  map[int64]bool
}

// conn is the connection to one node.
type conn struct {
	id   int64
	c    net.Conn
	out  chan []byte
	once sync.Once
	done chan struct{}
}

func (c *conn) close() {
	c.once.Do(func() {
		close(c.done)
		_ = c.c.Close()
	})
}

// Handle registers the handler of a channel.
func (n *Network) Handle(channel byte, h Handler) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.handlers == nil {
		n.handlers = map[byte]Handler{}
	}
	n.handlers[channel] = h
}

// Peers returns the nodes connected now.
func (n *Network) Peers() []int64 {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make([]int64, 0, len(n.peers))
	for id := range n.peers {
		out = append(out, id)
	}
	return out
}

// ErrNoPeer is returned when there is no connection to the node.
var ErrNoPeer = errors.New("cluster: no connection to the node")

// Send puts a frame for node to in its queue without waiting. A full queue
// ends the connection (the node is too slow); the frame is not sent.
func (n *Network) Send(to int64, channel byte, payload []byte) error {
	if len(payload)+1 > MaxFrame {
		return fmt.Errorf("cluster: frame of %d bytes is too large", len(payload))
	}
	n.mu.Lock()
	p := n.peers[to]
	n.mu.Unlock()
	if p == nil {
		return ErrNoPeer
	}
	f := make([]byte, 5+len(payload))
	binary.BigEndian.PutUint32(f, uint32(len(payload)+1)) // #nosec G115 -- bounded by MaxFrame above
	f[4] = channel
	copy(f[5:], payload)
	select {
	case p.out <- f:
		return nil
	case <-p.done:
		return ErrNoPeer
	default:
		n.Log.Warn("cluster: a node does not keep up, connecting again", "node", to)
		p.close()
		return ErrNoPeer
	}
}

// Run listens on addr and keeps the connections to the other nodes until
// ctx ends.
func (n *Network) Run(ctx context.Context, addr string) error {
	// the configuration is taken anew for every connection: a renewed
	// certificate counts for the next one
	ln, err := tls.Listen("tcp", addr, &tls.Config{MinVersion: tls.VersionTLS13,
		GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) { return n.tlsConfig(), nil }})
	if err != nil {
		return err
	}
	return n.Serve(ctx, ln)
}

// tlsConfig is the configuration of the current identity.
func (n *Network) tlsConfig() *tls.Config {
	n.mu.Lock()
	id := n.Identity
	n.mu.Unlock()
	return id.TLS()
}

// Serve is Run with a listener of its own (tests).
func (n *Network) Serve(ctx context.Context, ln net.Listener) error {
	n.mu.Lock()
	if n.peers == nil {
		n.peers = map[int64]*conn{}
	}
	n.dialing = map[int64]bool{}
	n.mu.Unlock()
	safe.Go(n.Log, "cluster: closing the network", func() {
		<-ctx.Done()
		_ = ln.Close()
		n.mu.Lock()
		for _, p := range n.peers {
			p.close()
		}
		n.mu.Unlock()
	})
	safe.Go(n.Log, "cluster: dialing", func() { n.keepDialing(ctx) })
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			n.Log.Warn("cluster: accept", "err", err)
			time.Sleep(dialMin)
			continue
		}
		safe.Go(n.Log, "cluster: a connection", func() { n.accepted(ctx, c) })
	}
}

// accepted finishes the handshake of a connection from a node with a
// smaller number (the larger number never connects).
func (n *Network) accepted(ctx context.Context, c net.Conn) {
	tc, ok := c.(*tls.Conn)
	if !ok {
		_ = c.Close()
		return
	}
	_ = tc.SetDeadline(time.Now().Add(10 * time.Second))
	if err := tc.HandshakeContext(ctx); err != nil {
		n.Log.Warn("cluster: a connection was refused", "remote", c.RemoteAddr().String(), "err", err)
		_ = c.Close()
		return
	}
	_ = tc.SetDeadline(time.Time{})
	id := PeerID(tc.ConnectionState())
	if id >= n.ID {
		_ = c.Close() // that node waits for us to connect
		return
	}
	n.run(ctx, id, tc)
}

// keepDialing connects to every node with a larger number that has no
// connection, again and again with a growing wait.
func (n *Network) keepDialing(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		nodes, err := n.Nodes(ctx)
		if err == nil {
			for _, nd := range nodes {
				n.mu.Lock()
				busy := nd.ID <= n.ID || n.peers[nd.ID] != nil || n.dialing[nd.ID]
				if !busy {
					n.dialing[nd.ID] = true
				}
				n.mu.Unlock()
				if !busy {
					safe.Go(n.Log, "cluster: dialing a node", func() { n.dial(ctx, nd) })
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (n *Network) dial(ctx context.Context, nd Node) {
	defer func() {
		n.mu.Lock()
		delete(n.dialing, nd.ID)
		n.mu.Unlock()
	}()
	wait := dialMin
	for ctx.Err() == nil {
		d := tls.Dialer{NetDialer: &net.Dialer{Timeout: 5 * time.Second}, Config: n.tlsConfig()}
		c, err := d.DialContext(ctx, "tcp", nd.Addr)
		if err == nil {
			tc := c.(*tls.Conn)
			if PeerID(tc.ConnectionState()) == nd.ID {
				n.run(ctx, nd.ID, tc)
				return
			}
			_ = c.Close()
			err = errors.New("another node answered")
		}
		n.Log.Debug("cluster: connecting", "node", nd.ID, "err", err)
		// a growing wait with chance, so that nodes do not knock together
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait + time.Duration(rand.Int64N(int64(wait)))): // #nosec G404 -- spread of retries, not security
		}
		wait = min(wait*2, dialMax)
	}
}

// run carries the frames of one connection until it ends.
func (n *Network) run(ctx context.Context, id int64, c net.Conn) {
	p := &conn{id: id, c: c, out: make(chan []byte, sendQueue), done: make(chan struct{})}
	n.mu.Lock()
	if old := n.peers[id]; old != nil {
		old.close() // a new connection replaces the old one
	}
	n.peers[id] = p
	n.mu.Unlock()
	n.Log.Info("cluster: node connected", "node", id)
	if n.OnPeer != nil {
		n.OnPeer(id, true)
	}
	safe.Go(n.Log, "cluster: writing to a node", func() { n.write(p) })
	err := n.read(ctx, p)
	p.close()
	n.mu.Lock()
	if n.peers[id] == p {
		delete(n.peers, id)
	}
	n.mu.Unlock()
	n.Log.Info("cluster: node disconnected", "node", id, "err", err)
	if n.OnPeer != nil {
		n.OnPeer(id, false)
	}
}

func (n *Network) write(p *conn) {
	w := bufio.NewWriterSize(p.c, 64<<10)
	for {
		select {
		case <-p.done:
			return
		case f := <-p.out:
			if _, err := w.Write(f); err != nil {
				p.close()
				return
			}
			// write out when nothing else waits: one system call for a burst
			if len(p.out) == 0 {
				if err := w.Flush(); err != nil {
					p.close()
					return
				}
			}
		}
	}
}

// read reads frames and hands them to the handlers of their channels,
// within the limits of size and rate.
func (n *Network) read(ctx context.Context, p *conn) error {
	r := bufio.NewReaderSize(p.c, 64<<10)
	var head [4]byte
	window := time.Now()
	frames, bytes := 0, 0
	for ctx.Err() == nil {
		if _, err := io.ReadFull(r, head[:]); err != nil {
			return err
		}
		size := int(binary.BigEndian.Uint32(head[:]))
		if size < 1 || size > MaxFrame {
			return fmt.Errorf("cluster: frame of %d bytes", size)
		}
		if now := time.Now(); now.Sub(window) >= time.Second {
			window, frames, bytes = now, 0, 0
		}
		frames++
		bytes += size
		if frames > frameRate || bytes > byteRate {
			return errors.New("cluster: the node sends too much")
		}
		f := make([]byte, size)
		if _, err := io.ReadFull(r, f); err != nil {
			return err
		}
		n.mu.Lock()
		h := n.handlers[f[0]]
		n.mu.Unlock()
		if h != nil {
			h(p.id, f[1:])
		}
	}
	return ctx.Err()
}
