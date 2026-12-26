package collab

import (
	"testing"
	"time"
)

// TestRoomsIndependent: a room holding its lock (for example while it
// hands a message to many peers) never holds up the messages of another
// room, and leaving the last peer removes only its own room.
func TestRoomsIndependent(t *testing.T) {
	h := NewHub()
	a1, err := h.join("a", User{ID: 1})
	if err != nil {
		t.Fatal(err)
	}
	b1, err := h.join("b", User{ID: 1})
	if err != nil {
		t.Fatal(err)
	}
	b2, err := h.join("b", User{ID: 2})
	if err != nil {
		t.Fatal(err)
	}
	drain := func(p *peer) {
		for len(p.send) > 0 {
			<-p.send
		}
	}
	drain(b2)
	a1.room.mu.Lock() // room a is busy
	done := make(chan struct{})
	go func() {
		h.broadcast(b1, []byte{MsgSync, 1})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		a1.room.mu.Unlock()
		t.Fatal("a message of room b waited for room a")
	}
	a1.room.mu.Unlock()
	if f := <-b2.send; len(f.data) != 2 || f.data[0] != MsgSync {
		t.Fatalf("room b got %v", f.data)
	}
	if h.Peers("a") != 1 || h.Peers("b") != 2 {
		t.Fatalf("peers: a %d, b %d", h.Peers("a"), h.Peers("b"))
	}
	h.leave("a", a1)
	if h.Peers("a") != 0 || h.Peers("b") != 2 {
		t.Fatalf("after leaving a: a %d, b %d", h.Peers("a"), h.Peers("b"))
	}
	if _, ok := h.rooms["a"]; ok {
		t.Fatal("the empty room stays")
	}
}
