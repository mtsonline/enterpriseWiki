package sdkhost

import (
	"context"
	"net"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// fakeEvents is an EventStore in memory: due events of one plugin.
type fakeEvents struct {
	mu      sync.Mutex
	due     []int64 // ids not handed out
	acked   []int64
	retried map[int64]time.Duration
	resync  []string
	wake    chan struct{}
	claimed []int // n of each claim with events
}

func (f *fakeEvents) Claim(_ context.Context, pluginID string, n int) ([]*pluginv1.Event, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if pluginID != "test.events" {
		return nil, nil
	}
	k := min(n, len(f.due))
	var out []*pluginv1.Event
	for _, id := range f.due[:k] {
		out = append(out, &pluginv1.Event{Id: id, Type: "core.element.updated"})
	}
	f.due = f.due[k:]
	if k > 0 {
		f.claimed = append(f.claimed, n)
	}
	return out, nil
}

func (f *fakeEvents) Ack(_ context.Context, _ string, ids []int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.acked = append(f.acked, ids...)
	return nil
}

func (f *fakeEvents) Retry(_ context.Context, _ string, id int64, wait time.Duration, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.retried[id] = wait
	return nil
}

func (f *fakeEvents) Wake() <-chan struct{} { return f.wake }
func (f *fakeEvents) MaxCredit() int        { return 3 }
func (f *fakeEvents) Resync(_ context.Context, _ string, confirmed bool) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if confirmed {
		f.resync = nil
	}
	return f.resync, nil
}

func (f *fakeEvents) add(ids ...int64) {
	f.mu.Lock()
	f.due = append(f.due, ids...)
	f.mu.Unlock()
}

func eventsClient(t *testing.T, store EventStore, heartbeat time.Duration) pluginv1.EventsClient {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "events.sock")
	lis, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer()
	pluginv1.RegisterEventsServer(srv, &eventService{pluginID: "test.events", store: store, heartbeat: heartbeat})
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	conn, err := grpc.NewClient("unix://"+sock, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return pluginv1.NewEventsClient(conn)
}

// TestEventStream: the host never has more events out than the credit
// (at most its limit), acknowledgements and retries reach the store,
// heartbeats keep a quiet stream alive, and a resync comes first.
func TestEventStream(t *testing.T) {
	store := &fakeEvents{retried: map[int64]time.Duration{}, wake: make(chan struct{})}
	store.add(1, 2, 3, 4, 5, 6)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c := eventsClient(t, store, 50*time.Millisecond)

	stream, err := c.Subscribe(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// a credit of 10 is held to the limit of 3
	if err := stream.Send(&pluginv1.EventFlow{Msg: &pluginv1.EventFlow_Start{Start: &pluginv1.SubscribeStart{Credit: 10}}}); err != nil {
		t.Fatal(err)
	}
	next := func() *pluginv1.EventDelivery {
		t.Helper()
		d, err := stream.Recv()
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	nextEvent := func() int64 {
		t.Helper()
		for {
			if ev := next().GetEvent(); ev != nil {
				return ev.GetId()
			}
		}
	}
	var got []int64
	for range 3 {
		got = append(got, nextEvent())
	}
	// no fourth event without more credit: only heartbeats come
	for range 3 {
		if d := next(); d.GetHeartbeat() == nil {
			t.Fatalf("beyond the credit: %v", d)
		}
	}
	send := func(m *pluginv1.EventFlow) {
		t.Helper()
		if err := stream.Send(m); err != nil {
			t.Fatal(err)
		}
	}
	send(&pluginv1.EventFlow{Msg: &pluginv1.EventFlow_Ack{Ack: &pluginv1.EventAck{Ids: []int64{1, 2}}}})
	send(&pluginv1.EventFlow{Msg: &pluginv1.EventFlow_Retry{Retry: &pluginv1.EventRetry{Id: 3, AfterMs: 1500, Reason: "later"}}})
	send(&pluginv1.EventFlow{Msg: &pluginv1.EventFlow_Credit{Credit: 2}})
	got = append(got, nextEvent(), nextEvent())
	if !slices.Equal(got, []int64{1, 2, 3, 4, 5}) {
		t.Fatalf("events %v", got)
	}
	// a wait of more than a day is refused, the stream ends
	send(&pluginv1.EventFlow{Msg: &pluginv1.EventFlow_Retry{Retry: &pluginv1.EventRetry{Id: 4, AfterMs: int64(25 * time.Hour / time.Millisecond)}}})
	for {
		_, err := stream.Recv()
		if err != nil {
			if status.Code(err) != codes.InvalidArgument {
				t.Fatalf("a too long wait: %v", err)
			}
			break
		}
	}
	store.mu.Lock()
	if !slices.Equal(store.acked, []int64{1, 2}) || store.retried[3] != 1500*time.Millisecond || slices.Max(store.claimed) > 3 {
		t.Fatalf("store: acked %v, retried %v, claimed %v", store.acked, store.retried, store.claimed)
	}
	store.resync = []string{"core.element.updated"}
	store.mu.Unlock()

	// events removed unread: every stream begins with the resync, until the
	// plugin says it is done
	for _, done := range []bool{false, false, true} {
		s, err := c.Subscribe(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Send(&pluginv1.EventFlow{Msg: &pluginv1.EventFlow_Start{Start: &pluginv1.SubscribeStart{Credit: 1, Resynced: done}}}); err != nil {
			t.Fatal(err)
		}
		d, err := s.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if r := d.GetResyncRequired(); (r != nil) == done {
			t.Fatalf("resynced %v: %v", done, d)
		}
	}

	// the first message must be start
	s, err := c.Subscribe(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Send(&pluginv1.EventFlow{Msg: &pluginv1.EventFlow_Credit{Credit: 1}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Recv(); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("without start: %v", err)
	}
}
