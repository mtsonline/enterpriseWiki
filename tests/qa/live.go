package main

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// The load of live collaboration (plan-lasttest-gleichzeitig-technik.md,
// levels A and B): as in a large company, many working groups work at the
// same time, each in its own instance of a page - the live editor of the
// page and the whiteboards (drawings) in it - and on many pages at once.
// Every person keeps a WebSocket to the room of their instance and sends
// changes and the cursor without pause for the measuring time. Measured:
// the time from a change to every other person of the group, gaps in the
// stream (no message for more than a second although the others write),
// lost messages (each sender numbers its changes), failed connections and
// connections that broke off, and CPU and memory of the wiki.

// LiveOptions are the switches of the live load.
type LiveOptions struct {
	Stages string        // pages x instances per page x persons per instance, e.g. "1x1x5,1x20x6,20x10x6"
	Hold   time.Duration // measuring time per stage
	Rate   float64       // changes per second and person in the editor
	// Office: documents x persons per document, per stage (office.go)
	Office string
	// Nodes: the base URLs of all nodes of a cluster (empty: only the
	// wiki under test); the persons of a room are spread over them
	Nodes []string
	// FailNode and FailPID: a last stage in which the node FailNode
	// (process FailPID on this machine) is stopped after a third of the
	// measuring time; its persons connect to another node (level C)
	FailNode string
	FailPID  int
}

// LiveStage is one stage of the live load.
type LiveStage struct {
	Pages       int      `json:"pages"`
	Instances   int      `json:"instances"` // per page: the editor of the page and instances-1 whiteboards
	Group       int      `json:"group"`     // persons per instance
	Connections int      `json:"connections"`
	Connected   int      `json:"connected"`
	Failed      int      `json:"failed"` // connections that could not be opened
	Broken      int      `json:"broken"` // connections that broke off during the measuring time
	Sent        int64    `json:"sent"`
	Received    int64    `json:"received"`
	Lost        int64    `json:"lost"`  // changes a person of the group never received
	Gaps        int64    `json:"gaps"`  // pauses of more than a second in the stream of a person
	Relay       OpResult `json:"relay"` // time from a change to another person of the group
	WikiCPU     float64  `json:"wiki_cpu_cores"`
	GenCPU      float64  `json:"generator_cpu_cores"`
	SystemCPU   float64  `json:"machine_cpu_cores"`
	Cores       int      `json:"cores"`
	WikiRSS     float64  `json:"wiki_rss_mb"`
	Nodes       int      `json:"nodes,omitempty"`
	// Failover: a node was stopped during the stage; Reconnected persons
	// connected to another node, the slowest within ReconnectMax ms
	Failover     bool  `json:"failover,omitempty"`
	Reconnected  int   `json:"reconnected,omitempty"`
	ReconnectMax int64 `json:"reconnect_max_ms,omitempty"`
	Met          bool  `json:"met"`
}

// LiveResult is written to live.json.
type LiveResult struct {
	Started time.Time     `json:"started"`
	Target  string        `json:"target"`
	Hold    float64       `json:"hold_s"`
	Rate    float64       `json:"rate"`
	Machine string        `json:"machine"`
	Stages  []LiveStage   `json:"stages"`
	Office  []OfficeStage `json:"office,omitempty"`
	Notes   []string      `json:"notes"`
}

// Targets of the live load: relay p95 within 100 ms, p99 within 250 ms,
// at most 1 s; no lost change, no gap, no broken connection.
const (
	liveP95 = 100
	liveP99 = 250
	liveMax = 1000
)

type liveRoom struct {
	id      int64
	members []*livePerson
}

type livePerson struct {
	id   uint64
	sent atomic.Uint64
	// the last running number seen from each sender
	mu   sync.Mutex
	seen map[uint64]uint64
}

