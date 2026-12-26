package collab

import (
	"encoding/binary"
	"encoding/json"
	"sync"

	"github.com/mtsonline/enterprisewiki/internal/cluster"
)

// Channels of live editing on the cluster network.
const (
	chanMessage  byte = 1 // [len key][key][message]
	chanPresence byte = 2 // [len key][key][JSON list of Present]
)

// maxKey bounds the key of a room from another node.
const maxKey = 512

// Relay carries the rooms of a hub between the nodes of a cluster
// (plan-cluster-relay-technik.md): a message goes to the nodes that have
// editors in its room, and only there; every node tells the others who
// edits which room, so that the list of editors and the limit of persons
// count for the whole cluster. Nothing about rights travels: every node
// checks its own editors as before.
type Relay struct {
	hub *Hub
	net *cluster.Network

	mu sync.Mutex
	at map[string]map[int64]bool // room -> nodes with editors there
}

// NewRelay connects hub and the network; it registers its channels and is
// told when nodes come and go.
func NewRelay(hub *Hub, n *cluster.Network) *Relay {
	r := &Relay{hub: hub, net: n, at: map[string]map[int64]bool{}}
	n.Handle(chanMessage, r.message)
	n.Handle(chanPresence, r.presence)
	prev := n.OnPeer
	n.OnPeer = func(id int64, up bool) {
		if up {
			// a node that connects (again) learns the rooms of this one
			for key, list := range hub.Rooms() {
				r.send(id, chanPresence, key, mustJSON(list))
			}
		} else {
			r.forget(id)
			hub.NodeGone(id)
		}
		if prev != nil {
			prev(id, up)
		}
	}
	hub.Remote = r
	return r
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
	_ = r.net.Send(to, ch, envelope(key, data)) // a node without connection catches up when it connects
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
	for _, id := range r.net.Peers() {
		r.send(id, chanPresence, key, b)
	}
}

func (r *Relay) message(from int64, payload []byte) {
	key, data, ok := unwrap(payload)
	if !ok || len(data) > MaxMessage {
		return
	}
	r.hub.FromRemote(key, data)
}

func (r *Relay) presence(from int64, payload []byte) {
	key, data, ok := unwrap(payload)
	if !ok {
		return
	}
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
