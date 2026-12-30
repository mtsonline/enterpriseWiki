//go:build linux

package sdkhost

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Grants of the plugin's own file area (confirmed at the installation).
const (
	GrantFilesRead  = "files.read"
	GrantFilesWrite = "files.write"
)

// Limits of paths in the file area: bytes and parts.
const (
	maxFilePath  = 512
	maxPathParts = 32
	maxFileList  = 1000
)

// FilesBackend keeps the own file area of a plugin (capability files@1):
// one per plugin for the whole instance, like its database, also usable
// without a person (jobs). Every file passes the checks of an upload
// before it is stored; the backend enforces the limits of the area.
type FilesBackend interface {
	// Put stores the content of r under path, replacing a file there.
	// size is what the plugin announced; anything else is refused.
	Put(ctx context.Context, pluginID, path, contentType string, size int64, r io.Reader) (*pluginv1.FileInfo, error)
	// Open returns the file at path and its content.
	Open(ctx context.Context, pluginID, path string) (*pluginv1.FileInfo, io.ReadSeekCloser, error)
	Stat(ctx context.Context, pluginID, path string) (*pluginv1.FileInfo, error)
	Delete(ctx context.Context, pluginID, path string) error
	// List returns at most limit files whose path starts with prefix and
	// comes after after, ordered by path.
	List(ctx context.Context, pluginID, prefix, after string, limit int) ([]*pluginv1.FileInfo, error)
	// Link returns a short-lived address for the browser of the person of
	// caller, valid only for that person and that content.
	Link(ctx context.Context, pluginID, path string, download bool, caller *Caller) (string, time.Time, error)
	// Publish lists the file at path in the media library of site (a
	// copy in the files of the site); Unpublish takes it away and says
	// whether it was published there.
	Publish(ctx context.Context, pluginID, path, site string) error
	Unpublish(ctx context.Context, pluginID, path, site string) (bool, error)
}

// ErrFileNotFound is what a backend answers for a path without a file.
var ErrFileNotFound = errors.New("file not found")

// CheckFilePath checks a path of the file area: valid UTF-8, at most 512
// bytes and 32 parts, relative, no empty part, no "." or "..", no
// backslash and no control character. The database checks it again.
func CheckFilePath(p string) error {
	switch {
	case p == "" || len(p) > maxFilePath:
		return errors.New("the path must have 1 to 512 bytes")
	case !utf8.ValidString(p):
		return errors.New("the path is no valid UTF-8")
	case strings.HasPrefix(p, "/") || strings.ContainsRune(p, '\\'):
		return errors.New("the path must be relative and use /")
	case strings.IndexFunc(p, unicode.IsControl) >= 0:
		return errors.New("the path contains a control character")
	}
	parts := strings.Split(p, "/")
	if len(parts) > maxPathParts {
		return errors.New("the path has more than 32 parts")
	}
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return errors.New("the path contains an empty part, . or ..")
		}
	}
	return nil
}

// checkPrefix checks the prefix of a listing: empty, or a path that may
// end with "/".
func checkPrefix(p string) error {
	if p == "" {
		return nil
	}
	return CheckFilePath(strings.TrimSuffix(p, "/"))
}

// filesService is the Files service of one run of the plugin (capability
// files@1, contract host_data.proto).
type filesService struct {
	pluginv1.UnimplementedFilesServer
	p *Plugin
}

// backend checks the grant and returns the backend.
func (s *filesService) backend(grant string) (FilesBackend, error) {
	b := s.p.spec.Files
	if b == nil {
		return nil, errNoBackend
	}
	if !slices.Contains(s.p.spec.Granted, grant) {
		return nil, status.Errorf(codes.PermissionDenied, "the administrator did not confirm the grant %s for this plugin", grant)
	}
	return b, nil
}

// fileError turns an error of the backend into the answer of the call.
func fileError(err error) error {
	if errors.Is(err, ErrFileNotFound) {
		return status.Error(codes.NotFound, "file not found")
	}
	return err
}

func badPath(err error) error { return status.Error(codes.InvalidArgument, err.Error()) }