func live(o Options, lo LiveOptions, w *World) error {
	type stage struct{ pages, instances, group int }
	var stages []stage
	for _, s := range strings.Split(lo.Stages, ",") {
		var st stage
		if n, _ := fmt.Sscanf(strings.TrimSpace(s), "%dx%dx%d", &st.pages, &st.instances, &st.group); n == 3 && st.pages > 0 && st.instances > 0 && st.group > 1 {
			stages = append(stages, st)
		}
	}
	if len(stages) == 0 {
		return fmt.Errorf("no stages (pages x instances x persons, e.g. 1x20x6)")
	}
	adm, err := adminClient(o)
	if err != nil {
		return err
	}
	cookies, editors, err := signInAll(o, w)
	if err != nil {
		return err
	}
	res := &LiveResult{Started: time.Now(), Target: o.Base, Hold: lo.Hold.Seconds(), Rate: lo.Rate, Machine: machine()}
	for _, st := range stages {
		if st.group > len(editors) {
			return fmt.Errorf("stage %dx%dx%d: more persons per instance than editor accounts (%d)", st.pages, st.instances, st.group, len(editors))
		}
		rooms, err := livePages(adm, w, st.pages, st.instances)
		if err != nil {
			return err
		}
		ls := liveStage(o, lo, rooms, st.group, cookies, editors, false)
		ls.Pages, ls.Instances, ls.Group = st.pages, st.instances, st.group
		res.Stages = append(res.Stages, ls)
		fmt.Printf("live: %4d pages x %3d instances x %2d persons = %6d connections (%d failed, %d broke off): relay p95 %5.0f ms, p99 %5.0f ms, max %5.0f ms, lost %d, gaps %d; CPU cores: wiki %.1f, generator %.1f, machine %.1f of %d; wiki %4.0f MB; targets met: %v\n",
			ls.Pages, ls.Instances, ls.Group, ls.Connections, ls.Failed, ls.Broken, ls.Relay.P95, ls.Relay.P99, ls.Relay.Max, ls.Lost, ls.Gaps, ls.WikiCPU, ls.GenCPU, ls.SystemCPU, ls.Cores, ls.WikiRSS, ls.Met)
		if err := writeJSON(o.Out, "live.json", res); err != nil {
			return err
		}
		time.Sleep(5 * time.Second)
	}
	if lo.FailNode != "" {
		// level C: a node fails in the middle of the work
		rooms, err := livePages(adm, w, 1, 10)
		if err != nil {
			return err
		}
		ls := liveStage(o, lo, rooms, 6, cookies, editors, true)
		ls.Pages, ls.Instances, ls.Group = 1, 10, 6
		res.Stages = append(res.Stages, ls)
		fmt.Printf("live: failover of a node: %d persons broke off, %d connected to another node, the slowest after %d ms; targets met: %v\n",
			ls.Broken, ls.Reconnected, ls.ReconnectMax, ls.Met)
		if err := writeJSON(o.Out, "live.json", res); err != nil {
			return err
		}
	} else if err := liveOffice(o, lo, w, adm, res, cookies, editors); err != nil {
		return err
	}
	res.Notes = append(res.Notes, "Wiki, database and load generator ran on the same machine ("+res.Machine+"). The generator needs part of the CPU itself, so the numbers are a lower bound for this hardware.")
	return writeJSON(o.Out, "live.json", res)
}

// liveOffice runs the stages of office documents (office.go): the load
// generator plays the office server for the time of the stages.
func liveOffice(o Options, lo LiveOptions, w *World, adm *Client, res *LiveResult, cookies []string, editors []int) error {
	type stage struct{ docs, group int }
	var stages []stage
	for _, s := range strings.Split(lo.Office, ",") {
		var st stage
		if n, _ := fmt.Sscanf(strings.TrimSpace(s), "%dx%d", &st.docs, &st.group); n == 2 && st.docs > 0 && st.group > 0 {
			stages = append(stages, st)
		}
	}
	if len(stages) == 0 {
		return nil
	}
	office, err := startOfficeServer()
	if err != nil {
		return err
	}
	defer func() { _ = office.srv.Close() }()
	reset, err := useOffice(adm, office)
	if err != nil {
		return err
	}
	defer reset()
	for _, st := range stages {
		st2 := officeStage(o, adm, office, w, st.docs, st.group, lo.Hold, cookies, editors)
		res.Office = append(res.Office, st2)
		fmt.Printf("live: %4d office documents x %2d persons: %d saves, %d failed requests, %d documents with a lost save; wiki %.1f cores; targets met: %v\n",
			st2.Documents, st2.Group, st2.Saves, st2.Failed, st2.Lost, st2.WikiCPU, st2.Met)
		if st2.First != "" {
			fmt.Printf("live: first failure: %s\n", st2.First)
		}
		if err := writeJSON(o.Out, "live.json", res); err != nil {
			return err
		}
	}
	return nil
}

