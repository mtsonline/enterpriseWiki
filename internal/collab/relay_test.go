package collab

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/mtsonline/enterprisewiki/internal/cluster"
)

// twoNodes starts two nodes of one cluster, each with its hub and relay.
func twoNodes(t *testing.T) (h1, h2 *Hub, stop2 func()) {
	t.Helper()
	n1, n2, stop2 := clusterPair(t, "wiki")
	return n1["wiki"], n2["wiki"], stop2
}

// clusterPair starts two nodes of one cluster, each with a hub per site.
func clusterPair(t *testing.T, sites ...string) (n1, n2 map[string]*Hub, stop2 func()) {
	t.Helper()
	a, err := cluster.NewAuthority("test")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	known, addrs := map[int64]string{}, map[int64]string{}
	trust := func(id int64, fp string) bool { mu.Lock(); defer mu.Unlock(); return known[id] == fp }
	start := func(id int64) (map[string]*Hub, context.CancelFunc) {
		key, err := cluster.NewKey()
		if err != nil {
			t.Fatal(err)
		}
		cert, err := a.Issue(id, key.Public())
		if err != nil {
			t.Fatal(err)
		}
		ident := &cluster.Identity{ID: id, Cert: cert, Key: key, CAs: []*x509.Certificate{a.Cert}, Trust: trust}
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		known[id], addrs[id] = cluster.Fingerprint(cert), ln.Addr().String()
		mu.Unlock()
		n := &cluster.Network{ID: id, Identity: ident, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
			Nodes: func(context.Context) ([]cluster.Node, error) {
				mu.Lock()
				defer mu.Unlock()
				var out []cluster.Node
				for other, addr := range addrs {
					if other != id {
						out = append(out, cluster.Node{ID: other, Addr: addr})
					}
				}
				return out, nil
			}}
		rs := NewRelays(n)
		hubs := map[string]*Hub{}
		for _, site := range sites {
			hubs[site] = NewHub()
			rs.Add(site, hubs[site])
		}
		ctx, cancel := context.WithCancel(context.Background())
		go func() { _ = n.Serve(ctx, tls.NewListener(ln, ident.TLS())) }()
		t.Cleanup(cancel)
		deadline := time.Now().Add(20 * time.Second)
		for id == 2 && len(n.Peers()) < 1 {
			if time.Now().After(deadline) {
				t.Fatal("the nodes did not connect")
			}
			time.Sleep(20 * time.Millisecond)
		}
		return hubs, cancel
	}
	n1, _ = start(1)
	n2, c2 := start(2)
	return n1, n2, c2
}

// next returns the next frame of p of type typ, skipping others.
func next(t *testing.T, p *peer, typ websocket.MessageType) frame {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case f := <-p.send:
			if f.typ == typ {
				return f
			}
		case <-deadline:
			t.Fatal("no frame arrived")
		}
	}
}

// waitPeers waits until p is told about want other editors.
func waitPeers(t *testing.T, p *peer, want int) control {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case f := <-p.send:
			if f.typ != websocket.MessageText {
				continue
			}
			var c control
			if json.Unmarshal(f.data, &c) == nil && c.Peers == want {
				return c
			}
		case <-deadline:
			t.Fatalf("not told about %d other editors", want)
		}
	}
}

// TestRelayAcrossNodes (plan-cluster-relay-technik.md): editors of one
// document at two nodes see each other and each other's changes; the
// first one in the cluster leads; the limit of persons counts for the
// whole cluster; when a node goes away, its editors leave the list.
func TestRelayAcrossNodes(t *testing.T) {
	h1, h2, stop2 := twoNodes(t)
	h1.Limits = func() (int, int) { return 2, 5 }
	h2.Limits = h1.Limits
	anna, err := h1.join("doc", User{ID: 1, Name: "Anna"})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond) // anna is earlier than ben
	ben, err := h2.join("doc", User{ID: 2, Name: "Ben"})
	if err != nil {
		t.Fatal(err)
	}
	ca := waitPeers(t, anna, 1)
	cb := waitPeers(t, ben, 1)
	if !ca.Leader || cb.Leader || ca.Users[0].Name != "Ben" || cb.Users[0].Name != "Anna" {
		t.Fatalf("lists: anna %+v, ben %+v", ca, cb)
	}
	// a change at node 2 reaches node 1, and back
	h2.broadcast(ben, []byte{MsgSync, 9})
	if f := next(t, anna, websocket.MessageBinary); len(f.data) != 2 || f.data[1] != 9 {
		t.Fatalf("anna got %v", f.data)
	}
	h1.broadcast(anna, []byte{MsgSync, 7})
	if f := next(t, ben, websocket.MessageBinary); len(f.data) != 2 || f.data[1] != 7 {
		t.Fatalf("ben got %v", f.data)
	}
	// the room is full in the cluster: a third person at node 1 is refused
	if _, err := h1.join("doc", User{ID: 3}); err != ErrFull {
		t.Fatalf("a third person in a room for two: %v", err)
	}
	// a message type an editor could not send is not delivered
	h1.FromRemote("doc", []byte{42})
	select {
	case f := <-anna.send:
		if f.typ == websocket.MessageBinary {
			t.Fatalf("a foreign message type was delivered: %v", f.data)
		}
	default:
	}
	// node 2 goes away: ben leaves the list at node 1
	stop2()
	if c := waitPeers(t, anna, 0); !c.Leader {
		t.Fatalf("after node 2 left: %+v", c)
	}
	if _, err := h1.join("doc", User{ID: 3}); err != nil {
		t.Fatalf("a place is free again: %v", err)
	}
}

// TestRelaySitesApart: two sites of an instance at two nodes: the editors
// of a document of one site never meet those of the same document of the
// other site (the key of a room travels with its site).
func TestRelaySitesApart(t *testing.T) {
	n1, n2, _ := clusterPair(t, "a", "b")
	anna, err := n1["a"].join("doc", User{ID: 1, Name: "Anna"})
	if err != nil {
		t.Fatal(err)
	}
	ben, err := n2["b"].join("doc", User{ID: 2, Name: "Ben"})
	if err != nil {
		t.Fatal(err)
	}
	cara, err := n2["a"].join("doc", User{ID: 3, Name: "Cara"})
	if err != nil {
		t.Fatal(err)
	}
	// anna and cara (site a) see each other; ben (site b) sees nobody
	if c := waitPeers(t, cara, 1); c.Users[0].Name != "Anna" {
		t.Fatalf("cara: %+v", c)
	}
	n2["b"].broadcast(ben, []byte{MsgSync, 5})
	n2["a"].broadcast(cara, []byte{MsgSync, 6})
	if f := next(t, anna, websocket.MessageBinary); len(f.data) != 2 || f.data[1] != 6 {
		t.Fatalf("anna got a change of another site: %v", f.data)
	}
	if n := n1["b"].Peers("doc"); n != 0 {
		t.Fatalf("site b at node 1 has %d editors", n)
	}
}
