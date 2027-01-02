//go:build linux

package sdkhost

import (
	"context"
	"slices"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// GrantMediaRead lets a plugin read files of the media library for the
// person of a call, as that person may download them (confirmed at the
// installation).
const GrantMediaRead = "media.read"

// mediaService is the Media service of one run of the plugin (capability
// media@1, contract host_content.proto): reading files of the media
// library for the person of the call token, with the grant media.read.
// Without a person nothing is found. Uploading and saving versions answer
// "unimplemented" until the wiki offers them.
type mediaService struct {
	pluginv1.UnimplementedMediaServer
	p *Plugin
}

// query checks the grant and finds whom the call acts for.
func (s *mediaService) query(ctx context.Context) (ContentQuery, MediaBackend, error) {
	b := s.p.spec.Media
	if b == nil {
		return ContentQuery{}, nil, errNoBackend
	}
	if !slices.Contains(s.p.spec.Granted, GrantMediaRead) {
		return ContentQuery{}, nil, status.Errorf(codes.PermissionDenied, "the administrator did not confirm the grant %s for this plugin", GrantMediaRead)
	}
	c, err := s.p.CallerOf(ctx)
	if err != nil {
		return ContentQuery{}, nil, status.Error(codes.Unauthenticated, err.Error())
	}
	if c == nil {
		return ContentQuery{}, nil, status.Error(codes.NotFound, "not found")
	}
	return ContentQuery{PluginID: s.p.spec.ID, Caller: c}, b, nil
}

func (s *mediaService) GetMedium(ctx context.Context, req *pluginv1.GetMediumRequest) (*pluginv1.Medium, error) {
	q, b, err := s.query(ctx)
	if err != nil {
		return nil, err
	}
	id, err := objectID(req.GetRef(), "medium", false)
	if err != nil {
		return nil, err
	}
	return b.GetMedium(ctx, q, id)
}

// ReadMedium streams the current version in chunks, a picture scaled
// down with max_width; asking for another version is not offered yet.
func (s *mediaService) ReadMedium(req *pluginv1.ReadMediumRequest, stream grpc.ServerStreamingServer[pluginv1.Chunk]) error {
	ctx := stream.Context()
	q, b, err := s.query(ctx)
	if err != nil {
		return err
	}
	id, err := objectID(req.GetRef(), "medium", false)
	if err != nil {
		return err
	}
	if req.GetVersion() != 0 {
		return status.Error(codes.Unimplemented, "reading an older version is not offered yet")
	}
	w := int(req.GetMaxWidth())
	if w != 0 && (w < 16 || w > 4096) {
		return status.Error(codes.InvalidArgument, "max_width is 16 to 4096")
	}
	data, err := b.ReadMedium(ctx, q, id, w)
	if err != nil {
		return err
	}
	for len(data) > 0 {
		n := min(len(data), chunkSize)
		if err := stream.Send(&pluginv1.Chunk{Data: data[:n]}); err != nil {
			return err
		}
		data = data[n:]
	}
	return nil
}
