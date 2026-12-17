package sdkplugins

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// E-mail to SDK plugins (manifest: inbound_mail, serves InboundMail;
// plan-sdk-eingehende-mail-technik.md). The wiki reads one mailbox via
// IMAP (mail.inbound); a plugin declares sub-addresses of it
// ("example.hello+{page}" for wiki+example.hello+42@example.com). The
// address starts with the plugin id, so two plugins never share one
// (rule of the namespaces). A plugin needs the grant mail.inbound, and
// every address needs the approval of the administration (plugin
// options); the wiki checks the mail and the sender before it hands it
// over (internal/app/sdkinboundmail.go).

// ServesInboundMail is the extension service of e-mail to plugins.
const ServesInboundMail = "InboundMail"

// GrantMailInbound is the grant of a plugin that receives e-mail.
const GrantMailInbound = "mail.inbound"

const (
	maxInboundMail     = 10
	maxAddressSegments = 5
)

var (
	// addressLiteral is a fixed segment of an address after the plugin id.
	addressLiteral = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)
	// addressPlaceholder is a segment the sender fills in ({page}).
	addressPlaceholder = regexp.MustCompile(`^\{[a-z][a-z0-9_]{0,31}\}$`)
	// addressValue is what may stand for a placeholder in a real address.
	addressValue = regexp.MustCompile(`^[a-z0-9_-]{1,64}$`)
)

// checkInboundMail: inbound_mail needs serves InboundMail and the other
// way round, the grant mail.inbound, and per entry an address that starts
// with the plugin id, an English label and a size of at least 0. Two
// addresses of the plugin may not match the same address.
func checkInboundMail(mf *pluginv1.Manifest) error {
	defs := mf.GetInboundMail()
	serves := slices.Contains(mf.GetServes(), ServesInboundMail)
	switch {
	case len(defs) > 0 && !serves:
		return fmt.Errorf("inbound_mail needs serves: [%s]", ServesInboundMail)
	case serves && len(defs) == 0:
		return fmt.Errorf("serves %s needs inbound_mail", ServesInboundMail)
	case len(defs) == 0:
		return nil
	case len(defs) > maxInboundMail:
		return fmt.Errorf("at most %d inbound_mail addresses", maxInboundMail)
	case !asksGrant(mf, GrantMailInbound):
		return fmt.Errorf("inbound_mail needs the grant %s (the plugin receives e-mail from outside)", GrantMailInbound)
	}
	var seen [][]string
	for _, d := range defs {
		segs, err := addressSegments(mf.GetId(), d.GetAddress())
		switch {
		case err != nil:
			return fmt.Errorf("inbound_mail %q: %w", d.GetAddress(), err)
		case d.GetLabel().GetText()["en"] == "":
			return fmt.Errorf("inbound_mail %s: a label in English is required", d.GetAddress())
		case d.GetMaxKb() < 0:
			return fmt.Errorf("inbound_mail %s: max_kb may not be negative", d.GetAddress())
		}
		for _, o := range seen {
			if segmentsOverlap(o, segs) {
				return fmt.Errorf("inbound_mail %s: matches the same addresses as another one", d.GetAddress())
			}
		}
		seen = append(seen, segs)
	}
	return nil
}

// addressSegments splits an address of the manifest at "+" and checks it:
// the plugin id first, then fixed segments or placeholders.
func addressSegments(pluginID, address string) ([]string, error) {
	segs := strings.Split(address, "+")
	if segs[0] != pluginID {
		return nil, fmt.Errorf("the address must start with the plugin id %q", pluginID)
	}
	if len(segs) > maxAddressSegments {
		return nil, fmt.Errorf("at most %d parts separated by +", maxAddressSegments)
	}
	names := map[string]bool{}
	for _, s := range segs[1:] {
		switch {
		case addressPlaceholder.MatchString(s):
			if names[s] {
				return nil, fmt.Errorf("the placeholder %s stands twice", s)
			}
			names[s] = true
		case !addressLiteral.MatchString(s):
			return nil, fmt.Errorf("%q is neither a placeholder {name} nor of lower-case letters, digits, - and _", s)
		}
	}
	return segs, nil
}

// segmentsOverlap reports whether one address could match both lists of
// segments.
func segmentsOverlap(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] && !addressPlaceholder.MatchString(a[i]) && !addressPlaceholder.MatchString(b[i]) {
			return false
		}
	}
	return true
}

// MatchAddress reports whether the sub-address (the part after the first
// "+" of the mailbox, lower case) fits the address of the manifest, and
// the values of its placeholders.
func MatchAddress(pluginID, address, sub string) (map[string]string, bool) {
	segs, err := addressSegments(pluginID, address)
	if err != nil {
		return nil, false
	}
	// the plugin id may contain no "+", so it is the first part as well
	parts := strings.Split(sub, "+")
	if len(parts) != len(segs) || parts[0] != segs[0] {
		return nil, false
	}
	values := map[string]string{}
	for i := 1; i < len(segs); i++ {
		if addressPlaceholder.MatchString(segs[i]) {
			if !addressValue.MatchString(parts[i]) {
				return nil, false
			}
			values[strings.Trim(segs[i], "{}")] = parts[i]
		} else if parts[i] != segs[i] {
			return nil, false
		}
	}
	return values, true
}

// MailAddressInfo is an address of a plugin for e-mail, for the
// administration.
type MailAddressInfo struct {
	Address string            `json:"address"`
	Labels  map[string]string `json:"labels"`
	MaxKB   int64             `json:"max_kb"`
}

// MailAddress is an address of a plugin that receives e-mail.
type MailAddress struct {
	Plugin string
	Def    *pluginv1.InboundMailDef
}

// MailAddresses lists the addresses of the usable plugins with the grant
// mail.inbound confirmed (by plugin id and address, so the order is
// stable). Whether the administration approved an address is a setting of
// the plugin; the caller checks it.
func (m *Manager) MailAddresses() []MailAddress {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []MailAddress
	for _, e := range m.entries {
		if e.info.Error != "" || e.manifest == nil || !slices.Contains(e.info.Grants, GrantMailInbound) {
			continue
		}
		for _, d := range e.manifest.GetInboundMail() {
			out = append(out, MailAddress{Plugin: e.info.ID, Def: d})
		}
	}
	slices.SortFunc(out, func(a, b MailAddress) int {
		return strings.Compare(a.Plugin+"\x00"+a.Def.GetAddress(), b.Plugin+"\x00"+b.Def.GetAddress())
	})
	return out
}

// ReceiveMail hands an e-mail to a plugin, starting it if needed; with c
// the plugin may act for that person (see sdkhost.Plugin.ReceiveMail).
func (m *Manager) ReceiveMail(ctx context.Context, pluginID string, req *pluginv1.ReceiveMailRequest, c *sdkhost.Call) (*pluginv1.ReceiveMailResponse, error) {
	p, err := m.running(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	return p.ReceiveMail(ctx, req, c)
}
