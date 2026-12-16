package app

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/audit"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestStoredUpTo: a plugin may store part of a batch or all of it, from
// the start; an id that is not in the batch counts as nothing stored.
func TestStoredUpTo(t *testing.T) {
	entries := []audit.Entry{{ID: 14}, {ID: 10}, {ID: 11}} // the order of the cursor: ids need not rise
	for up, want := range map[int64]int{14: 1, 10: 2, 11: 3, 9: 0, 12: 0, 0: 0, 15: 0} {
		got, err := storedUpTo(entries, up)
		if got != want || (want == 0) != (err != nil) {
			t.Errorf("stored_up_to %d: %d %v, want %d", up, got, err, want)
		}
	}
}

// TestAuditSinkEntry: a person with id and name, anyone else as a system
// with the name of the log; the object; before, after, browser and
// channel in the detail.
func TestAuditSinkEntry(t *testing.T) {
	uid, eid := int64(7), int64(42)
	e := auditSinkEntry(audit.Entry{ID: 3, At: time.Unix(1700000000, 0), UserID: &uid, Actor: "pia", Action: "user.update", EntityType: "user", EntityID: &eid,
		Before: json.RawMessage(`{"a":1}`), After: json.RawMessage(`{"a":2}`), IP: "192.0.2.1", UserAgent: "Firefox", Via: "session"})
	if e.GetActor().GetKind() != pluginv1.Principal_KIND_PERSON || e.GetActor().GetPerson().GetId() != 7 || e.GetActor().GetPerson().GetUsername() != "pia" ||
		e.GetObject().GetKind() != "user" || e.GetObject().GetId() != "42" || e.GetIp() != "192.0.2.1" || e.GetAt().AsTime().Unix() != 1700000000 {
		t.Fatalf("entry: %v", e)
	}
	var d map[string]any
	if err := json.Unmarshal([]byte(e.GetDetailJson()), &d); err != nil || d["via"] != "session" || d["user_agent"] != "Firefox" || d["before"] == nil || d["after"] == nil {
		t.Fatalf("detail: %s %v", e.GetDetailJson(), err)
	}
	s := auditSinkEntry(audit.Entry{ID: 4, Actor: "worker", Action: "mail.sent", EntityType: "mail"})
	if s.GetActor().GetKind() != pluginv1.Principal_KIND_SYSTEM || s.GetActor().GetSystem() != "worker" || s.GetObject().GetId() != "" || s.GetDetailJson() != "{}" {
		t.Fatalf("system entry: %v", s)
	}
}
