package cluster

import (
	"context"
	"crypto/mldsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"
)

// The files of a node in its directory (cluster.dir): its key never leaves
// the node; its certificate and the authorities come from joining.
const (
	keyFile  = "node.key"
	certFile = "node.crt"
)

// SaveIdentity writes the key and the certificate of a node to dir (key
// readable for the owner only).
func SaveIdentity(dir string, key *mldsa.PrivateKey, cert []byte) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	der, err := MarshalKey(key)
	if err != nil {
		return err
	}
	if err := writeFile(filepath.Join(dir, keyFile), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		return err
	}
	return writeFile(filepath.Join(dir, certFile), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert}), 0o644)
}

// writeFile replaces a file atomically (a crash never leaves half a key).
func writeFile(path string, data []byte, mode os.FileMode) error {
	tmp := path + ".new"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// LoadIdentity reads the key and the certificate of the node from dir.
func LoadIdentity(dir string) (*mldsa.PrivateKey, *x509.Certificate, error) {
	read := func(name, typ string) ([]byte, error) {
		b, err := os.ReadFile(filepath.Join(dir, name)) // #nosec G304 -- the node's own directory from config.yaml
		if err != nil {
			return nil, err
		}
		blk, _ := pem.Decode(b)
		if blk == nil || blk.Type != typ {
			return nil, fmt.Errorf("cluster: %s is no %s", name, typ)
		}
		return blk.Bytes, nil
	}
	kd, err := read(keyFile, "PRIVATE KEY")
	if err != nil {
		return nil, nil, err
	}
	key, err := ParseKey(kd)
	if err != nil {
		return nil, nil, err
	}
	cd, err := read(certFile, "CERTIFICATE")
	if err != nil {
		return nil, nil, err
	}
	cert, err := x509.ParseCertificate(cd)
	if err != nil {
		return nil, nil, err
	}
	if !key.PublicKey().Equal(cert.PublicKey) {
		return nil, nil, errors.New("cluster: the certificate does not belong to the key of the node")
	}
	return key, cert, nil
}

// Node runs the cluster side of one wiki process: its signs of life, the
// renewal of its certificate and the network to the other nodes.
type NodeRun struct {
	Service   *Service
	Dir       string // cluster.dir
	Listen    string // cluster.listen
	Advertise string // cluster.advertise: the address the other nodes use
	Log       *slog.Logger
	// Network is set up by Start; live editing registers its channels on it.
	Network *Network
}

// Prepare reads the identity of the node and sets up its network, so that
// handlers can be registered before Start.
func (r *NodeRun) Prepare(ctx context.Context) error {
	key, cert, err := LoadIdentity(r.Dir)
	if err != nil {
		return fmt.Errorf("cluster: the node has not joined (ewiki cluster join): %w", err)
	}
	id := nodeID(cert)
	if id == 0 {
		return errors.New("cluster: the certificate names no node")
	}
	cas, err := r.Service.Authorities(ctx)
	if err != nil {
		return err
	}
	ident := &Identity{ID: id, Cert: cert, Key: key, CAs: cas,
		Trust: func(peer int64, fp string) bool { return r.Service.Trusts(context.Background(), peer, fp) }}
	r.Network = &Network{ID: id, Identity: ident, Log: r.Log,
		Nodes: func(ctx context.Context) ([]Node, error) { return r.Service.Alive(ctx, id) }}
	return nil
}

// Start gives signs of life, renews the certificate when it gets old and
// keeps the network until ctx ends.
func (r *NodeRun) Start(ctx context.Context) error {
	if r.Network == nil {
		if err := r.Prepare(ctx); err != nil {
			return err
		}
	}
	id := r.Network.ID
	if err := r.Service.Beat(ctx, id, r.Advertise); err != nil {
		return err
	}
	go func() {
		t := time.NewTicker(Beat)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := r.Service.Beat(ctx, id, r.Advertise); err != nil && ctx.Err() == nil {
					r.Log.Warn("cluster: sign of life", "err", err)
				}
				r.renew(ctx)
			}
		}
	}()
	return r.Network.Run(ctx, r.Listen)
}

// renew asks for a new certificate once the current one is RenewAfter old;
// new connections use it, running ones keep theirs.
func (r *NodeRun) renew(ctx context.Context) {
	ident := r.Network.Identity
	if time.Since(ident.Cert.NotBefore) < RenewAfter {
		return
	}
	pub, err := x509.MarshalPKIXPublicKey(ident.Key.Public())
	if err != nil {
		return
	}
	der, err := r.Service.Renew(ctx, ident.ID, pub)
	if err != nil {
		r.Log.Warn("cluster: renewing the certificate", "err", err)
		return
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return
	}
	if err := SaveIdentity(r.Dir, ident.Key, der); err != nil {
		r.Log.Error("cluster: saving the renewed certificate", "err", err)
		return
	}
	cas, err := r.Service.Authorities(ctx)
	if err != nil {
		return
	}
	r.Network.mu.Lock()
	r.Network.Identity = &Identity{ID: ident.ID, Cert: cert, Key: ident.Key, CAs: cas, Trust: ident.Trust}
	r.Network.mu.Unlock()
	r.Log.Info("cluster: certificate renewed", "until", cert.NotAfter)
}
