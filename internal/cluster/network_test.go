package cluster

import (
	"context"
	"crypto/tls"
	"io"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"
)

// cluster3 starts nodes 1, 2 and 3 of one authority on their own ports.
type testNode struct {
	net    *Network
	ln     net.Listener
	cancel context.CancelFunc
	got    chan string
	ups    chan int64
	downs  chan int64
}

func startNodes(t *testing.T, ids ...int64) (map[int64]*testNode, func(id int64) *testNode) {
	t.Helper()
	a, err := NewAuthority("test")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	known := map[int64]string{}
	addrs := map[int64]string{}
	trust := func(id int64, fp string) bool { mu.Lock(); defer mu.Unlock(); return known[id] == fp }
	idents := map[int64]*Identity{}
	for _, id := range ids {
		idents[id] = node(t, a, id, trust)
		known[id] = Fingerprint(idents[id].Cert)
	}
	nodes := map[int64]*testNode{}
	start := func(id int64) *testNode {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		addrs[id] = ln.Addr().String()
		mu.Unlock()
		ctx, cancel := context.WithCancel(context.Background())
		tn := &testNode{ln: ln, cancel: cancel, got: make(chan string, 100), ups: make(chan int64, 10), downs: make(chan int64, 10)}
		tn.net = &Network{ID: id, Identity: idents[id], Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
			Nodes: func(context.Context) ([]Node, error) {
				mu.Lock()
				defer mu.Unlock()
				var out []Node
				for other, addr := range addrs {
					if other != id {
						out = append(out, Node{ID: other, Addr: addr})
					}
				}
				return out, nil
			},
			OnPeer: func(peer int64, up bool) {
				if up {
					tn.ups <- peer
				} else {
					tn.downs <- peer
				}
			}}
		tn.net.Handle(7, func(from int64, payload []byte) { tn.got <- string(payload) })
		go func() { _ = tn.net.Serve(ctx, tls.NewListener(ln, idents[id].TLS())) }()
		nodes[id] = tn
		return tn
	}
	for _, id := range ids {
		start(id)
	}
	t.Cleanup(func() {
		for _, n := range nodes {
			n.cancel()
		}
	})
	return nodes, start
}

func waitPeers(t *testing.T, n *Network, want int) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for len(n.Peers()) < want {
		if time.Now().After(deadline) {
			t.Fatalf("node %d: %d of %d peers", n.ID, len(n.Peers()), want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func recv(t *testing.T, ch chan string) string {
	t.Helper()
	select {
	case s := <-ch:
		return s
	case <-time.After(10 * time.Second):
		t.Fatal("no frame arrived")
		return ""
	}
}

// TestClusterNetwork: three nodes connect to each other (one connection a
// pair), frames reach the node they are sent to on their channel, a node
// that stops is noticed by the others and connects again when it is back.
func TestClusterNetwork(t *testing.T) {
	nodes, start := startNodes(t, 1, 2, 3)
	for _, n := range nodes {
		waitPeers(t, n.net, 2)
	}
	for _, from := range []int64{1, 2, 3} {
		for _, to := range []int64{1, 2, 3} {
			if from == to {
				continue
			}
			msg := string(rune('0'+from)) + ">" + string(rune('0'+to))
			if err := nodes[from].net.Send(to, 7, []byte(msg)); err != nil {
				t.Fatalf("send %s: %v", msg, err)
			}
			if got := recv(t, nodes[to].got); got != msg {
				t.Fatalf("frame %s: got %q", msg, got)
			}
		}
	}
	// node 3 stops: the others notice it
	nodes[3].cancel()
	for _, id := range []int64{1, 2} {
		select {
		case d := <-nodes[id].downs:
			if d != 3 {
				t.Fatalf("node %d: down %d", id, d)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("node %d did not notice that node 3 stopped", id)
		}
	}
	if err := nodes[1].net.Send(3, 7, []byte("lost")); err == nil {
		t.Fatal("a frame to a stopped node was accepted")
	}
	// back (on a new port): connected again
	n3 := start(3)
	waitPeers(t, n3.net, 2)
	waitPeers(t, nodes[1].net, 2)
	if err := nodes[1].net.Send(3, 7, []byte("again")); err != nil {
		t.Fatal(err)
	}
	if got := recv(t, n3.got); got != "again" {
		t.Fatalf("after the restart: %q", got)
	}
	// too large
	if err := nodes[1].net.Send(2, 7, make([]byte, MaxFrame)); err == nil {
		t.Fatal("a frame larger than the limit was accepted")
	}
}
