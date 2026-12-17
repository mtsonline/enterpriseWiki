package sdkhost

import (
	"context"
	"errors"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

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
