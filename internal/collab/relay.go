package collab

import (
	"encoding/binary"
	"encoding/json"
	"strings"
	"sync"

	"github.com/mtsonline/enterprisewiki/internal/cluster"
)

// Channels of live editing on the cluster network.
const (
	chanMessage  byte = 1 // [len key][key][message]
	chanPresence byte = 2 // [len key][key][JSON list of Present]
)

// maxKey bounds the key of a room from another node (with its site).
const maxKey = 600

// Relays carry the rooms of the hubs of a process (one hub per site of an
// instance) between the nodes of a cluster (plan-cluster-relay-technik.md):
// a message goes to the nodes that have editors in its room, and only
// there; every node tells the others who edits which room, so that the
// list of editors and the limit of persons count for the whole cluster.
// Nothing about rights travels: every node checks its own editors as
// before. The key of a room travels with the name of its site, so the
// rooms of two sites never meet.
type Relays struct {
	net *cluster.Network

	mu    sync.Mutex
	sites map[string]*Relay
}

// Relay is the part of Relays for the hub of one site.
type Relay struct {
	site string
	hub  *Hub
	all  *Relays

	mu sync.Mutex
	at map[string]map[int64]bool // room -> nodes with editors there
}

// NewRelays registers the channels of live editing on the network and is
// told when nodes come and go; Add connects the hubs.
func NewRelays(n *cluster.Network) *Relays {
	rs := &Relays{net: n, sites: map[string]*Relay{}}
	n.Handle(chanMessage, rs.message)
	n.Handle(chanPresence, rs.presence)
	prev := n.OnPeer
	n.OnPeer = func(id int64, up bool) {
		for _, r := range rs.relays() {
			if up {
				// a node that connects (again) learns the rooms of this one
				for key, list := range r.hub.Rooms() {
					r.send(id, chanPresence, key, mustJSON(list))
				}
			} else {
				r.forget(id)
				r.hub.NodeGone(id)
			}
		}
		if prev != nil {
			prev(id, up)
		}
	}
	return rs
}

// Add connects the hub of site to the cluster.
func (rs *Relays) Add(site string, hub *Hub) *Relay {
	r := &Relay{site: site, hub: hub, all: rs, at: map[string]map[int64]bool{}}
	rs.mu.Lock()
	rs.sites[site] = r
	rs.mu.Unlock()
	hub.Remote = r
	return r
}

// Remove disconnects the hub of site (the site was closed).
func (rs *Relays) Remove(site string) {
	rs.mu.Lock()
	delete(rs.sites, site)
	rs.mu.Unlock()
}

func (rs *Relays) relays() []*Relay {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	out := make([]*Relay, 0, len(rs.sites))
	for _, r := range rs.sites {
		out = append(out, r)
	}
	return out
}

// route finds the relay of a key from another node (site and room).
func (rs *Relays) route(payload []byte) (*Relay, string, []byte, bool) {
	key, data, ok := unwrap(payload)
	if !ok {
		return nil, "", nil, false
	}
	site, room, ok := strings.Cut(key, "\x00")
	if !ok || room == "" {
		return nil, "", nil, false
	}
	rs.mu.Lock()
	r := rs.sites[site]
	rs.mu.Unlock()
	return r, room, data, r != nil
}

func (rs *Relays) message(from int64, payload []byte) {
	r, room, data, ok := rs.route(payload)
	if !ok || len(data) > MaxMessage {
		return
	}
	r.hub.FromRemote(room, data)
}

func (rs *Relays) presence(from int64, payload []byte) {
	if r, room, data, ok := rs.route(payload); ok {
		r.presence(from, room, data)
	}
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func envelope(key string, data []byte) []byte {
	out := make([]byte, 2+len(key)+len(data))
	binary.BigEndian.PutUint16(out, uint16(len(key))) // #nosec G115 -- keys are short (checked by maxKey on the other side)
	copy(out[2:], key)
	copy(out[2+len(key):], data)
	return out
}

func unwrap(payload []byte) (string, []byte, bool) {
	if len(payload) < 2 {
		return "", nil, false
	}
	n := int(binary.BigEndian.Uint16(payload))
	if n == 0 || n > maxKey || len(payload) < 2+n {
		return "", nil, false
	}
	return string(payload[2 : 2+n]), payload[2+n:], true
}

func (r *Relay) send(to int64, ch byte, key string, data []byte) {
	// a node without connection catches up when it connects
	_ = r.all.net.Send(to, ch, envelope(r.site+"\x00"+key, data))
}

// Publish implements Remote.
func (r *Relay) Publish(key string, data []byte) {
	r.mu.Lock()
	nodes := make([]int64, 0, len(r.at[key]))
	for id := range r.at[key] {
		nodes = append(nodes, id)
	}
	r.mu.Unlock()
	for _, id := range nodes {
		r.send(id, chanMessage, key, data)
	}
}

// Present implements Remote: every connected node is told (it may get its
// first editor of the room at any moment).
func (r *Relay) Present(key string, users []Present) {
	b := mustJSON(users)
	for _, id := range r.all.net.Peers() {
		r.send(id, chanPresence, key, b)
	}
}

func (r *Relay) presence(from int64, key string, data []byte) {
	var list []Present
	if json.Unmarshal(data, &list) != nil || len(list) > 1000 {
		return
	}
	r.mu.Lock()
	if len(list) == 0 {
		delete(r.at[key], from)
		if len(r.at[key]) == 0 {
			delete(r.at, key)
		}
	} else {
		if r.at[key] == nil {
			r.at[key] = map[int64]bool{}
		}
		r.at[key][from] = true
	}
	r.mu.Unlock()
	r.hub.RemotePresent(from, key, list)
}

func (r *Relay) forget(node int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for key, nodes := range r.at {
		delete(nodes, node)
		if len(nodes) == 0 {
			delete(r.at, key)
		}
	}
}
