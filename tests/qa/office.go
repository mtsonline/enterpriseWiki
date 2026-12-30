package main

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The office part of the live load (plan-lasttest-gleichzeitig-technik.md):
// many office documents edited at the same time. The editing itself runs
// in the office server; the wiki carries WOPI: every person who opens a
// document makes the office server ask for the file's details
// (CheckFileInfo) with that person's token, the server locks the document
// once, reads it, saves it again and again while people type (PutFile,
// autosave) and renews the lock. Here the load generator plays the office
// server for the wiki (discovery and proof key like a real one, so the wiki
// checks every request as in production) and measures the WOPI requests;
// the last saved version must be the one the wiki hands out afterwards.
// A real office server runs in the CI job "office" (with the documents and
// people it allows).

// OfficeStage is one stage of the office load.
type OfficeStage struct {
	Documents int        `json:"documents"`
	Group     int        `json:"group"` // persons per document
	Saves     int64      `json:"saves"`
	Failed    int64      `json:"failed"` // WOPI requests that failed (status other than expected)
	Lost      int        `json:"lost"`   // documents whose last saved version the wiki did not hand out
	First     string     `json:"first_failure,omitempty"`
	Ops       []OpResult `json:"ops"`
	WikiCPU   float64    `json:"wiki_cpu_cores"`
	Met       bool       `json:"met"`
}

// officeServer plays the office server: discovery with a proof key.
type officeServer struct {
	key *rsa.PrivateKey
	url string
	srv *http.Server
}

func startOfficeServer() (*officeServer, error) {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	o := &officeServer{key: k, url: "http://" + ln.Addr().String()}
	mux := http.NewServeMux()
	mux.HandleFunc("/hosting/discovery", func(w http.ResponseWriter, r *http.Request) {
		b64 := base64.StdEncoding.EncodeToString
		src := o.url + "/browser/qa/cool.html?"
		fmt.Fprintf(w, `<wopi-discovery><net-zone name="external-http">
<app name="writer"><action ext="docx" name="edit" urlsrc="%[1]s"/><action ext="docx" name="view" urlsrc="%[1]s"/></app>
</net-zone><proof-key modulus="%[2]s" exponent="%[3]s"/></wopi-discovery>`, src, b64(k.N.Bytes()), b64(big.NewInt(int64(k.E)).Bytes()))
	})
	mux.HandleFunc("/healthcheck", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("true")) })
	o.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = o.srv.Serve(ln) }()
	return o, nil
}

// sign returns the proof headers of a WOPI request (as office servers
// sign them: token, the full URL in upper case and the time in ticks).
func (o *officeServer) sign(token, fullURL string) map[string]string {
	ts := 621355968000000000 + time.Now().UnixNano()/100
	tb, ub := []byte(token), []byte(strings.ToUpper(fullURL))
	data := binary.BigEndian.AppendUint32(nil, uint32(len(tb))) // #nosec G115 -- a short token
	data = append(data, tb...)
	data = binary.BigEndian.AppendUint32(data, uint32(len(ub))) // #nosec G115 -- a short URL
	data = append(data, ub...)
	data = binary.BigEndian.AppendUint32(data, 8)
	data = binary.BigEndian.AppendUint64(data, uint64(ts)) // #nosec G115 -- ticks are positive
	dg := sha256.Sum256(data)
	sig, _ := rsa.SignPKCS1v15(rand.Reader, o.key, crypto.SHA256, dg[:])
	return map[string]string{"X-WOPI-TimeStamp": strconv.FormatInt(ts, 10), "X-WOPI-Proof": base64.StdEncoding.EncodeToString(sig)}
}

// useOffice points the wiki at the office server of the generator and
// returns how to set the settings back.
func useOffice(adm *Client, o *officeServer) (func(), error) {
	var before map[string]json.RawMessage
	if err := adm.Do("GET", "/api/v1/admin/settings", nil).JSON(&before); err != nil {
		return nil, fmt.Errorf("reading the settings: %w", err)
	}
	var media map[string]any
	_ = json.Unmarshal(before["media"], &media)
	if media == nil {
		media = map[string]any{}
	}
	old := media["viewer"]
	media["viewer"] = "office.collabora"
	if r := adm.Do("PUT", "/api/v1/admin/settings", map[string]any{"plugin_settings": map[string]any{"office.collabora": map[string]any{"url": o.url}}, "media": media}); r.Status != 200 {
		return nil, fmt.Errorf("setting the office server: status %d %s", r.Status, r.Body)
	}
	return func() {
		media["viewer"] = old
		_ = adm.Do("PUT", "/api/v1/admin/settings", map[string]any{"media": media})
	}, nil
}

