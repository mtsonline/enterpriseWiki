package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/mtsonline/enterprisewiki/internal/cluster"
)

// TestClusterAdministration: instance administrators make a token; a node
// joins with it on its own command line (its key stays in its cluster.dir,
// the token works once); the browser cannot let a node join; the nodes are
// listed and a revoked node is no longer trusted.
func TestClusterAdministration(t *testing.T) {
	ctx := context.Background()
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "ute", "password": "Ute-Passw0rd!x", "display_name": "Ute"}, nil, 201)
	ute := e.client()
	ute.login("ute", "Ute-Passw0rd!x")
	if code := ute.do("POST", "/api/v1/instance/cluster/tokens", nil, nil); code != 403 {
		t.Fatalf("a user makes a token: %d", code)
	}
	var tok struct {
		Token string `json:"token"`
	}
	admin.must("POST", "/api/v1/instance/cluster/tokens", nil, &tok, 201)
	if !strings.HasPrefix(tok.Token, "ewc_") {
		t.Fatalf("token: %q", tok.Token)
	}
	// the browser cannot let a node join: the key belongs on the node
	if code := admin.do("POST", "/api/v1/instance/cluster/join", map[string]string{"token": tok.Token}, nil); code != 403 {
		t.Fatalf("join from the browser: %d", code)
	}

	// the command line of the new node, with its own config.yaml
	raw, err := os.ReadFile(e.cfg)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "node")
	doc["mode"] = "cluster"
	doc["cluster"] = map[string]any{"listen": "127.0.0.1:0", "advertise": "node-a.example.com:7443", "dir": dir}
	out, err := yaml.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	nodeCfg := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(nodeCfg, out, 0o600); err != nil {
		t.Fatal(err)
	}
	code, res := runCLI(t, nodeCfg, "cluster", "join", tok.Token)
	if code != 0 {
		t.Fatalf("join: %d %s", code, res)
	}
	var joined struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal([]byte(res[strings.Index(res, "{"):]), &joined); err != nil || joined.ID == 0 {
		t.Fatalf("join answer: %q %v", res, err)
	}
	key, cert, err := cluster.LoadIdentity(dir)
	if err != nil || key == nil || cert == nil {
		t.Fatalf("the node's identity: %v", err)
	}
	if info, err := os.Stat(filepath.Join(dir, "node.key")); err != nil || info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("the key of the node is readable by others: %v %v", info.Mode(), err)
	}
	// the token works once; a node joins once
	if code, _ := runCLI(t, nodeCfg, "cluster", "join", tok.Token); code == 0 {
		t.Fatal("a node joined twice")
	}
	_ = os.RemoveAll(dir)
	if code, _ := runCLI(t, nodeCfg, "cluster", "join", tok.Token); code == 0 {
		t.Fatal("a token was used twice")
	}

	var list struct {
		Mode  string `json:"mode"`
		Nodes []struct {
			ID   int64  `json:"id"`
			Addr string `json:"addr"`
		} `json:"nodes"`
	}
	admin.must("GET", "/api/v1/instance/cluster", nil, &list, 200)
	if len(list.Nodes) != 1 || list.Nodes[0].ID != joined.ID || list.Nodes[0].Addr != "node-a.example.com:7443" {
		t.Fatalf("nodes: %+v", list)
	}
	fp := cluster.Fingerprint(cert)
	if !e.app.Instance.Cluster().Trusts(ctx, joined.ID, fp) {
		t.Fatal("the node is not trusted")
	}
	admin.must("DELETE", fmt.Sprintf("/api/v1/instance/cluster/nodes/%d", joined.ID), nil, nil, 204)
	if e.app.Instance.Cluster().Trusts(ctx, joined.ID, fp) {
		t.Fatal("a revoked node is still trusted")
	}
	admin.must("DELETE", fmt.Sprintf("/api/v1/instance/cluster/nodes/%d", joined.ID), nil, nil, 404)
	var events int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action IN ('cluster.token', 'cluster.join', 'cluster.revoke')`).Scan(&events); err != nil || events != 3 {
		t.Fatalf("audit: %d %v", events, err)
	}

	// a second node; its certificate is new, so it is not renewed
	admin.must("POST", "/api/v1/instance/cluster/tokens", nil, &tok, 201)
	dir2 := filepath.Join(t.TempDir(), "node2")
	doc["cluster"] = map[string]any{"listen": "127.0.0.1:0", "advertise": "node-b.example.com:7443", "dir": dir2}
	if out, err = yaml.Marshal(doc); err != nil {
		t.Fatal(err)
	}
	nodeCfg2 := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(nodeCfg2, out, 0o600); err != nil {
		t.Fatal(err)
	}
	if code, res := runCLI(t, nodeCfg2, "cluster", "join", tok.Token); code != 0 {
		t.Fatalf("join of the second node: %d %s", code, res)
	}
	run := &cluster.NodeRun{Service: e.app.Instance.Cluster(), Dir: dir2, Log: slog.New(slog.DiscardHandler)}
	if err := run.Prepare(ctx); err != nil {
		t.Fatal(err)
	}
	if run.Renew(ctx) {
		t.Fatal("a new certificate was renewed")
	}

	// the methods of the network: only post-quantum ones of the lists
	if code := admin.do("PUT", "/api/v1/instance/cluster/security", map[string]any{"key_exchange": []string{"X25519"}, "signature": "ML-DSA-65"}, nil); code != 400 {
		t.Fatalf("a classical key exchange was taken: %d", code)
	}
	if code := admin.do("PUT", "/api/v1/instance/cluster/security", map[string]any{"key_exchange": []string{"X25519MLKEM768"}, "signature": "Ed25519"}, nil); code != 400 {
		t.Fatalf("another signature method was taken: %d", code)
	}
	if code := admin.do("PUT", "/api/v1/instance/cluster/security", map[string]any{"key_exchange": []string{}, "signature": "ML-DSA-65"}, nil); code != 400 {
		t.Fatalf("no key exchange was taken: %d", code)
	}
	if code := ute.do("PUT", "/api/v1/instance/cluster/security", map[string]any{"key_exchange": []string{"MLKEM1024"}, "signature": "ML-DSA-44"}, nil); code != 403 {
		t.Fatalf("a user changes the methods: %d", code)
	}
	admin.must("PUT", "/api/v1/instance/cluster/security", map[string]any{"key_exchange": []string{"SecP384r1MLKEM1024", "X25519MLKEM768"}, "signature": "ML-DSA-87"}, nil, 200)
	var st struct {
		Security struct {
			KeyExchange []string `json:"key_exchange"`
			Signature   string   `json:"signature"`
		} `json:"security"`
		Authority struct {
			Signature string `json:"signature"`
		} `json:"authority"`
	}
	admin.must("GET", "/api/v1/instance/cluster", nil, &st, 200)
	if st.Security.Signature != "ML-DSA-87" || len(st.Security.KeyExchange) != 2 || st.Security.KeyExchange[0] != "SecP384r1MLKEM1024" || st.Authority.Signature != "ML-DSA-65" {
		t.Fatalf("methods: %+v", st)
	}
	// renewing the authority makes it ML-DSA-87; the old one stays trusted
	if code := ute.do("POST", "/api/v1/instance/cluster/authority", nil, nil); code != 403 {
		t.Fatalf("a user renews the authority: %d", code)
	}
	admin.must("POST", "/api/v1/instance/cluster/authority", nil, nil, 201)
	admin.must("GET", "/api/v1/instance/cluster", nil, &st, 200)
	if st.Authority.Signature != "ML-DSA-87" {
		t.Fatalf("after renewing: %+v", st.Authority)
	}
	cas, err := e.app.Instance.Cluster().Authorities(ctx)
	if err != nil || len(cas) != 2 {
		t.Fatalf("authorities trusted during the change: %d %v", len(cas), err)
	}
	// the node gets a certificate of the new authority with an ML-DSA-87
	// key at once, and once only (not at every sign of life)
	if !run.Renew(ctx) {
		t.Fatal("the certificate of the old authority was not renewed")
	}
	nodeKey, _, err := cluster.LoadIdentity(dir2)
	if err != nil || cluster.SignatureOf(nodeKey.PublicKey().Parameters()) != "ML-DSA-87" {
		t.Fatalf("renewed identity: %v", err)
	}
	if run.Renew(ctx) {
		t.Fatal("the certificate was renewed again at the next sign of life")
	}
}
