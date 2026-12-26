// Package collab relays the messages of live editing (Yjs sync and
// awareness, y-protocols) between the editors of one document.
//
// The server keeps no document state: the first editor of a room starts
// from the saved content, later editors receive the state from the others.
// Messages are relayed unchanged after a type check; the server only adds
// JSON control messages (text frames) with the peers of the room.
//
// Limits (security): editors must keep their right to edit (checked again
// periodically), message size, message rate, peers per room and the send
// queue per peer are bounded; slow peers are disconnected.
package collab

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/mtsonline/enterprisewiki/internal/safe"
)

// Message types of y-protocols (first byte of a binary message) that are
// relayed: sync, awareness and saved (custom: "a new revision was saved").
const (
	MsgSync      = 0
	MsgAwareness = 1
	MsgSaved     = 3
)

// Limits.
const (
	MaxMessage   = 4 << 20 // bytes per message (the initial sync of a large page)
	queueSize    = 256     // messages waiting per peer
	ratePerSec   = 100     // messages per second and peer (burst: 2x)
	RecheckEvery = 30 * time.Second
	pingEvery    = 25 * time.Second
)

// User identifies an editor.
type User struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// Hub holds the rooms (one per document). Its lock guards only the map of
// rooms (joining and leaving); each room has its own lock for its peers, so
// the messages of one room never wait for another room (the load test of
// live collaboration: one lock for all rooms let thousands of working
// groups wait for each other). Lock order: Hub.mu before room.mu.
type Hub struct {
	mu    sync.Mutex
	rooms map[string]*room
	seq   uint64
	// Limits returns the persons per document and the connections per
	// person and document (expert settings of the app; nil: 50 and 5).
	Limits func() (persons, perPerson int)
	// Remote carries the rooms to the other nodes of a cluster (nil: one
	// node). It is set before the first editor joins.
	Remote Remote
}

// Remote carries the messages of rooms between the nodes of a cluster
// (internal/collab/relay.go over internal/cluster).
type Remote interface {
	// Publish sends a message of room key to the nodes with editors there.
	Publish(key string, data []byte)
	// Present tells the other nodes who edits room key at this node now
	// (none: the node left the room).
	Present(key string, users []Present)
}

// Present is an editor of a room at some node: who, and since when (the
// one who joined first in the whole cluster leads the room).
type Present struct {
	User User      `json:"user"`
	At   time.Time `json:"at"`
}

// NewHub creates a hub.
func NewHub() *Hub { return &Hub{rooms: map[string]*room{}} }

type room struct {
	key   string
	mu    sync.Mutex
	peers map[*peer]bool
	// remote: the editors of the room at other nodes, by node
	remote map[int64][]Present
}

type peer struct {
	user User
	room *room // the room it joined (fixed for its life)
	seq  uint64
	at   time.Time // when it joined (who leads the room in a cluster)
	// Yjs client id and last awareness clock (see stampAwareness)
	client, clock uint64
	bound         bool
	send          chan frame
	quit          chan struct{}
	once          sync.Once
}

type frame struct {
	typ  websocket.MessageType
	data []byte
}

func (p *peer) close() { p.once.Do(func() { close(p.quit) }) }

// Limits returns the persons per document and the connections of one
// person per document (tabs, devices); set by the application (expert
// settings).

// ErrTooManyConnections: the person has too many connections to the room.
var ErrTooManyConnections = errors.New("too many connections of this person to the document")

// ErrFull is returned when a room has the allowed number of persons.
var ErrFull = errors.New("too many editors of this document")

// Peers returns the number of editors in a room.
func (h *Hub) Peers(key string) int {
	h.mu.Lock()
	r := h.rooms[key]
	h.mu.Unlock()
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.peers)
}

