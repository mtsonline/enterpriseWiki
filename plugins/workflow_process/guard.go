package workflow_process

// Permissions of workflows (declared in plugin.json):
//
//   - workflow.process.create: create workflows (in a category); whoever
//     creates one manages it through a rule of the workflow;
//   - workflow.process.manage: change and delete the workflow (instance
//     permission: on the workflow or for all workflows of a category) –
//     changes to the workflow of someone else are logged in detail and its
//     creator is notified;
//   - workflow.process.cases: see all cases of the workflow, cancel them and
//     decide about failed steps (instance permission).
//
// Who may carry out a step is defined only by the assignee of the step.

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/mail"
)

const (
	permCreate = "workflow.process.create"
	// permManage: change and delete the workflow (instance permission; the
	// creator gets it as a rule of the workflow, managers of the category
	// have it). Changes to the workflow of someone else are logged in
	// detail and its creator is told.
	permManage = "workflow.process.manage"
	permCases  = "workflow.process.cases"
)

// can reports whether the caller has the instance permission key on the
// workflow id in category cat (given on the workflow or, for all workflows
// there, on the category).
func can(ctx context.Context, gh *coreplugin.Host, id, cat int64, key string) bool {
	return gh.ACL.CanInstance(ctx, identity.From(ctx), acl.Instance{ID: id, Type: "workflow.process", CategoryID: cat}, key)
}

// guardHosts are the hosts of the apps, set in Setup (the element type is
// registered once per process, the plugin once per app).
var guardHosts coreplugin.PerSite[*coreplugin.Host] // per app: a closed app's host is never used

// guardHost returns the host of the site of ctx (nil before Setup).
func guardHost(ctx context.Context) *coreplugin.Host {
	return guardHosts.Get(ctx)
}

// CheckCreate implements content.Guard.
func (Type) CheckCreate(ctx context.Context, _ *content.Service, categoryID int64) error {
	gh := guardHost(ctx)
	if gh == nil {
		return nil
	}
	if gh.Can(ctx, categoryID, permCreate) || gh.Can(ctx, categoryID, permManage) {
		return nil
	}
	return apperr.Forbidden("creating workflows needs the permission %q in this category", "Create workflows")
}

// CheckChange implements content.Guard: changing or deleting a workflow
// needs the permission to manage it (its creator has it as a rule of the
// workflow). Who changes the workflow of someone else is logged in detail
// and its creator is told.
func (Type) CheckChange(ctx context.Context, _ *content.Service, el *content.Element, oldBody, newBody json.RawMessage) error {
	gh := guardHost(ctx)
	if gh == nil {
		return nil
	}
	if el.ID == 0 {
		return nil // a new workflow (or a copy): CheckCreate decided
	}
	if !can(ctx, gh, el.ID, el.CategoryID, permManage) {
		return apperr.Forbidden("changing this workflow needs the permission %q", "Manage the workflow")
	}
	p := identity.From(ctx)
	if p != nil && el.CreatedByID != nil && *el.CreatedByID == p.ID() {
		return nil
	}
	// workflow administrator changes a workflow of someone else
	changes := diffDefinitions(oldBody, newBody)
	action := "workflow.admin_change"
	if newBody == nil {
		action, changes = "workflow.admin_delete", []string{"deleted or moved"}
	}
	if err := audit.Log(ctx, gh.DB, action, "element", el.ID, map[string]any{"creator": el.CreatedByID}, map[string]any{"changes": changes}); err != nil {
		return err
	}
	if el.CreatedByID != nil && len(changes) > 0 {
		// the change is refused when its creator cannot be told
		if err := notifyCreator(ctx, el, p, changes); err != nil {
			return err
		}
	}
	return nil
}

// diffDefinitions describes the differences of two workflow definitions
// (steps added, removed or changed, with assignees).
func diffDefinitions(oldBody, newBody json.RawMessage) []string {
	var a, b Definition
	_ = json.Unmarshal(oldBody, &a)
	_ = json.Unmarshal(newBody, &b)
	out := []string{}
	byID := func(d Definition) map[string]Step {
		m := map[string]Step{}
		for _, s := range d.Steps {
			m[s.ID] = s
		}
		return m
	}
	oa, ob := byID(a), byID(b)
	for _, s := range b.Steps {
		old, ok := oa[s.ID]
		switch {
		case !ok:
			out = append(out, fmt.Sprintf("step %q (%s) added, assignees %s", s.Name, s.ID, assigneesText(s.Assignees)))
		case !reflect.DeepEqual(old.Assignees, s.Assignees):
			out = append(out, fmt.Sprintf("step %q (%s): assignees %s → %s", s.Name, s.ID, assigneesText(old.Assignees), assigneesText(s.Assignees)))
		case !reflect.DeepEqual(old, s):
			out = append(out, fmt.Sprintf("step %q (%s) changed", s.Name, s.ID))
		}
	}
	for _, s := range a.Steps {
		if _, ok := ob[s.ID]; !ok {
			out = append(out, fmt.Sprintf("step %q (%s) removed", s.Name, s.ID))
		}
	}
	if !reflect.DeepEqual(a.Fields, b.Fields) {
		out = append(out, "form fields changed")
	}
	if a.Description != b.Description {
		out = append(out, "description changed")
	}
	return out
}

func assigneeText(a Assignee) string {
	if a.Value == "" {
		return a.Type
	}
	return a.Type + " " + a.Value
}

func assigneesText(list []Assignee) string {
	parts := make([]string, len(list))
	for i, a := range list {
		parts[i] = assigneeText(a)
	}
	return strings.Join(parts, ", ")
}

// notifyCreator tells the creator of a workflow that an administrator changed it.
func notifyCreator(ctx context.Context, el *content.Element, by *identity.Principal, changes []string) error {
	h := guardHost(ctx)
	if h == nil || h.Mail == nil || !h.Mail.Enabled() {
		return nil
	}
	us, err := h.Mail.Users(ctx, h.DB, []int64{*el.CreatedByID})
	if err != nil || len(us) == 0 || us[0].Email == "" {
		return err
	}
	u := us[0]
	title := el.Titles[el.OriginalLang]
	link := fmt.Sprintf("%s/e/%d", strings.TrimSuffix(h.Config.Get().Server.BaseURL, "/"), el.ID)
	who := "–"
	if by != nil {
		who = by.DisplayName
		if who == "" {
			who = by.Handle()
		}
	}
	params := map[string]string{"name": u.Name, "title": title, "by": who, "changes": "- " + strings.Join(changes, "\n- "), "link": link}
	m := mail.Message{To: []string{u.Email}, Subject: h.T(ctx, u.Lang, "workflow.mail_admin_change_subject", params),
		Text: h.T(ctx, u.Lang, "workflow.mail_admin_change_body", params) + "\n\n" + link + "\n", Source: "workflow", Ref: fmt.Sprintf("element:%d", el.ID), Owner: -1}
	_, err = h.Mail.Enqueue(ctx, h.DB, m)
	return err
}
