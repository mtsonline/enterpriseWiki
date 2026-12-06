package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/keys"
	"github.com/mtsonline/enterprisewiki/internal/keys/ots"
	"github.com/mtsonline/enterprisewiki/internal/signature"
)

// regtest is a Bitcoin node in regtest mode, driven by the test (mining).
type regtest struct {
	t              *testing.T
	url, user, pwd string
}

func (n regtest) call(method string, out any, params ...any) {
	n.t.Helper()
	if params == nil {
		params = []any{}
	}
	body, _ := json.Marshal(map[string]any{"jsonrpc": "1.0", "id": "test", "method": method, "params": params})
	req, _ := http.NewRequest(http.MethodPost, n.url+"/wallet/ots", bytes.NewReader(body))
	req.SetBasicAuth(n.user, n.pwd)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		n.t.Fatal(err)
	}
	defer res.Body.Close()
	var ans struct {
		Result json.RawMessage `json:"result"`
		Error  any             `json:"error"`
	}
	if err := json.NewDecoder(res.Body).Decode(&ans); err != nil || ans.Error != nil {
		n.t.Fatalf("%s: %v %v", method, err, ans.Error)
	}
	if out != nil {
		if err := json.Unmarshal(ans.Result, out); err != nil {
			n.t.Fatal(err)
		}
	}
}

func (n regtest) mine(blocks int) {
	n.t.Helper()
	var addr string
	n.call("getnewaddress", &addr)
	n.call("generatetoaddress", nil, blocks, addr)
}