func (h *Hub) join(key string, u User) (*peer, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := h.rooms[key]
	if r == nil {
		r = &room{key: key, peers: map[*peer]bool{}}
		h.rooms[key] = r
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	// S-06: persons are counted, not connections; one person cannot fill
	// a room with connections. In a cluster the editors at the other nodes
	// count as well.
	mine, persons := 0, map[int64]bool{}
	for q := range r.peers {
		persons[q.user.ID] = true
		if q.user.ID == u.ID {
			mine++
		}
	}
	for _, list := range r.remote {
		for _, q := range list {
			persons[q.User.ID] = true
			if q.User.ID == u.ID {
				mine++
			}
		}
	}
	maxPersons, perPerson := 50, 5
	if h.Limits != nil {
		maxPersons, perPerson = h.Limits()
	}
	if mine >= perPerson {
		return nil, ErrTooManyConnections
	}
	if !persons[u.ID] && len(persons) >= maxPersons {
		return nil, ErrFull
	}
	h.seq++
	p := &peer{user: u, room: r, seq: h.seq, at: time.Now(), send: make(chan frame, queueSize), quit: make(chan struct{})}
	r.peers[p] = true
	h.announce(r)
	h.present(key, r)
	return p, nil
}

// present tells the other nodes who edits the room here (r.mu held).
func (h *Hub) present(key string, r *room) {
	if h.Remote == nil {
		return
	}
	list := make([]Present, 0, len(r.peers))
	for p := range r.peers {
		list = append(list, Present{User: p.user, At: p.at})
	}
	h.Remote.Present(key, list)
}

func (h *Hub) leave(key string, p *peer) {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := p.room
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.peers[p] {
		return
	}
	delete(r.peers, p)
	p.close()
	h.present(key, r)
	if len(r.peers) == 0 && len(r.remote) == 0 {
		if h.rooms[key] == r {
			delete(h.rooms, key)
		}
		return
	}
	if p.bound {
		// the cursor disappears at once (not only after the awareness timeout)
		u := appendVarUint(appendVarUint(appendVarUint(nil, 1), p.client), p.clock+1)
		gone := appendBytes([]byte{MsgAwareness}, appendBytes(u, []byte("null")))
		for o := range r.peers {
			h.deliver(o, frame{websocket.MessageBinary, gone})
		}
		if h.Remote != nil {
			h.Remote.Publish(key, gone)
		}
	}
	h.announce(r)
}

// control is the JSON message about the peers of a room. Leader is the
// editor that joined first (it saves automatically where a type does so).
type control struct {
	Type   string `json:"type"`
	Peers  int    `json:"peers"`
	Leader bool   `json:"leader"`
	First  bool   `json:"first"`
	Users  []User `json:"users"`
}

// announce sends every peer the list of the others (r.mu held).
func (h *Hub) announce(r *room) {
	all := make([]*peer, 0, len(r.peers))
	for p := range r.peers {
		all = append(all, p)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].seq < all[j].seq })
	// the editors at other nodes, and the earliest of them: who joined
	// first in the whole cluster leads (at equal times the local one)
	var others []User
	var firstRemote time.Time
	for _, list := range r.remote {
		for _, q := range list {
			others = append(others, q.User)
			if firstRemote.IsZero() || q.At.Before(firstRemote) {
				firstRemote = q.At
			}
		}
	}
	for _, p := range all {
		users := []User{}
		for _, o := range all {
			if o != p {
				users = append(users, o.user)
			}
		}
		users = append(users, others...)
		lead := all[0] == p && (firstRemote.IsZero() || !firstRemote.Before(p.at))
		b, _ := json.Marshal(control{Type: "peers", Peers: len(users), Leader: lead, First: len(users) == 0, Users: users})
		h.deliver(p, frame{websocket.MessageText, b})
	}
}

