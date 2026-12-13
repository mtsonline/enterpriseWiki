package sdkhost

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// TestRecoverCalls: a panic in a call of the plugin is an error of that
// call (gRPC does not recover handlers), and the plugin learns nothing of
// it; other errors pass unchanged.
func TestRecoverCalls(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	info := &grpc.UnaryServerInfo{FullMethod: "/test/Call"}
	_, err := recoverUnary(log)(context.Background(), nil, info, func(context.Context, any) (any, error) { panic("secret detail") })
	if status.Code(err) != codes.Internal || status.Convert(err).Message() != "internal error" {
		t.Fatalf("a panic in a call: %v", err)
	}
	want := status.Error(codes.NotFound, "no")
	resp, err := recoverUnary(log)(context.Background(), nil, info, func(context.Context, any) (any, error) { return "ok", want })
	if resp != "ok" || !errors.Is(err, want) {
		t.Fatalf("a call: %v %v", resp, err)
	}
	serr := recoverStream(log)(nil, nil, &grpc.StreamServerInfo{FullMethod: "/test/Stream"}, func(any, grpc.ServerStream) error { panic("boom") })
	if status.Code(serr) != codes.Internal {
		t.Fatalf("a panic in a stream: %v", serr)
	}
}
