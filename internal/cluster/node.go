package cluster

import (
	"context"
	"crypto/mldsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/safe"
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
	// Curves are the key exchanges of the settings (nil: the default)
	Curves func() []tls.CurveID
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
	ident := &Identity{ID: id, Cert: cert, Key: key, CAs: cas, Curves: r.Curves,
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
	safe.Go(r.Log, "cluster: signs of life", func() {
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
				r.Renew(ctx)
			}
		}
	})
	return r.Network.Run(ctx, r.Listen)
}

// Renew asks for a new certificate once the current one is RenewAfter old
// or a new authority signs; new connections use it, running ones keep
// theirs. It reports whether the certificate was renewed.
func (r *NodeRun) Renew(ctx context.Context) bool {
	r.Network.mu.Lock()
	ident := r.Network.Identity
	r.Network.mu.Unlock()
	// a new authority (action "renew the authority"): a new certificate at
	// once, signed by it, with a new key when its method changed
	// (whether it signed this certificate, not the times: a certificate
	// starts a little before it is issued, so comparing the times renewed
	// it on every sign of life)
	ca, err := r.Service.CurrentCert(ctx)
	if err != nil || ca == nil {
		return false
	}
	caKey, ok := ca.PublicKey.(*mldsa.PublicKey)
	if !ok {
		return false
	}
	newAuthority := ident.Cert.CheckSignatureFrom(ca) != nil
	if time.Since(ident.Cert.NotBefore) < RenewAfter && !newAuthority {
		return false
	}
	key := ident.Key
	if sig := SignatureOf(caKey.Parameters()); sig != "" && SignatureOf(key.PublicKey().Parameters()) != sig {
		if key, err = NewKeyFor(sig); err != nil {
			return false
		}
	}
	pub, err := x509.MarshalPKIXPublicKey(key.Public())
	if err != nil {
		return false
	}
	der, err := r.Service.Renew(ctx, ident.ID, pub)
	if err != nil {
		r.Log.Warn("cluster: renewing the certificate", "err", err)
		return false
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return false
	}
	if err := SaveIdentity(r.Dir, key, der); err != nil {
		r.Log.Error("cluster: saving the renewed certificate", "err", err)
		return false
	}
	cas, err := r.Service.Authorities(ctx)
	if err != nil {
		return false
	}
	r.Network.mu.Lock()
	r.Network.Identity = &Identity{ID: ident.ID, Cert: cert, Key: key, CAs: cas, Trust: ident.Trust, Curves: ident.Curves}
	r.Network.mu.Unlock()
	r.Log.Info("cluster: certificate renewed", "until", cert.NotAfter)
	return true
}
