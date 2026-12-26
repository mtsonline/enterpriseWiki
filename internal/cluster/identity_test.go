package cluster

import (
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"testing"
	"time"
)

// node creates the identity of node id signed by a, trusting what trust says.
func node(t *testing.T, a *Authority, id int64, trust Trust) *Identity {
	t.Helper()
	key, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	cert, err := a.Issue(id, key.Public())
	if err != nil {
		t.Fatal(err)
	}
	return &Identity{ID: id, Cert: cert, Key: key, CAs: []*x509.Certificate{a.Cert}, Trust: trust}
}

// handshake connects client to server over a real TCP connection and
// returns the errors of both sides.
func handshake(t *testing.T, server, client *tls.Config) (serverErr, clientErr error) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	done := make(chan error, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			done <- err
			return
		}
		defer c.Close()
		s := tls.Server(c, server)
		_ = s.SetDeadline(time.Now().Add(10 * time.Second))
		err = s.Handshake()
		if err == nil {
			// a byte from the client proves the connection works both ways
			var b [1]byte
			_, err = io.ReadFull(s, b[:])
		}
		done <- err
	}()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	cl := tls.Client(c, client)
	_ = cl.SetDeadline(time.Now().Add(10 * time.Second))
	clientErr = cl.Handshake()
	if clientErr == nil {
		_, clientErr = cl.Write([]byte{1})
	}
	serverErr = <-done
	return serverErr, clientErr
}

// TestClusterIdentity: two nodes of the same authority that the list of
// nodes knows speak TLS 1.3 with X25519MLKEM768 and ML-DSA-65; a node of
// another authority, a revoked node, a peer without the hybrid key
// exchange and a certificate of a node under another number get no
// connection.
func TestClusterIdentity(t *testing.T) {
	a, err := NewAuthority("test")
	if err != nil {
		t.Fatal(err)
	}
	revoked := map[int64]bool{}
	known := map[int64]string{}
	trust := func(id int64, fp string) bool { return !revoked[id] && known[id] == fp }
	n1, n2 := node(t, a, 1, trust), node(t, a, 2, trust)
	known[1], known[2] = Fingerprint(n1.Cert), Fingerprint(n2.Cert)

	if se, ce := handshake(t, n1.TLS(), n2.TLS()); se != nil || ce != nil {
		t.Fatalf("two nodes of the cluster: server %v, client %v", se, ce)
	}

	// a node of another cluster
	other, err := NewAuthority("other")
	if err != nil {
		t.Fatal(err)
	}
	stranger := node(t, other, 3, trust)
	known[3] = Fingerprint(stranger.Cert)
	if se, _ := handshake(t, n1.TLS(), stranger.TLS()); se == nil {
		t.Fatal("a node of another authority was taken")
	}

	// revoked
	revoked[2] = true
	if se, _ := handshake(t, n1.TLS(), n2.TLS()); se == nil {
		t.Fatal("a revoked node was taken")
	}
	revoked[2] = false

	// a second certificate for number 2 that the list does not know
	twin := node(t, a, 2, trust)
	if se, _ := handshake(t, n1.TLS(), twin.TLS()); se == nil {
		t.Fatal("an unknown certificate under a known number was taken")
	}

	// without the hybrid key exchange
	plain := n2.TLS()
	plain.CurvePreferences = []tls.CurveID{tls.X25519}
	if se, ce := handshake(t, n1.TLS(), plain); se == nil && ce == nil {
		t.Fatal("a connection without X25519MLKEM768 came about")
	}

	// the keys are ML-DSA-65 and can be stored and read again
	der, err := MarshalKey(a.Key())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LoadAuthority(a.Cert.Raw, der); err != nil {
		t.Fatalf("authority stored and read: %v", err)
	}
	if _, err := LoadAuthority(other.Cert.Raw, der); err == nil {
		t.Fatal("a key was taken for another authority")
	}
	if a.Cert.PublicKeyAlgorithm == x509.UnknownPublicKeyAlgorithm || nodeID(n1.Cert) != 1 || nodeID(a.Cert) != 0 {
		t.Fatalf("certificates: %v %d %d", a.Cert.PublicKeyAlgorithm, nodeID(n1.Cert), nodeID(a.Cert))
	}
	if _, err := a.Issue(4, nil); err == nil {
		t.Fatal("a certificate without an ML-DSA-65 key was issued")
	}
}