// livePages creates pages with instances live instances each: the page
// itself (its editor) and instances-1 whiteboards (drawings) shown in it.
func livePages(adm *Client, w *World, pages, instances int) ([][]int64, error) {
	const svg = `<svg xmlns="http://www.w3.org/2000/svg" width="100" height="50" viewBox="0 0 100 50"><rect width="100" height="50" fill="#ffffff" stroke="#000000"/></svg>`
	scene := map[string]any{"type": "excalidraw", "version": 2, "elements": []map[string]any{{"id": "a", "type": "rectangle", "x": 0, "y": 0, "width": 100, "height": 50}},
		"appState": map[string]any{"viewBackgroundColor": "#ffffff"}, "files": map[string]any{}}
	out := make([][]int64, 0, pages)
	for p := range pages {
		var src strings.Builder
		src.WriteString("# Working groups\n\n")
		var rooms []int64
		for i := 1; i < instances; i++ {
			var d idObj
			r := adm.Do("POST", "/api/v1/elements", map[string]any{"category_id": w.Collab, "type": "content.drawing", "lang": "de",
				"title": fmt.Sprintf("QA live board %d-%d", p+1, i), "body": map[string]any{"alt": "Board of a working group", "scene": scene, "svg": svg}})
			if err := r.JSON(&d); err != nil || d.ID == 0 {
				return nil, fmt.Errorf("creating a whiteboard: status %d %s", r.Status, r.Body)
			}
			rooms = append(rooms, d.ID)
			fmt.Fprintf(&src, "## Group %d\n\n::drawing{id=%d}\n\n", i, d.ID)
		}
		var pg idObj
		r := adm.Do("POST", "/api/v1/elements", map[string]any{"category_id": w.Collab, "type": "core.html", "lang": "de",
			"title": fmt.Sprintf("QA live page %d", p+1), "body": mdBody(src.String())})
		if err := r.JSON(&pg); err != nil || pg.ID == 0 {
			return nil, fmt.Errorf("creating a live page: status %d %s", r.Status, r.Body)
		}
		out = append(out, append([]int64{pg.ID}, rooms...))
	}
	return out, nil
}

