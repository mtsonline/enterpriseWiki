package sdkhost

import (
	"context"
	"errors"
	"slices"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// connectionsService answers the plugin's Connections service: the state
// of its connections, the address to connect and disconnecting. The
// credentials never go to the plugin (the proxy adds them, netproxy.go).
type connectionsService struct {
	pluginv1.UnimplementedConnectionsServer
	p *Plugin
}

// errNoConnections: this host keeps no connections of plugins.
var errNoConnections = status.Error(codes.Unimplemented, "the wiki keeps no connections of plugins here")

func (s *connectionsService) query(ctx context.Context) (ConnectionQuery, ConnectionsBackend, error) {
	b := s.p.spec.Connections
	if b == nil {
		return ConnectionQuery{}, nil, errNoConnections
	}
	c, err := s.p.CallerOf(ctx)
	if err != nil {
		return ConnectionQuery{}, nil, status.Error(codes.Unauthenticated, err.Error())
	}
	return ConnectionQuery{PluginID: s.p.spec.ID, Caller: c}, b, nil
}

// GetConnection: the state of a connection, never its credentials.
func (s *connectionsService) GetConnection(ctx context.Context, req *pluginv1.GetConnectionRequest) (*pluginv1.Connection, error) {
	q, b, err := s.query(ctx)
	if err != nil {
		return nil, err
	}
	return b.GetConnection(ctx, q, req.GetName(), req.GetInstance())
}

// StartConnect: the address of the wiki's page to connect (for the person
// of the call).
func (s *connectionsService) StartConnect(ctx context.Context, req *pluginv1.StartConnectRequest) (*pluginv1.StartConnectResponse, error) {
	q, b, err := s.query(ctx)
	if err != nil {
		return nil, err
	}
	u, err := b.StartConnect(ctx, q, req.GetName(), req.GetReturnPath(), req.GetScopes())
	if err != nil {
		return nil, err
	}
	return &pluginv1.StartConnectResponse{Url: u}, nil
}

// Disconnect: revokes the connection at the service where it can and
// forgets it.
func (s *connectionsService) Disconnect(ctx context.Context, req *pluginv1.DisconnectRequest) (*pluginv1.DisconnectResponse, error) {
	q, b, err := s.query(ctx)
	if err != nil {
		return nil, err
	}
	if err := b.Disconnect(ctx, q, req.GetName(), req.GetInstance()); err != nil {
		return nil, err
	}
	return &pluginv1.DisconnectResponse{}, nil
}

// chatTokenTTL is the longest life of the call token of a person found by
// a chat account.
const chatTokenTTL = time.Minute

// ResolveAccount: the person of a chat account, with a call token of that
// person for at most a minute (only reading); NOT_FOUND whatever the
// reason, so that the plugin learns nothing about accounts it may not use.
func (s *connectionsService) ResolveAccount(ctx context.Context, req *pluginv1.ResolveAccountRequest) (*pluginv1.ResolveAccountResponse, error) {
	q, b, err := s.query(ctx)
	if err != nil {
		return nil, err
	}
	if q.Caller == nil || q.Caller.Principal.GetKind() != pluginv1.Principal_KIND_SYSTEM {
		return nil, status.Error(codes.PermissionDenied, "a chat account is resolved only in a call of an inbound endpoint")
	}
	person, call, err := b.ResolveAccount(ctx, q, req.GetName(), req.GetAccount())
	if errors.Is(err, ErrNotConnected) {
		return nil, status.Error(codes.NotFound, "no person for this account")
	}
	if err != nil {
		return nil, err
	}
	ttl := min(chatTokenTTL, s.p.spec.Limits.CallTokenTTL)
	expires := time.Now().Add(ttl)
	// not withdrawn after the call: it ends on its own within a minute
	tok, _, err := s.p.newCallTokenUntil(*call, expires)
	if err != nil {
		return nil, err
	}
	return &pluginv1.ResolveAccountResponse{Person: person, Context: &pluginv1.CallContext{RequestId: call.RequestID, Principal: call.Principal,
		CallToken: tok, Site: call.Site, Language: call.Language, Deadline: timestamppb.New(expires)}}, nil
}

// GrantChatRequest lets a plugin ask for changes in chat that the person
// confirms in the wiki (manifest chat_actions).
const GrantChatRequest = "chat.request"

// RequestConfirmation: a change the person of the call token asks for in
// chat, kept by the wiki until the person confirms or refuses it there
// (grant chat.request; only with the call token of a person).
func (s *connectionsService) RequestConfirmation(ctx context.Context, req *pluginv1.RequestConfirmationRequest) (*pluginv1.RequestConfirmationResponse, error) {
	q, b, err := s.query(ctx)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(s.p.spec.Granted, GrantChatRequest) {
		return nil, status.Errorf(codes.PermissionDenied, "the administrator did not confirm the grant %s for this plugin", GrantChatRequest)
	}
	if q.Caller == nil || q.Caller.Principal.GetKind() != pluginv1.Principal_KIND_PERSON {
		return nil, status.Error(codes.FailedPrecondition, "a change is asked for with the call token of a person")
	}
	return b.RequestConfirmation(ctx, q, req)
}

// credential finds the credential the proxy adds to a request: tok is the
// call token the plugin sent along (empty for a connection of the
// instance), checked like the one of a call to the host.
func (p *Plugin) credential(ctx context.Context, tok, name string, instance bool, host, port string) (*Credential, error) {
	b := p.spec.Connections
	if b == nil {
		return nil, ErrNotConnected
	}
	q := ConnectionQuery{PluginID: p.spec.ID}
	if tok != "" {
		c, err := p.callerOfToken(tok)
		if err != nil {
			return nil, errors.Join(ErrNotAllowedHere, err)
		}
		q.Caller = c
	}
	return b.Credential(ctx, q, name, instance, host, port)
}