// PutFile receives the head, then the chunks, and stores the file.
func (s *filesService) PutFile(stream grpc.ClientStreamingServer[pluginv1.PutFilePart, pluginv1.FileInfo]) error {
	b, err := s.backend(GrantFilesWrite)
	if err != nil {
		return err
	}
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	head := first.GetHead()
	if head == nil {
		return status.Error(codes.InvalidArgument, "the first part must be the head")
	}
	if err := CheckFilePath(head.GetPath()); err != nil {
		return badPath(err)
	}
	if head.GetSize() <= 0 {
		return status.Error(codes.InvalidArgument, "the head must give the size of the file")
	}
	// head.scan cannot switch the checks off: every file is checked as an
	// upload (plan-sdk-files-technik, approved 27.12.2026)
	info, err := b.Put(stream.Context(), s.p.spec.ID, head.GetPath(), head.GetContentType(), head.GetSize(), &chunkReader{recv: stream.Recv})
	if err != nil {
		return fileError(err)
	}
	return stream.SendAndClose(info)
}

// chunkReader reads the chunks of a stream after its head.
type chunkReader struct {
	recv func() (*pluginv1.PutFilePart, error)
	buf  []byte
}

func (c *chunkReader) Read(p []byte) (int, error) {
	for len(c.buf) == 0 {
		part, err := c.recv()
		if err != nil {
			return 0, err // io.EOF at the end of the stream
		}
		if part.GetHead() != nil {
			return 0, status.Error(codes.InvalidArgument, "only the first part may be a head")
		}
		c.buf = part.GetChunk().GetData()
	}
	n := copy(p, c.buf)
	c.buf = c.buf[n:]
	return n, nil
}