// liveStage runs one stage: group persons in every room for the measuring
// time, then counts what reached whom.
func liveStage(o Options, lo LiveOptions, pages [][]int64, group int, cookies []string, editors []int, failover bool) LiveStage {
	bases := lo.Nodes
	if len(bases) == 0 {
		bases = []string{o.Base}
	}
	if !failover {
		lo.FailNode = ""
	}
	rec := newRecorder()
	var rooms []*liveRoom
	for _, pg := range pages {
		for _, id := range pg {
			rooms = append(rooms, &liveRoom{id: id})
		}
	}
	st := LiveStage{Connections: len(rooms) * group, Nodes: len(bases), Failover: failover}
	var failed, broken, received, gaps, reconnected, reconnectMax atomic.Int64
	var failing atomic.Bool // a node was stopped: pauses do not count as gaps
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var wg sync.WaitGroup
	ready := make(chan struct{})
	var next atomic.Uint64
	var cpu0 float64
	measuring := atomic.Bool{}
	var start atomic.Int64 // when the measuring began (unix ns)
	stopSend := atomic.Bool{}
	for ri, room := range rooms {
		for g := range group {
			// different accounts in one room: a person counts once (the
			// limit of persons per document)
			acct := editors[(ri+g)%len(editors)]
			p := &livePerson{id: next.Add(1), seen: map[uint64]uint64{}}
			room.members = append(room.members, p)
			wg.Add(1)
			// the persons of a room are spread over the nodes of a cluster,
			// so their changes have to cross the cluster network
			home := bases[(ri+g)%len(bases)]
			go func(room *liveRoom, p *livePerson, cookie string, whiteboard bool, home string) {
				defer wg.Done()
				dial := func(base string, wait time.Duration) (*websocket.Conn, error) {
					c := newClient(base, "live")
					c.Cookie = cookie
					dctx, dc := context.WithTimeout(ctx, wait)
					defer dc()
					conn, _, err := dialCollab(dctx, c, room.id, "de", "")
					if err == nil {
						conn.SetReadLimit(1 << 20)
					}
					return conn, err
				}
				conn, err := dial(home, 60*time.Second)
				if err != nil {
					failed.Add(1)
					return
				}
				broke := make(chan struct{}, 1)
				read := func(conn *websocket.Conn) { // latency, order, gaps
					last := time.Now()
					for {
						typ, data, err := conn.Read(ctx)
						if err != nil {
							if ctx.Err() == nil {
								broke <- struct{}{}
							}
							return
						}
						now := time.Now()
						// a gap counts only within the measuring time
						if from := time.Unix(0, start.Load()); measuring.Load() && last.Before(from) {
							last = from
						}
						if measuring.Load() && now.Sub(last) > time.Second && !failing.Load() {
							gaps.Add(1)
						}
						last = now
						if typ != websocket.MessageBinary {
							continue
						}
						if from, seq, age, ok := parseSyncSeq(data); ok && from != p.id {
							received.Add(1)
							rec.Add("live: change reaches another person of the group", age, 200)
							p.mu.Lock()
							if seq > p.seen[from] {
								p.seen[from] = seq
							}
							p.mu.Unlock()
						}
					}
				}
				go read(conn)
				defer func() { _ = conn.CloseNow() }()
				// reconnect: after the failure of the node of this person, to
				// another node of the cluster, as a browser does
				reconnect := func() bool {
					failing.Store(true)
					t0 := time.Now()
					_ = conn.CloseNow()
					for i := 1; ctx.Err() == nil && time.Since(t0) < 30*time.Second; i++ {
						next := bases[(slices.Index(bases, home)+i)%len(bases)]
						if next == lo.FailNode {
							continue
						}
						c, err := dial(next, 5*time.Second)
						if err != nil {
							continue
						}
						conn, home = c, next
						reconnected.Add(1)
						ms := time.Since(t0).Milliseconds()
						for {
							old := reconnectMax.Load()
							if ms <= old || reconnectMax.CompareAndSwap(old, ms) {
								break
							}
						}
						go read(conn)
						return true
					}
					return false
				}
				<-ready
				r := rand.New(rand.NewPCG(p.id, 7)) // #nosec G404 -- timing of a test, not security
				// the editor: rate changes a second; a whiteboard: fewer
				// changes, the pointer with almost every message
				rate := lo.Rate
				if whiteboard {
					rate = lo.Rate * 2
				}
				tick := time.Duration(float64(time.Second) / max(rate, 0.1))
				clock := uint64(0)
				for ctx.Err() == nil && !stopSend.Load() {
					select {
					case <-ctx.Done():
					case <-broke:
						broken.Add(1)
						if lo.FailNode == "" || !reconnect() {
							return
						}
						continue
					case <-time.After(time.Duration((0.5 + r.Float64()) * float64(tick))):
					}
					if ctx.Err() != nil || stopSend.Load() {
						break
					}
					wctx, wc := context.WithTimeout(ctx, 10*time.Second)
					var err error
					if !whiteboard || clock%3 == 0 {
						seq := p.sent.Add(1)
						err = conn.Write(wctx, websocket.MessageBinary, syncMsgSeq(p.id, seq, 120))
					}
					if err == nil && (whiteboard || clock%2 == 0) {
						err = conn.Write(wctx, websocket.MessageBinary, awarenessMsg(p.id, clock, "x"))
					}
					wc()
					clock++
					if err != nil && ctx.Err() == nil {
						// the reader reports the broken connection
						select {
						case <-broke:
							broken.Add(1)
						case <-time.After(2 * time.Second):
							broken.Add(1)
						}
						if lo.FailNode == "" || !reconnect() {
							return
						}
					}
				}
			}(room, p, cookies[acct], room.id != pages[pageOf(pages, ri)][0], home)
		}
	}
	// everybody connects first (the ramp is not measured), then the stage
	time.Sleep(min(30*time.Second, time.Duration(st.Connections)*2*time.Millisecond+3*time.Second))
	rec.off.Store(false)
	start.Store(time.Now().UnixNano())
	measuring.Store(true)
	close(ready)
	t0 := time.Now()
	cpu0 = cpuSeconds(o.ServerPID)
	gen0 := selfCPU()
	sys0, cores := busyCPU()
	if failover && lo.FailPID > 0 {
		time.Sleep(lo.Hold / 3)
		fmt.Printf("live: stopping the node %s (process %d)\n", lo.FailNode, lo.FailPID)
		if pr, err := os.FindProcess(lo.FailPID); err == nil {
			_ = pr.Kill()
		}
		time.Sleep(lo.Hold - lo.Hold/3)
	} else {
		time.Sleep(lo.Hold)
	}
	measuring.Store(false)
	el := time.Since(t0).Seconds()
	cpu1 := cpuSeconds(o.ServerPID)
	st.WikiRSS = rssMB(o.ServerPID)
	if cpu1 > cpu0 {
		st.WikiCPU = round1((cpu1 - cpu0) / el)
	}
	sys1, _ := busyCPU()
	st.GenCPU, st.SystemCPU, st.Cores = round1((selfCPU()-gen0)/el), round1((sys1-sys0)/el), cores
	// stop sending, let the last messages arrive, then close: so every
	// change sent had the time to reach the others
	stopSend.Store(true)
	time.Sleep(3 * time.Second)
	cancel()
	wg.Wait()
	st.Failed, st.Broken = int(failed.Load()), int(broken.Load())
	st.Connected = st.Connections - st.Failed
	st.Received, st.Gaps = received.Load(), gaps.Load()
	for _, room := range rooms {
		for _, p := range room.members {
			n := p.sent.Load()
			st.Sent += int64(n) // #nosec G115 -- a count of messages
			for _, q := range room.members {
				if q == p {
					continue
				}
				q.mu.Lock()
				got := q.seen[p.id]
				q.mu.Unlock()
				if got < n {
					st.Lost += int64(n - got) // #nosec G115 -- a count of messages
				}
			}
		}
	}
	ops, _ := rec.Results()
	for _, op := range ops {
		st.Relay = op
	}
	st.Reconnected, st.ReconnectMax = int(reconnected.Load()), reconnectMax.Load()
	if failover {
		// a stopped node: its persons broke off and came back within 10 s at
		// another node (changes in between reach them through the document's
		// own synchronisation in a browser, which this generator does not play)
		st.Met = st.Failed == 0 && st.Broken > 0 && st.Reconnected == st.Broken && st.ReconnectMax <= 10000 && st.Relay.Count > 0
		return st
	}
	st.Met = st.Failed == 0 && st.Broken == 0 && st.Lost == 0 && st.Gaps == 0 &&
		st.Relay.Count > 0 && st.Relay.P95 <= liveP95 && st.Relay.P99 <= liveP99 && st.Relay.Max <= liveMax
	return st
}