// FromRemote delivers a message of room key that came from another node to
// the editors here (it is not passed on: every node sends to all others).
func (h *Hub) FromRemote(key string, data []byte) {
	h.mu.Lock()
	r := h.rooms[key]
	h.mu.Unlock()
	if r == nil || len(data) == 0 {
		return
	}
	switch data[0] {
	case MsgSync, MsgAwareness, MsgSaved:
	default:
		return // only what an editor here could have sent
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for p := range r.peers {
		h.deliver(p, frame{websocket.MessageBinary, data})
	}
}

// RemotePresent records who edits room key at node (none: nobody there any
// more) and tells the editors here.
func (h *Hub) RemotePresent(node int64, key string, list []Present) {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := h.rooms[key]
	if r == nil {
		if len(list) == 0 {
			return
		}
		r = &room{key: key, peers: map[*peer]bool{}}
		h.rooms[key] = r
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.remote == nil {
		r.remote = map[int64][]Present{}
	}
	if len(list) == 0 {
		delete(r.remote, node)
	} else {
		r.remote[node] = list
	}
	if len(r.peers) == 0 && len(r.remote) == 0 {
		delete(h.rooms, key)
		return
	}
	h.announce(r)
}

// NodeGone forgets the editors of a node that left the cluster or lost its
// connection; they join again through another node.
func (h *Hub) NodeGone(node int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for key, r := range h.rooms {
		r.mu.Lock()
		if _, ok := r.remote[node]; ok {
			delete(r.remote, node)
			if len(r.peers) == 0 && len(r.remote) == 0 {
				delete(h.rooms, key)
			} else {
				h.announce(r)
			}
		}
		r.mu.Unlock()
	}
}

// Rooms returns the keys of the rooms with editors at this node and who
// they are (a node that connects again is told them).
func (h *Hub) Rooms() map[string][]Present {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := map[string][]Present{}
	for key, r := range h.rooms {
		r.mu.Lock()
		for p := range r.peers {
			out[key] = append(out[key], Present{User: p.user, At: p.at})
		}
		r.mu.Unlock()
	}
	return out
}

// deliver queues a frame; a peer whose queue is full is disconnected.
func (h *Hub) deliver(p *peer, f frame) {
	select {
	case p.send <- f:
	default:
		p.close()
	}
}

// broadcast sends data to every other peer of the room of from (only that
// room is locked).
func (h *Hub) broadcast(from *peer, data []byte) {
	r := from.room
	r.mu.Lock()
	defer r.mu.Unlock()
	for p := range r.peers {
		if p != from {
			h.deliver(p, frame{websocket.MessageBinary, data})
		}
	}
	if h.Remote != nil && len(r.remote) > 0 {
		h.Remote.Publish(r.key, data)
	}
}

// Serve relays the messages of one editor until the connection ends, the
// context is cancelled or allowed reports false (checked every RecheckEvery).
func (h *Hub) Serve(ctx context.Context, c *websocket.Conn, key string, u User, allowed func(context.Context) bool) error {
	c.SetReadLimit(MaxMessage)
	p, err := h.join(key, u)
	if err != nil {
		_ = c.Close(websocket.StatusTryAgainLater, err.Error())
		return err
	}
	defer h.leave(key, p)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// writer; a panic in it ends this connection (cancel), not the wiki
	safe.Go(nil, "collaborative editing: writer", func() {
		defer cancel()
		ping := time.NewTicker(pingEvery)
		recheck := time.NewTicker(RecheckEvery)
		defer ping.Stop()
		defer recheck.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-p.quit:
				_ = c.Close(websocket.StatusPolicyViolation, "too slow")
				return
			case f := <-p.send:
				wctx, wc := context.WithTimeout(ctx, 10*time.Second)
				err := c.Write(wctx, f.typ, f.data)
				wc()
				if err != nil {
					return
				}
			case <-ping.C:
				pctx, pc := context.WithTimeout(ctx, 10*time.Second)
				err := c.Ping(pctx)
				pc()
				if err != nil {
					return
				}
			case <-recheck.C:
				if !allowed(ctx) {
					_ = c.Close(websocket.StatusPolicyViolation, "no longer allowed to edit")
					return
				}
			}
		}
	})

	// reader
	tokens, last := float64(2*ratePerSec), time.Now()
	for {
		typ, data, err := c.Read(ctx)
		if err != nil {
			if errors.Is(ctx.Err(), context.Canceled) || websocket.CloseStatus(err) != -1 {
				return nil
			}
			return err
		}
		now := time.Now()
		tokens = min(2*ratePerSec, tokens+now.Sub(last).Seconds()*ratePerSec)
		last = now
		if tokens < 1 {
			_ = c.Close(websocket.StatusPolicyViolation, "too many messages")
			return nil
		}
		tokens--
		if typ != websocket.MessageBinary || len(data) == 0 {
			continue // clients send binary y-protocols messages only
		}
		switch data[0] {
		case MsgSync:
			h.broadcast(p, data)
		case MsgSaved:
			// [3, rev, user]: the user is the sender, not what it claims
			if rev, _, err := readVarUint(data[1:]); err == nil {
				h.broadcast(p, appendVarUint(appendVarUint([]byte{MsgSaved}, rev), uint64(max(p.user.ID, 0))))
			}
		case MsgAwareness:
			p.room.mu.Lock() // client and clock of p are read by leave
			out, ok := p.stampAwareness(data)
			p.room.mu.Unlock()
			if ok {
				h.broadcast(p, out)
			}
		}
	}
}
