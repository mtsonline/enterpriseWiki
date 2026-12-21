package sdkplugins

import (
	"context"
	"fmt"
	"slices"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Mail signers of SDK plugins (manifest: mail_signer, serves MailSigner):
// a plugin signs the outgoing e-mail of the wiki with S/MIME, e.g. with a
// certificate of an outside key service. It sees every outgoing message,
// so it needs the provider grant mail.sign, which the administration
// confirms when it installs the plugin (decisions of the project owner of
// 17.12.2026). Only the signer the administration chose is called; the
// wiki builds the message and checks the detached signature the plugin
// returns before it sends anything (internal/app/sdkmailsigner.go).

// ServesMailSigner is the extension service of mail signers.
const ServesMailSigner = "MailSigner"

// GrantMailSign is the provider grant a mail signer needs.
const GrantMailSign = "mail.sign"

// checkMailSigner: mail_signer needs serves MailSigner and the grant
// mail.sign in the manifest, and the other way round.
func checkMailSigner(mf *pluginv1.Manifest) error {
	serves := slices.Contains(mf.GetServes(), ServesMailSigner)
	switch {
	case mf.GetMailSigner() && !serves:
		return fmt.Errorf("mail_signer needs serves: [%s]", ServesMailSigner)
	case serves && !mf.GetMailSigner():
		return fmt.Errorf("serves %s needs mail_signer: true", ServesMailSigner)
	case mf.GetMailSigner() && !slices.ContainsFunc(mf.GetGrants(), func(g *pluginv1.Grant) bool { return g.GetKey() == GrantMailSign }):
		return fmt.Errorf("mail_signer needs the grant %s (it receives every outgoing e-mail)", GrantMailSign)
	}
	return nil
}

// MailSigners lists the usable plugins that sign e-mail: mail_signer with
// the grant mail.sign confirmed.
func (m *Manager) MailSigners() []string {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, e := range m.entries {
		if e.info.Error != "" || e.manifest == nil || !e.manifest.GetMailSigner() || !slices.Contains(e.info.Grants, GrantMailSign) {
			continue
		}
		out = append(out, e.info.ID)
	}
	slices.Sort(out)
	return out
}

// SignMail asks the plugin for a detached signature, starting it if
// needed; the deadline of ctx applies.
func (m *Manager) SignMail(ctx context.Context, pluginID string, req *pluginv1.SignMailRequest) (*pluginv1.SignMailResponse, error) {
	p, err := m.running(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	return p.SignMail(ctx, req)
}
