package sdkplugins

import (
	"context"
	"fmt"
	"regexp"
	"slices"

	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Content policies of SDK plugins (manifest: content_policies; plan
// plan-sdk-inhaltsrichtlinien-technik.md). A policy checks the title and
// body of pages and comments before they are saved and allows, warns or
// refuses; the wiki asks it before the transaction, within its time limit,
// and without the person who writes unless the policy needs the person and
// the administration confirmed it. A policy sees all content that is saved,
// so the plugin needs the provider grant content.inspect, confirmed at the
// installation (or in plugins.sdk_dev); without it its policies are never
// asked. A policy may set the properties it declares (sets_properties);
// the administration chooses for each whether its value is taken. Reading
// files (reads_files) is refused until the host offers it.

// ServesContentPolicy is the extension service of content policies.
const ServesContentPolicy = "ContentPolicy"

// GrantContentInspect is the provider grant a plugin needs for content
// policies: it receives all content when it is saved.
const GrantContentInspect = "content.inspect"

// contentPoliciesMax is the most content policies a plugin declares.
const contentPoliciesMax = 10

// policyPropertiesMax is the most properties a policy may set.
const policyPropertiesMax = 20

// propertyKeyRe is the key of a property (as in core.properties).
var propertyKeyRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

// typeNameRe is the name of an element type a policy checks ("core.html").
var typeNameRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,40}(\.[a-z][a-z0-9_-]{0,40}){1,4}$`)

// ContentPolicy is a declared content policy of a usable plugin.
type ContentPolicy struct {
	Plugin string
	// Names: the name of the plugin by language (manifest: name).
	Names map[string]string
	Def   *pluginv1.ContentPolicyDef
}

// checkContentPolicies: names once each (as editor commands), a label in
// English, element types that are names, no negative time; serves:
// ContentPolicy. What the host does not offer yet is refused by name.
func checkContentPolicies(mf *pluginv1.Manifest) error {
	defs := mf.GetContentPolicies()
	if len(defs) == 0 {
		return nil
	}
	if len(defs) > contentPoliciesMax {
		return fmt.Errorf("content_policies: at most %d", contentPoliciesMax)
	}
	if !slices.Contains(mf.GetServes(), ServesContentPolicy) {
		return fmt.Errorf("content_policies need serves: [%s]", ServesContentPolicy)
	}
	if !slices.ContainsFunc(mf.GetGrants(), func(g *pluginv1.Grant) bool { return g.GetKey() == GrantContentInspect }) {
		return fmt.Errorf("content_policies need the grant %s (they receive all content when it is saved)", GrantContentInspect)
	}
	seen := map[string]bool{}
	for _, d := range defs {
		name := d.GetName()
		switch {
		case !editorCommandRe.MatchString(name):
			return fmt.Errorf("content policy %q: a name of lower-case letters, digits, - and _ (at most 40)", name)
		case seen[name]:
			return fmt.Errorf("content policy %s is listed twice", name)
		case d.GetLabel().GetText()["en"] == "":
			return fmt.Errorf("content policy %s: a label in English is required", name)
		case d.GetTimeoutMs() < 0:
			return fmt.Errorf("content policy %s: timeout_ms must not be negative", name)
		case d.GetReadsFiles():
			return fmt.Errorf("content policy %s: reads_files is not offered yet", name)
		case len(d.GetSetsProperties()) > policyPropertiesMax:
			return fmt.Errorf("content policy %s: at most %d sets_properties", name, policyPropertiesMax)
		case len(d.GetTypes()) > 50:
			return fmt.Errorf("content policy %s: at most 50 types", name)
		}
		for _, t := range d.GetTypes() {
			if !typeNameRe.MatchString(t) {
				return fmt.Errorf("content policy %s: %q is not the name of an element type", name, t)
			}
		}
		keys := map[string]bool{}
		for _, k := range d.GetSetsProperties() {
			if !propertyKeyRe.MatchString(k) || keys[k] {
				return fmt.Errorf("content policy %s: %q in sets_properties is not the key of a property, or listed twice", name, k)
			}
			keys[k] = true
		}
		seen[name] = true
	}
	return nil
}

// ContentPolicies lists the content policies of the usable plugins whose
// grant content.inspect was confirmed; the policies of the others are
// never asked and get no content.
func (m *Manager) ContentPolicies() []ContentPolicy {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []ContentPolicy
	for _, e := range m.entries {
		if e.info.Error != "" || e.manifest == nil || !slices.Contains(e.info.Grants, GrantContentInspect) {
			continue
		}
		for _, d := range e.manifest.GetContentPolicies() {
			out = append(out, ContentPolicy{Plugin: e.info.ID, Names: e.manifest.GetName().GetText(), Def: d})
		}
	}
	return out
}

// CheckContent asks a content policy of the plugin about a change; person
// only when the policy may see who writes (see sdkhost.Plugin.CheckContent).
func (m *Manager) CheckContent(ctx context.Context, pluginID string, req *pluginv1.CheckContentRequest, c sdkhost.Call, person bool) (*pluginv1.CheckContentResponse, error) {
	p, err := m.running(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	return p.CheckContent(ctx, req, c, person)
}
