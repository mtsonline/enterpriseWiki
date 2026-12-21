package sdkplugins

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Calendars at other services (manifest: calendar_providers, serves
// CalendarProvider; plan-sdk-kalender-technik.md, step 1). A person who
// connected their account at the service chooses the calendar in the
// profile; the wiki then writes the events that person is registered for
// into it, with the call token of that person (internal/app/sdkcalendar.go).
// The name of a provider is the name of a connection of the plugin made
// per person: the account the plugin writes with.

// ServesCalendarProvider is the extension service of calendars.
const ServesCalendarProvider = "CalendarProvider"

const maxCalendarProviders = 5

// checkCalendarProviders: calendar_providers need serves CalendarProvider
// and the other way round; each has an English label and the name of a
// connection per person.
func checkCalendarProviders(mf *pluginv1.Manifest) error {
	defs := mf.GetCalendarProviders()
	serves := slices.Contains(mf.GetServes(), ServesCalendarProvider)
	switch {
	case len(defs) > 0 && !serves:
		return fmt.Errorf("calendar_providers need serves: [%s]", ServesCalendarProvider)
	case serves && len(defs) == 0:
		return fmt.Errorf("serves %s needs calendar_providers", ServesCalendarProvider)
	case len(defs) > maxCalendarProviders:
		return fmt.Errorf("at most %d calendar_providers", maxCalendarProviders)
	}
	names := map[string]bool{}
	for _, d := range defs {
		name := d.GetName()
		switch {
		case !macroLocalRe.MatchString(name) || names[name]:
			return fmt.Errorf("calendar_providers %q: a unique name of lower-case letters, digits, - and _ (at most 31)", name)
		case d.GetLabel().GetText()["en"] == "":
			return fmt.Errorf("calendar_providers %s: a label in English is required", name)
		case d.GetConfig().GetJson() != "" || d.GetOutput().GetJson() != "" || d.GetIcon() != "" || d.GetPreview() || len(d.GetPatterns()) > 0:
			return fmt.Errorf("calendar_providers %s: only name, label and description are offered", name)
		case !slices.ContainsFunc(mf.GetConnections(), func(c *pluginv1.ConnectionDef) bool { return c.GetName() == name && c.GetPerPerson() }):
			return fmt.Errorf("calendar_providers %s: needs a connection per person of the same name (the account it writes with)", name)
		}
		names[name] = true
	}
	return nil
}

// CalendarProvider is a calendar of a usable plugin.
type CalendarProvider struct {
	Plugin string
	Def    *pluginv1.NamedDef
}

// CalendarProviders lists the calendars of the usable plugins (by plugin
// id and name, so the order is stable).
func (m *Manager) CalendarProviders() []CalendarProvider {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []CalendarProvider
	for _, e := range m.entries {
		if e.info.Error != "" || e.manifest == nil {
			continue
		}
		for _, d := range e.manifest.GetCalendarProviders() {
			out = append(out, CalendarProvider{Plugin: e.info.ID, Def: d})
		}
	}
	slices.SortFunc(out, func(a, b CalendarProvider) int {
		return strings.Compare(a.Plugin+"\x00"+a.Def.GetName(), b.Plugin+"\x00"+b.Def.GetName())
	})
	return out
}

// PutEvent writes an event into the calendar of the person of c.
func (m *Manager) PutEvent(ctx context.Context, pluginID string, req *pluginv1.PutEventRequest, c sdkhost.Call) (*pluginv1.PutEventResponse, error) {
	p, err := m.running(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	return p.PutEvent(ctx, req, c)
}

// DeleteEvent removes an event from the calendar of the person of c.
func (m *Manager) DeleteEvent(ctx context.Context, pluginID string, req *pluginv1.DeleteEventRequest, c sdkhost.Call) error {
	p, err := m.running(ctx, pluginID)
	if err != nil {
		return err
	}
	return p.DeleteEvent(ctx, req, c)
}

// FreeBusy asks the calendar of the person of c when the person is busy.
func (m *Manager) FreeBusy(ctx context.Context, pluginID string, req *pluginv1.FreeBusyRequest, c sdkhost.Call) (*pluginv1.FreeBusyResponse, error) {
	p, err := m.running(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	return p.FreeBusy(ctx, req, c)
}
