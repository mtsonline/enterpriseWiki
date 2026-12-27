package server

import (
	"crypto/x509"
	"net/http"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/cluster"
	"github.com/mtsonline/enterprisewiki/internal/config"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// routesCluster serves the administration of the cluster network
// (plan-cluster-relay-technik.md, section 3): the nodes, tokens to join,
// joining and revoking. The network belongs to the instance, so only
// instance administrators manage it; tokens and revoking need a recent
// sign-in, and joining is done by the command line of the joining node
// (it writes the node's key into its own cluster.dir).
func (s *Server) routesCluster() {
	in := s.app.Instance
	inst := func(fn func(w http.ResponseWriter, r *http.Request) (any, error)) func(w http.ResponseWriter, r *http.Request) (any, error) {
		return func(w http.ResponseWriter, r *http.Request) (any, error) {
			if err := requireInstance(r); err != nil {
				return nil, err
			}
			if in == nil {
				return nil, apperr.NotFound("instance")
			}
			return fn(w, r)
		}
	}
	// action: core.cluster.nodes
	s.handle("GET /api/v1/instance/cluster", inst(func(w http.ResponseWriter, r *http.Request) (any, error) {
		c := s.app.Config.Get()
		nodes, err := in.Cluster().Nodes(r.Context())
		if err != nil {
			return nil, err
		}
		if nodes == nil {
			nodes = []cluster.NodeInfo{}
		}
		sec := in.Config.Get().ClusterSecurity
		current, since, err := in.Cluster().Current(r.Context())
		if err != nil {
			return nil, err
		}
		return map[string]any{"mode": c.Mode, "network": c.Mode == "cluster" && c.Cluster.Listen != "", "nodes": nodes,
			"security": map[string]any{"key_exchange": securityKex(sec), "signature": securitySig(sec),
				"key_exchanges": config.ClusterKeyExchanges, "signatures": config.ClusterSignatures},
			"authority": map[string]any{"signature": current, "since": nullTime(since)}}, nil
	}))
	// action: core.cluster.security
	s.handle("PUT /api/v1/instance/cluster/security", inst(func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireRecentSignIn(r); err != nil {
			return nil, err
		}
		var body config.ClusterSecurity
		if err := h.Decode(r, &body); err != nil {
			return nil, err
		}
		if len(body.KeyExchange) == 0 {
			return nil, apperr.BadRequest("choose at least one key exchange")
		}
		var before config.ClusterSecurity
		if err := in.Config.Update(func(c *config.Config) error {
			before = c.ClusterSecurity
			c.ClusterSecurity = body
			return nil
		}); err != nil {
			return nil, apperr.BadRequest("%v", err)
		}
		if err := audit.Log(r.Context(), s.app.DB, "cluster.security", "cluster", 0, before, body); err != nil {
			return nil, err
		}
		return body, nil
	}))
	// action: core.cluster.authority
	s.handle("POST /api/v1/instance/cluster/authority", inst(func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireRecentSignIn(r); err != nil {
			return nil, err
		}
		sig, err := in.Cluster().RenewAuthority(r.Context())
		if err != nil {
			return nil, err
		}
		if err := audit.Log(r.Context(), s.app.DB, "cluster.authority", "cluster", 0, nil, map[string]any{"signature": sig}); err != nil {
			return nil, err
		}
		return h.Created{V: map[string]any{"signature": sig}}, nil
	}))
	// action: core.cluster.token
	s.handle("POST /api/v1/instance/cluster/tokens", inst(func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireRecentSignIn(r); err != nil {
			return nil, err
		}
		p := identity.From(r.Context())
		token, until, err := in.Cluster().NewToken(r.Context(), p.ID())
		if err != nil {
			return nil, err
		}
		if err := audit.Log(r.Context(), s.app.DB, "cluster.token", "cluster", 0, nil, map[string]any{"expires_at": until}); err != nil {
			return nil, err
		}
		return h.Created{V: map[string]any{"token": token, "expires_at": until}}, nil
	}))
	// action: core.cluster.join
	s.handle("POST /api/v1/instance/cluster/join", inst(func(w http.ResponseWriter, r *http.Request) (any, error) {
		// only the command line of the node itself: the key is made and
		// kept on the node that joins, never sent anywhere
		if p := identity.From(r.Context()); p == nil || p.Via != "cli" {
			return nil, apperr.Forbidden("a node joins with ewiki cluster join on that node")
		}
		var body struct {
			Token string `json:"token"`
		}
		if err := h.Decode(r, &body); err != nil {
			return nil, err
		}
		c := s.app.Config.Get()
		if c.Mode != "cluster" || c.Cluster.Listen == "" {
			return nil, apperr.BadRequest("set mode: cluster and cluster.listen, cluster.advertise and cluster.dir in config.yaml first")
		}
		if _, _, err := cluster.LoadIdentity(c.Cluster.Dir); err == nil {
			return nil, apperr.Conflict("this node has joined already")
		}
		key, err := cluster.NewKey()
		if err != nil {
			return nil, err
		}
		pub, err := x509.MarshalPKIXPublicKey(key.Public())
		if err != nil {
			return nil, err
		}
		joined, err := in.Cluster().Join(r.Context(), body.Token, c.Cluster.Advertise, pub)
		if err != nil {
			return nil, err
		}
		if err := cluster.SaveIdentity(c.Cluster.Dir, key, joined.Cert); err != nil {
			return nil, err
		}
		if err := audit.Log(r.Context(), s.app.DB, "cluster.join", "cluster_node", joined.ID, nil, map[string]any{"addr": c.Cluster.Advertise}); err != nil {
			return nil, err
		}
		return h.Created{V: map[string]any{"id": joined.ID, "addr": c.Cluster.Advertise}}, nil
	}))
	// action: core.cluster.revoke
	s.handle("DELETE /api/v1/instance/cluster/nodes/{id}", inst(func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireRecentSignIn(r); err != nil {
			return nil, err
		}
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		if err := in.Cluster().Revoke(r.Context(), id); err != nil {
			return nil, err
		}
		if err := audit.Log(r.Context(), s.app.DB, "cluster.revoke", "cluster_node", id, nil, nil); err != nil {
			return nil, err
		}
		return h.NoContent{}, nil
	}))
}

// securityKex and securitySig are the methods in force (the defaults when
// the settings name none).
func securityKex(c config.ClusterSecurity) []string {
	if len(c.KeyExchange) == 0 {
		return []string{cluster.DefaultKeyExchange}
	}
	return c.KeyExchange
}

func securitySig(c config.ClusterSecurity) string {
	if c.Signature == "" {
		return cluster.DefaultSignature
	}
	return c.Signature
}

// nullTime is nil for the zero time (JSON null).
func nullTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}