// pageOf returns the page of the room number i (rooms are numbered page by
// page).
func pageOf(pages [][]int64, i int) int {
	for p, rooms := range pages {
		if i < len(rooms) {
			return p
		}
		i -= len(rooms)
	}
	return len(pages) - 1
}

// liveTable writes the stages of the live load for the report.
func liveTable(b *strings.Builder, r *LiveResult) {
	sort.SliceStable(r.Stages, func(i, j int) bool { return r.Stages[i].Connections < r.Stages[j].Connections })
	b.WriteString("| Pages | Instances per page | Persons per instance | Connections | Failed | Broke off | p50 ms | p95 ms | p99 ms | max ms | Lost | Gaps > 1 s | CPU cores: wiki / generator / machine | Wiki MB | Targets |\n")
	b.WriteString("|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---|\n")
	for _, s := range r.Stages {
		met := "no"
		if s.Met {
			met = "yes"
		}
		fmt.Fprintf(b, "| %d | %d | %d | %d | %d | %d | %.1f | %.1f | %.1f | %.1f | %d | %d | %.1f / %.1f / %.1f of %d | %.0f | %s |\n",
			s.Pages, s.Instances, s.Group, s.Connections, s.Failed, s.Broken, s.Relay.P50, s.Relay.P95, s.Relay.P99, s.Relay.Max, s.Lost, s.Gaps, s.WikiCPU, s.GenCPU, s.SystemCPU, s.Cores, s.WikiRSS, met)
	}
	for _, s := range r.Stages {
		if s.Failover {
			met := "no"
			if s.Met {
				met = "yes"
			}
			fmt.Fprintf(b, "\nFailure of a node in the middle of the work (%d nodes): %d persons broke off, %d connected to another node, the slowest after %d ms (target: all within 10 s). Targets: %s.\n",
				s.Nodes, s.Broken, s.Reconnected, s.ReconnectMax, met)
		}
	}
	if len(r.Office) > 0 {
		b.WriteString("\nOffice documents (the load generator plays the office server; the wiki checks every request with its proof key):\n\n")
		b.WriteString("| Documents | Persons per document | Saves | Failed requests | Lost saves | Wiki CPU cores | Targets |\n|---:|---:|---:|---:|---:|---:|---|\n")
		for _, s := range r.Office {
			met := "no"
			if s.Met {
				met = "yes"
			}
			fmt.Fprintf(b, "| %d | %d | %d | %d | %d | %.1f | %s |\n", s.Documents, s.Group, s.Saves, s.Failed, s.Lost, s.WikiCPU, met)
		}
		b.WriteString("\n| WOPI request | Count | p50 ms | p95 ms | p99 ms | max ms |\n|---|---:|---:|---:|---:|---:|\n")
		last := r.Office[len(r.Office)-1]
		for _, op := range last.Ops {
			fmt.Fprintf(b, "| %s | %d | %.1f | %.1f | %.1f | %.1f |\n", op.Op, op.Count, op.P50, op.P95, op.P99, op.Max)
		}
	}
	b.WriteString("\nTargets: relay p95 ≤ " + strconv.Itoa(liveP95) + " ms, p99 ≤ " + strconv.Itoa(liveP99) + " ms, max ≤ " + strconv.Itoa(liveMax) + " ms; no lost change, no gap of more than a second, no failed or broken connection.\n")
}
