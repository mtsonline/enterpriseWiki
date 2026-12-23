package server_test

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/actions"
)

// auditMissing lists the changing actions that write no audit entry yet
// (decision of the project owner of 22.12.2026: every changing action is
// in the audit log). The list may only shrink; it is rewritten with
// EWIKI_ACTIONS_UPDATE=1.
const auditMissing = "../actions/audit-missing.txt"

// auditNotNeeded are changing actions that write no audit entry on
// purpose, each with its reason.
var auditNotNeeded = map[string]string{
	// reading (the request carries a query or text), nothing is stored
	"core.elements.preview":  "shows how a text will look; stores nothing",
	"core.html.to_html":      "converts text for the editor; stores nothing",
	"core.html.to_markdown":  "converts text for the editor; stores nothing",
	"core.properties.query":  "reads what the caller may see; stores nothing",
	"core.properties.report": "reads what the caller may see; stores nothing",
	"core.properties.trend":  "reads what the caller may see; stores nothing",
	"core.share.check":       "names who would be notified; sends nothing",
	"core.signatures.verify": "checks an exported record; stores nothing",
	"core.sources.preview":   "shows what a source selects; stores nothing",
	"office.m365.test":       "tests the connection; stores and sends nothing",
	"core.elements.view":     "counts a view for the insights (statistics, no change)",
	// personal marks and settings of the own account, seen by nobody else as a change
	"core.favorites.add":        "a personal mark of the own account",
	"core.favorites.remove":     "a personal mark of the own account",
	"core.favorites.order":      "the order of the own favorites",
	"core.reactions.react":      "a personal reaction of the own account",
	"core.me.inbox.read":        "marks own notifications as read",
	"core.me.inbox.delete":      "deletes an own notification",
	"core.me.watches.set":       "a personal watch of the own account",
	"core.me.watches.remove":    "a personal watch of the own account",
	"core.me.notifications.set": "the own notification settings",
	"core.scheme.set":           "the own light or dark display",
	// steps whose result writes the entry
	"core.me.mfa.setup.begin":     "step 1 only; the factor exists after step 2 (mfa.enroll)",
	"workflow.process.cases.sign": "starts a signature; the signature writes signature.create",
	"core.import.upload.part":     "a part of an upload; the upload writes import.upload at its start",
}

// auditOnChange are actions that write their audit entry (safety.audit_event)
// only when something changes; their examples change nothing, so the
// entry is not seen there.
var auditOnChange = map[string]string{
	"core.limits.update":   "the example sets a limit to its default value",
	"core.settings.import": "the example only shows what would change (without apply)",
}

// auditSeen collects, per action, the audit events its successful example
// requests wrote (found by the User-Agent of the request).
type auditSeen struct {
	mu   sync.Mutex
	seen map[string]map[string]bool
}

// note reads the audit events of one request.
func (a *auditSeen) note(t *testing.T, e *env, id, agent string) {
	t.Helper()
	rows, err := e.app.DB.Query(context.Background(), `SELECT DISTINCT action FROM audit_log WHERE user_agent = $1`, agent)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var events []string
	for rows.Next() {
		var ev string
		if err := rows.Scan(&ev); err != nil {
			t.Fatal(err)
		}
		events = append(events, ev)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.seen == nil {
		a.seen = map[string]map[string]bool{}
	}
	if a.seen[id] == nil {
		a.seen[id] = map[string]bool{}
	}
	for _, ev := range events {
		a.seen[id][ev] = true
	}
}

// checkAuditEntries: every changing action whose example ran writes an
// audit entry, and the one it declares (safety.audit_event, several
// separated by commas); an action without one is in auditMissing or
// auditNotNeeded.
func checkAuditEntries(t *testing.T, all []actions.Action, a *auditSeen) {
	t.Helper()
	a.mu.Lock()
	defer a.mu.Unlock()
	if path := os.Getenv("EWIKI_AUDIT_REPORT"); path != "" {
		report := map[string][]string{}
		for id, evs := range a.seen {
			list := make([]string, 0, len(evs))
			for ev := range evs {
				list = append(list, ev)
			}
			sort.Strings(list)
			report[id] = list
		}
		b, _ := json.MarshalIndent(report, "", " ")
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var missing []string
	for _, act := range all {
		evs, ran := a.seen[act.ID]
		if !ran {
			continue // no successful example (examples-missing.txt)
		}
		if act.Safety != nil && act.Safety.AuditEvent != "" {
			declared := act.Safety.AuditEvent
			ok := false
			for _, ev := range strings.Split(declared, ",") {
				ok = ok || evs[strings.TrimSpace(ev)]
			}
			if _, unchanged := auditOnChange[act.ID]; !ok && !(unchanged && len(evs) == 0) {
				t.Errorf("%s declares the audit event %q but wrote %v", act.ID, declared, eventList(evs))
			}
			continue
		}
		if len(evs) > 0 {
			t.Errorf("%s writes the audit events %v: name them in safety.audit_event", act.ID, eventList(evs))
			continue
		}
		if _, ok := auditNotNeeded[act.ID]; !ok {
			missing = append(missing, act.ID)
		}
	}
	sort.Strings(missing)
	if os.Getenv("EWIKI_ACTIONS_UPDATE") == "1" {
		head := "# Changing actions that write no audit entry yet (decision of 22.12.2026:\n# every change is in the audit log). The list may only shrink.\n# Rewritten with EWIKI_ACTIONS_UPDATE=1.\n"
		body := head
		if len(missing) > 0 {
			body += strings.Join(missing, "\n") + "\n"
		}
		if err := os.WriteFile(auditMissing, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	listed := readList(t, auditMissing)
	for _, id := range missing {
		if !slices.Contains(listed, id) {
			t.Errorf("%s changes something but writes no audit entry: write one (audit.Log in the same transaction) and name it in safety.audit_event", id)
		}
	}
	for _, id := range listed {
		if evs, ran := a.seen[id]; ran && len(evs) > 0 {
			t.Errorf("%s is listed in %s but writes an audit entry now: remove it from the list", id, auditMissing)
		}
	}
}

// eventList is the sorted events of a set.
func eventList(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// readList reads the lines of a list file without comments and blanks.
func readList(t *testing.T, path string) []string {
	t.Helper()
	f, err := os.Open(path) // #nosec G304 -- a list of the repository
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if l := strings.TrimSpace(sc.Text()); l != "" && !strings.HasPrefix(l, "#") {
			out = append(out, l)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}