// TestRealOTS (key management, concept 4.7): the checkpoints of the key
// log are anchored in a Bitcoin block chain through a real OpenTimestamps
// calendar (otsd) and a real Bitcoin node in regtest mode
// (tests/keystores/ots.sh). The digest is submitted, the proof waits until
// the calendar's transaction is in a block with enough confirmations, then
// it is checked against the node and stored; the check of the log
// verifies it; a changed proof, another digest or a node on another chain
// do not count.
func TestRealOTS(t *testing.T) {
	calURL := os.Getenv("EWIKI_TEST_OTS_URL")
	if calURL == "" {
		t.Skip("EWIKI_TEST_OTS_URL not set (tests/keystores/ots.sh)")
	}
	pwd, err := os.ReadFile(os.Getenv("EWIKI_TEST_BTC_RPC_PASSWORD_FILE"))
	if err != nil {
		t.Fatal(err)
	}
	node := regtest{t: t, url: os.Getenv("EWIKI_TEST_BTC_RPC"), user: os.Getenv("EWIKI_TEST_BTC_RPC_USER"), pwd: string(pwd)}
	e := setup(t)
	ctx := context.Background()
	admin := e.client()
	admin.login("admin", adminPW)

	checkpoint := func() {
		t.Helper()
		if err := pgx.BeginFunc(ctx, e.app.DB, func(tx pgx.Tx) error {
			if err := keys.AppendLog(ctx, tx, "test", "core/test", map[string]any{"n": 1}); err != nil {
				return err
			}
			_, err := e.app.KeyStore.Checkpoint(ctx, tx, signature.SealKey)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	checkpoint()
	type otsState struct {
		Calendars   []string `json:"calendars"`
		RPC         string   `json:"bitcoin_rpc"`
		Password    string   `json:"bitcoin_rpc_password"`
		PasswordSet bool     `json:"bitcoin_rpc_password_set"`
		Chain       string   `json:"bitcoin_chain"`
		Confirmed   int      `json:"confirmed"`
		Waiting     int      `json:"waiting"`
		Open        int      `json:"open"`
		LastError   string   `json:"last_error"`
	}
	var st struct {
		OTS otsState `json:"ots"`
	}
	settings := map[string]any{"calendars": []string{calURL}, "bitcoin_rpc": node.url, "bitcoin_rpc_user": node.user,
		"bitcoin_rpc_password": "wrong", "bitcoin_chain": "regtest"}

	// refused: calendars without a node or explorer, a node over http
	// elsewhere, an address with access data, an unknown chain, an explorer
	// over http elsewhere
	for _, bad := range []map[string]any{
		{"calendars": []string{calURL}},
		{"calendars": []string{calURL}, "bitcoin_rpc": "http://node.example.com:8332"},
		{"calendars": []string{"https://user:pw@calendar.example.com"}, "bitcoin_rpc": node.url},
		{"calendars": []string{calURL}, "bitcoin_rpc": node.url, "bitcoin_chain": "dogecoin"},
		{"calendars": []string{calURL}, "explorers": []string{"http://explorer.example.com/api"}},
	} {
		admin.must("PUT", "/api/v1/admin/keys/log/anchor/ots", bad, nil, 400)
	}

	// a wrong password: nothing submitted, the error shown
	admin.must("PUT", "/api/v1/admin/keys/log/anchor/ots", settings, &st, 200)
	if !st.OTS.PasswordSet || st.OTS.Password != "" || st.OTS.Chain != "regtest" || st.OTS.Open == 0 {
		t.Fatalf("settings: %+v", st.OTS)
	}
	admin.must("POST", "/api/v1/admin/keys/log/anchor/run", nil, &st, 200)
	if st.OTS.Confirmed != 0 || st.OTS.Waiting != 0 || st.OTS.Open == 0 || !strings.Contains(st.OTS.LastError, "access refused") {
		t.Fatalf("with a wrong password: %+v", st.OTS)
	}
	// the right password ("********" keeps a password, so it is sent anew)
	settings["bitcoin_rpc_password"] = node.pwd
	admin.must("PUT", "/api/v1/admin/keys/log/anchor/ots", settings, &st, 200)
	settings["bitcoin_rpc_password"] = "********"
	admin.must("PUT", "/api/v1/admin/keys/log/anchor/ots", settings, &st, 200)
	if e.app.Config.Get().KeyLog.OTS.BitcoinPassword != node.pwd {
		t.Fatal("the password was not kept")
	}

	// until a block confirms the calendar's transaction, the proof waits
	run := func() otsState {
		t.Helper()
		st.OTS = otsState{}
		admin.must("POST", "/api/v1/admin/keys/log/anchor/run", nil, &st, 200)
		return st.OTS
	}
	if s := run(); s.Confirmed != 0 || s.Waiting == 0 || s.LastError != "" {
		t.Fatalf("before a block: %+v", s)
	}
	// the calendar sends its transaction; blocks confirm it until the
	// calendar gives out the proof (after 2 confirmations), still short of
	// the confirmations the wiki needs
	waitFor(t, "the calendar's proof", func() bool {
		node.mine(1)
		s := run()
		var tip int64
		node.call("getblockcount", &tip)
		if s.Confirmed != 0 {
			// the calendar was slower than the blocks: anchored, but only
			// with 6 confirmations
			var authority string
			if err := e.app.DB.QueryRow(ctx, `SELECT authority FROM key_log_anchors WHERE kind='ots' LIMIT 1`).Scan(&authority); err != nil {
				t.Fatal(err)
			}
			var h int64
			if _, err := fmt.Sscanf(authority, "bitcoin:regtest block %d", &h); err != nil || tip-h+1 < 6 {
				t.Fatalf("anchored with fewer than 6 confirmations: %s at %d", authority, tip)
			}
			return true
		}
		var proof []byte
		var seq int64
		var hash []byte
		if err := e.app.DB.QueryRow(ctx, `SELECT p.seq, c.hash, p.proof FROM key_log_ots_pending p
			JOIN key_log_checkpoints c ON c.seq=p.seq ORDER BY p.seq LIMIT 1`).Scan(&seq, &hash, &proof); err != nil {
			t.Fatal(err)
		}
		pt, err := ots.Parse(proof, keys.CheckpointDigest(seq, hash))
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range pt.Leaves() {
			if l.Attestation.IsBitcoin() {
				// waiting although the block is there: fewer than 6 confirmations
				if conf := tip - int64(l.Attestation.Height) + 1; conf >= 6 {
					t.Fatalf("not anchored with %d confirmations: %+v", conf, s)
				}
				return true
			}
		}
		return false
	})
	// enough confirmations: checked against the node and stored
	node.mine(6)
	s := run()
	if s.Confirmed == 0 || s.LastError != "" {
		t.Fatalf("after 6 confirmations: %+v", s)
	}
	var check struct {
		OK      bool `json:"ok"`
		Anchors struct {
			Checked   int    `json:"checked"`
			Problem   string `json:"problem"`
			Unchecked int    `json:"unchecked"`
		} `json:"anchors"`
	}
	admin.must("GET", "/api/v1/admin/keys/log/verify", nil, &check, 200)
	if !check.OK || check.Anchors.Checked != s.Confirmed || check.Anchors.Problem != "" || check.Anchors.Unchecked != 0 {
		t.Fatalf("check of the proofs: %+v", check)
	}

	// the stored proof: right block time; another digest, a changed height
	// or a node on another chain do not count
	var seq int64
	var hash, proof []byte
	var at time.Time
	var authority string
	if err := e.app.DB.QueryRow(ctx, `SELECT a.seq, c.hash, a.token, a.gen_time, a.authority FROM key_log_anchors a
		JOIN key_log_checkpoints c ON c.seq=a.seq WHERE a.kind='ots' ORDER BY a.seq LIMIT 1`).Scan(&seq, &hash, &proof, &at, &authority); err != nil {
		t.Fatal(err)
	}
	src, err := e.app.BitcoinSource(ctx)
	if err != nil {
		t.Fatal(err)
	}
	bn, ok := src.(*keys.BitcoinNode)
	if !ok {
		t.Fatalf("source: %T", src)
	}
	digest := keys.CheckpointDigest(seq, hash)
	block, err := keys.CheckOTSProof(ctx, bn, digest, proof)
	if err != nil || !block.Time.Equal(at) || !strings.HasPrefix(authority, "bitcoin:regtest block ") {
		t.Fatalf("stored proof: %v %+v %s %s", err, block, at, authority)
	}
	other := bytes.Clone(digest)
	other[0] ^= 1
	if _, err := keys.CheckOTSProof(ctx, bn, other, proof); err == nil {
		t.Fatal("a proof counts for another digest")
	}
	pt, _ := ots.Parse(proof, digest)
	for _, l := range pt.Leaves() {
		if l.Attestation.IsBitcoin() {
			n := pt.Find(l.Msg)
			for i := range n.Attestations {
				if n.Attestations[i].IsBitcoin() {
					h := n.Attestations[i].Height - 1
					n.Attestations[i].Height = h
					n.Attestations[i].Payload = []byte{byte(h)} // regtest heights stay below 128
				}
			}
		}
	}
	if _, err := keys.CheckOTSProof(ctx, bn, digest, pt.Marshal()); err == nil {
		t.Fatal("a proof with another block counts")
	}
	mainNode := *bn
	mainNode.Chain = "main"
	if _, err := keys.CheckOTSProof(ctx, &mainNode, digest, proof); err == nil || !strings.Contains(err.Error(), "chain") {
		t.Fatalf("a node on another chain: %v", err)
	}
	// a proof is never changed
	if _, err := e.app.DB.Exec(ctx, `UPDATE key_log_anchors SET token='\x00' WHERE kind='ots'`); err == nil {
		t.Fatal("a proof was changed")
	}
	// without a node the proofs cannot be checked and say so; switching
	// the calendars off keeps the stored proofs
	admin.must("PUT", "/api/v1/admin/keys/log/anchor/ots", map[string]any{}, &st, 200)
	admin.must("GET", "/api/v1/admin/keys/log/verify", nil, &check, 200)
	if check.Anchors.Unchecked != s.Confirmed || check.Anchors.Problem != "" {
		t.Fatalf("check without a node: %+v", check)
	}
}

// waitFor polls cond until it holds (at most a minute).
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Minute)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("waited in vain for %s", what)
		}
		time.Sleep(500 * time.Millisecond)
	}
}
