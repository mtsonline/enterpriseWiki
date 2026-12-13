package sdkhost

// Events.Subscribe: the events a plugin subscribed to, over one long-lived
// stream (concept 5.4a, contract host_events.proto). The plugin grants
// credit; the host never has more events out than granted. Each event is
// leased until its acknowledgement deadline (EventStore.Claim): not
// acknowledged in time, it comes again, here or on another node. Nothing is
// removed before the plugin acknowledges it.

import (
	"context"
	"errors"
	"io"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mtsonline/enterprisewiki/internal/safe"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Times of the stream.
const (
	eventHeartbeat = 5 * time.Second // a stream without traffic gets a heartbeat
	eventPoll      = 2 * time.Second // looking for due events without a wake-up
)

// maxRetryWait is the longest "not now" a plugin may ask for.
const maxRetryWait = 24 * time.Hour

// eventService is the Events service of one run of a plugin.
type eventService struct {
	pluginv1.UnimplementedEventsServer
	pluginID string
	store    EventStore
	// heartbeat is eventHeartbeat (shorter in tests)
	heartbeat time.Duration
}

// flow is what the plugin's side of the stream says, read in its own
// goroutine.
type flow struct {
	credit int
	err    error
}

// Subscribe delivers the plugin's events. The first message must be
// start; then credit, acknowledgements and retries in any order.
func (s *eventService) Subscribe(stream grpc.BidiStreamingServer[pluginv1.EventFlow, pluginv1.EventDelivery]) error {
	if s.store == nil {
		return status.Error(codes.Unimplemented, "this host delivers no events")
	}
	ctx := stream.Context()
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	start := first.GetStart()
	if start == nil {
		return status.Error(codes.InvalidArgument, "the stream begins with start")
	}
	// events were removed unread: first a full sync, then events again
	types, err := s.store.Resync(ctx, s.pluginID, start.GetResynced())
	if err != nil {
		return status.Error(codes.Unavailable, "events are not available for a moment")
	}
	if len(types) > 0 {
		return stream.Send(&pluginv1.EventDelivery{Msg: &pluginv1.EventDelivery_ResyncRequired{ResyncRequired: &pluginv1.ResyncRequired{Types: types}}})
	}
	limit := s.store.MaxCredit()
	credit := clampCredit(int(start.GetCredit()), limit)

	flows := make(chan flow, 16)
	// the stream carries what the plugin sends: a panic while reading it
	// ends this stream with an error, not the wiki
	safe.Go(nil, "plugin events: reading", func() {
		if err := safe.Do(nil, "plugin events: reading", func() error { s.read(ctx, stream, flows); return nil }); err != nil {
			select {
			case flows <- flow{err: status.Error(codes.Internal, "internal error")}:
			case <-ctx.Done():
			}
		}
	})

	beat := s.heartbeat
	if beat <= 0 {
		beat = eventHeartbeat
	}
	heartbeat := time.NewTicker(beat)
	defer heartbeat.Stop()
	poll := time.NewTicker(eventPoll)
	defer poll.Stop()
	for {
		// deliver what is due, within the credit
		if credit > 0 {
			events, err := s.store.Claim(ctx, s.pluginID, credit)
			if err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return status.Error(codes.Unavailable, "events are not available for a moment")
			}
			for _, ev := range events {
				if err := stream.Send(&pluginv1.EventDelivery{Msg: &pluginv1.EventDelivery_Event{Event: ev}}); err != nil {
					return err // not acknowledged: due again after its deadline
				}
				credit--
			}
			if len(events) > 0 {
				heartbeat.Reset(beat)
				continue
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case f := <-flows:
			if f.err != nil {
				if errors.Is(f.err, io.EOF) {
					return nil
				}
				return f.err
			}
			credit = clampCredit(credit+f.credit, limit)
		case <-s.store.Wake():
		case <-poll.C:
		case <-heartbeat.C:
			if err := stream.Send(&pluginv1.EventDelivery{Msg: &pluginv1.EventDelivery_Heartbeat{Heartbeat: timestamppb.Now()}}); err != nil {
				return err
			}
		}
	}
}

// read handles the plugin's messages: credit goes to the delivery loop,
// acknowledgements and retries straight to the store.
func (s *eventService) read(ctx context.Context, stream grpc.BidiStreamingServer[pluginv1.EventFlow, pluginv1.EventDelivery], flows chan<- flow) {
	send := func(f flow) bool {
		select {
		case flows <- f:
			return true
		case <-ctx.Done():
			return false
		}
	}
	for {
		m, err := stream.Recv()
		if err != nil {
			send(flow{err: err})
			return
		}
		switch {
		case m.GetStart() != nil:
			send(flow{err: status.Error(codes.InvalidArgument, "start only once")})
			return
		case m.GetAck() != nil:
			ids := m.GetAck().GetIds()
			if len(ids) > 1000 {
				send(flow{err: status.Error(codes.InvalidArgument, "at most 1000 acknowledgements at once")})
				return
			}
			if err := s.store.Ack(ctx, s.pluginID, ids); err != nil {
				send(flow{err: status.Error(codes.Unavailable, "acknowledgement not stored")})
				return
			}
		case m.GetRetry() != nil:
			r := m.GetRetry()
			wait := time.Duration(r.GetAfterMs()) * time.Millisecond
			if wait < 0 || wait > maxRetryWait {
				send(flow{err: status.Error(codes.InvalidArgument, "a wait of up to a day")})
				return
			}
			reason := r.GetReason()
			if len(reason) > 1000 {
				reason = reason[:1000]
			}
			if err := s.store.Retry(ctx, s.pluginID, r.GetId(), wait, reason); err != nil {
				send(flow{err: status.Error(codes.Unavailable, "retry not stored")})
				return
			}
		default:
			if c := m.GetCredit(); c > 0 {
				if !send(flow{credit: int(c)}) {
					return
				}
			}
		}
	}
}

// clampCredit keeps the credit between 0 and limit.
func clampCredit(c, limit int) int {
	return min(max(c, 0), limit)
}