// GetFile sends the information, then the content (or the asked range).
func (s *filesService) GetFile(req *pluginv1.GetFileRequest, stream grpc.ServerStreamingServer[pluginv1.GetFilePart]) error {
	b, err := s.backend(GrantFilesRead)
	if err != nil {
		return err
	}
	if err := CheckFilePath(req.GetPath()); err != nil {
		return badPath(err)
	}
	off, length := req.GetOffset(), req.GetLength()
	if off < 0 || length < 0 {
		return status.Error(codes.InvalidArgument, "offset and length must not be negative")
	}
	info, content, err := b.Open(stream.Context(), s.p.spec.ID, req.GetPath())
	if err != nil {
		return fileError(err)
	}
	defer content.Close()
	if off > info.GetSize() {
		return status.Error(codes.OutOfRange, "the offset lies behind the end of the file")
	}
	if length == 0 || off+length > info.GetSize() {
		length = info.GetSize() - off
	}
	if err := stream.Send(&pluginv1.GetFilePart{Part: &pluginv1.GetFilePart_Info{Info: info}}); err != nil {
		return err
	}
	if _, err := content.Seek(off, io.SeekStart); err != nil {
		return err
	}
	buf := make([]byte, chunkSize)
	for length > 0 {
		n, err := io.ReadFull(content, buf[:min(int64(len(buf)), length)])
		if n > 0 {
			if err := stream.Send(&pluginv1.GetFilePart{Part: &pluginv1.GetFilePart_Chunk{Chunk: &pluginv1.Chunk{Data: buf[:n]}}}); err != nil {
				return err
			}
			length -= int64(n)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *filesService) StatFile(ctx context.Context, req *pluginv1.StatFileRequest) (*pluginv1.FileInfo, error) {
	b, err := s.backend(GrantFilesRead)
	if err != nil {
		return nil, err
	}
	if err := CheckFilePath(req.GetPath()); err != nil {
		return nil, badPath(err)
	}
	info, err := b.Stat(ctx, s.p.spec.ID, req.GetPath())
	return info, fileError(err)
}

func (s *filesService) DeleteFile(ctx context.Context, req *pluginv1.DeleteFileRequest) (*pluginv1.DeleteFileResponse, error) {
	b, err := s.backend(GrantFilesWrite)
	if err != nil {
		return nil, err
	}
	if err := CheckFilePath(req.GetPath()); err != nil {
		return nil, badPath(err)
	}
	if err := b.Delete(ctx, s.p.spec.ID, req.GetPath()); err != nil {
		return nil, fileError(err)
	}
	return &pluginv1.DeleteFileResponse{}, nil
}

// ListFiles lists by path; the cursor is the last path of the page before.
func (s *filesService) ListFiles(ctx context.Context, req *pluginv1.ListFilesRequest) (*pluginv1.ListFilesResponse, error) {
	b, err := s.backend(GrantFilesRead)
	if err != nil {
		return nil, err
	}
	if err := checkPrefix(req.GetPrefix()); err != nil {
		return nil, badPath(err)
	}
	size := int(req.GetPage().GetSize())
	if size <= 0 || size > maxFileList {
		size = maxFileList
	}
	after := ""
	if c := req.GetPage().GetCursor(); c != "" {
		raw, err := base64.RawURLEncoding.DecodeString(c)
		if err != nil || CheckFilePath(string(raw)) != nil {
			return nil, status.Error(codes.InvalidArgument, "invalid cursor")
		}
		after = string(raw)
	}
	files, err := b.List(ctx, s.p.spec.ID, req.GetPrefix(), after, size+1)
	if err != nil {
		return nil, err
	}
	page := &pluginv1.PageResponse{}
	if len(files) > size {
		files = files[:size]
		page.NextCursor = base64.RawURLEncoding.EncodeToString([]byte(files[size-1].GetPath()))
	}
	return &pluginv1.ListFilesResponse{Files: files, Page: page}, nil
}

// FileLink gives an address for the browser of the person of the call;
// without a person there is none.
func (s *filesService) FileLink(ctx context.Context, req *pluginv1.FileLinkRequest) (*pluginv1.FileLinkResponse, error) {
	b, err := s.backend(GrantFilesRead)
	if err != nil {
		return nil, err
	}
	if err := CheckFilePath(req.GetPath()); err != nil {
		return nil, badPath(err)
	}
	c, err := s.p.CallerOf(ctx)
	if err != nil {
		return nil, status.Error(codes.Unauthenticated, err.Error())
	}
	if c == nil || c.Principal.GetKind() != pluginv1.Principal_KIND_PERSON {
		return nil, status.Error(codes.FailedPrecondition, "a link to a file needs the call token of a person")
	}
	url, exp, err := b.Link(ctx, s.p.spec.ID, req.GetPath(), req.GetDownload(), c)
	if err != nil {
		return nil, fileError(err)
	}
	return &pluginv1.FileLinkResponse{Url: url, ExpiresAt: timestamppb.New(exp)}, nil
}

// PublishFile lists a file of the area in the media library of a site
// (grant files.write; the manifest names media_source).
func (s *filesService) PublishFile(ctx context.Context, req *pluginv1.PublishFileRequest) (*pluginv1.PublishFileResponse, error) {
	b, err := s.backend(GrantFilesWrite)
	if err != nil {
		return nil, err
	}
	if err := CheckFilePath(req.GetPath()); err != nil {
		return nil, badPath(err)
	}
	if req.GetSite() == "" {
		return nil, status.Error(codes.InvalidArgument, "name the site")
	}
	if err := b.Publish(ctx, s.p.spec.ID, req.GetPath(), req.GetSite()); err != nil {
		return nil, fileError(err)
	}
	return &pluginv1.PublishFileResponse{}, nil
}

// UnpublishFile takes a published file out of the media library of a site.
func (s *filesService) UnpublishFile(ctx context.Context, req *pluginv1.UnpublishFileRequest) (*pluginv1.UnpublishFileResponse, error) {
	b, err := s.backend(GrantFilesWrite)
	if err != nil {
		return nil, err
	}
	if err := CheckFilePath(req.GetPath()); err != nil {
		return nil, badPath(err)
	}
	if req.GetSite() == "" {
		return nil, status.Error(codes.InvalidArgument, "name the site")
	}
	done, err := b.Unpublish(ctx, s.p.spec.ID, req.GetPath(), req.GetSite())
	if err != nil {
		return nil, fileError(err)
	}
	return &pluginv1.UnpublishFileResponse{Unpublished: done}, nil
}