// officeStage opens docs documents with group persons each and plays the
// office server for the measuring time: every person joins (CheckFileInfo),
// the document is locked, read, saved every few seconds and the lock is
// renewed; at the end it is unlocked and the last version is checked.
func officeStage(o Options, adm *Client, office *officeServer, w *World, docs, group int, hold time.Duration, cookies []string, editors []int) OfficeStage {
	st := OfficeStage{Documents: docs, Group: group}
	rec := newRecorder()
	var failed, saves atomic.Int64
	var lost atomic.Int64
	var first sync.Once
	fail := func(what string, r *Resp) {
		failed.Add(1)
		first.Do(func() { st.First = fmt.Sprintf("%s: status %d %.200s", what, r.Status, r.Body) })
	}
	// the documents first, one after the other: uploads have the limit of
	// one account, which is not what is measured; a limited upload waits
	uc := adm.clone() // Upload sets the headers of its client
	uc.Patient = true
	ids := make([]int64, docs)
	for d := range docs {
		var m idObj
		up := uc.Upload("", "/api/v1/media", map[string]string{"meta": fmt.Sprintf(`{"category_id":%d,"title":"QA office %d"}`, w.Collab, d+1)},
			fmt.Sprintf("qa-office-%d-%d.docx", time.Now().UnixNano(), d), []byte("PK qa office v0"))
		if up.JSON(&m) != nil || m.ID == 0 {
			fail("upload", up)
			continue
		}
		ids[d] = m.ID
	}
	cpu0, t0 := cpuSeconds(o.ServerPID), time.Now()
	var wg sync.WaitGroup
	for d := range docs {
		if ids[d] == 0 {
			continue
		}
		wg.Add(1)
		go func(d int) {
			defer wg.Done()
			m := idObj{ID: ids[d]}
			// every person opens the document: a token of their own
			var tokens []string
			src := ""
			for g := range group {
				c := newClient(o.Base, "office")
				c.Cookie = cookies[editors[(d+g)%len(editors)]]
				var res struct {
					Action struct {
						URL  string            `json:"url"`
						Form map[string]string `json:"form"`
					} `json:"action"`
				}
				r := c.Do("POST", fmt.Sprintf("/api/v1/media/%d/open", m.ID), map[string]string{"viewer": "office.collabora", "mode": "edit"})
				if r.Status != 200 || r.JSON(&res) != nil || res.Action.Form["access_token"] == "" {
					fail("open", r)
					continue
				}
				tokens = append(tokens, res.Action.Form["access_token"])
				if u, err := url.Parse(res.Action.URL); err == nil {
					src = u.Query().Get("WOPISrc")
				}
			}
			if len(tokens) == 0 || src == "" {
				return
			}
			wc := newClient(o.Base, "wopi")
			wc.rec = rec
			wc.NoCSRF = true
			call := func(op, method, suffix, token string, hdr map[string]string, body []byte, want int) *Resp {
				full := src + suffix + "?access_token=" + url.QueryEscape(token)
				path := strings.TrimPrefix(full, strings.TrimSuffix(o.Base, "/"))
				if u, err := url.Parse(full); err == nil {
					path = u.RequestURI()
				}
				wc.Headers = office.sign(token, full)
				for k, v := range hdr {
					wc.Headers[k] = v
				}
				var b any
				if body != nil {
					b = body
				}
				r := wc.DoOp(op, method, path, b)
				if r.Status != want {
					fail(op, r)
				}
				return r
			}
			for _, t := range tokens {
				call("wopi: CheckFileInfo (a person joins)", "GET", "", t, nil, nil, 200)
			}
			lock := fmt.Sprintf("qa-lock-%d", d)
			call("wopi: Lock", "POST", "", tokens[0], map[string]string{"X-WOPI-Override": "LOCK", "X-WOPI-Lock": lock}, nil, 200)
			call("wopi: GetFile", "GET", "/contents", tokens[0], nil, nil, 200)
			var last []byte
			end := time.Now().Add(hold)
			for n := 1; time.Now().Before(end); n++ {
				time.Sleep(2 * time.Second) // autosave while people type
				body := []byte(fmt.Sprintf("PK qa office %d v%d %s", d, n, bytes.Repeat([]byte("x"), 2000)))
				// the person whose change is saved (the token of the editor)
				if r := call("wopi: PutFile (autosave)", "POST", "/contents", tokens[n%len(tokens)], map[string]string{"X-WOPI-Override": "PUT", "X-WOPI-Lock": lock}, body, 200); r.Status == 200 {
					last = body
					saves.Add(1)
				}
				if n%5 == 0 {
					call("wopi: RefreshLock", "POST", "", tokens[0], map[string]string{"X-WOPI-Override": "REFRESH_LOCK", "X-WOPI-Lock": lock}, nil, 200)
				}
			}
			call("wopi: Unlock", "POST", "", tokens[0], map[string]string{"X-WOPI-Override": "UNLOCK", "X-WOPI-Lock": lock}, nil, 200)
			// nothing may be lost: the wiki hands out the last saved version
			if last != nil {
				// a refused check is a failed request, not a lost save
				if r := call("wopi: GetFile (check)", "GET", "/contents", tokens[0], nil, nil, 200); r.Status == 200 && !bytes.Equal(r.Body, last) {
					lost.Add(1)
				}
			}
		}(d)
	}
	wg.Wait()
	if cpu1 := cpuSeconds(o.ServerPID); cpu1 > cpu0 {
		st.WikiCPU = round1((cpu1 - cpu0) / time.Since(t0).Seconds())
	}
	st.Ops, _ = rec.Results()
	st.Saves, st.Failed, st.Lost = saves.Load(), failed.Load(), int(lost.Load())
	st.Met = st.Failed == 0 && st.Lost == 0
	for _, op := range st.Ops {
		if op.P95 > 1000 {
			st.Met = false
		}
	}
	return st
}
