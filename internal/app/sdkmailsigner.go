package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/smallstep/pkcs7"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/mail"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// The signer of outgoing e-mail from an SDK plugin (manifest mail_signer
// with the provider grant mail.sign; see internal/sdkplugins/mailsigner.go).
// The administration chooses one signer: the S/MIME plugin of the wiki
// (signature.smime, the default) or one SDK plugin (decisions of the
// project owner of 17.12.2026). The wiki builds the message itself; the
// plugin only returns a detached CMS signature over the signed part, and
// the wiki checks it before it sends anything:
//   - the signature must be valid over exactly the signed part, with one
//     signer, SHA-256 (the header says micalg=sha-256), and a certificate
//     that is valid now and names the sender address;
//   - an answer that fails these checks, no answer in time
//     (core.plugins.sdk_sign_seconds), "retry" or a chosen plugin that is
//     not usable keep the message in the outbox (tried again in 15
//     minutes): a message is never sent unsigned because signing failed;
//   - no certificate for the sender: held, or sent unsigned when the
//     administration chose so.

// maxMailSignature bounds the detached signature of a plugin (a chain of
// a few certificates).
const maxMailSignature = 64 << 10

// errSignerUnavailable keeps messages while the chosen plugin cannot sign.
var errSignerUnavailable = errors.New("the chosen mail signer is not available")

// chooseMailSigner is the choice of the signer for the mail service: an SDK
// plugin when the administration chose one, otherwise the registered
// signer (signature.smime).
func (a *App) chooseMailSigner() (mail.Signer, bool) {
	choice := a.Config.Get().Plugins.MailSigner
	if choice.Plugin == "" {
		return nil, false
	}
	return &sdkMailSigner{a: a, plugin: choice.Plugin, sendUnsigned: choice.SendUnsigned}, true
}

// sdkMailSigner signs with the mail signer of one SDK plugin.
type sdkMailSigner struct {
	a            *App
	plugin       string
	sendUnsigned bool
}

// SignDetached implements mail.Signer.
func (s *sdkMailSigner) SignDetached(ctx context.Context, from string, msgID int64, content []byte) ([]byte, error) {
	a := s.a
	if a.Instance == nil || a.Instance.SDK == nil || !slices.Contains(a.Instance.SDK.MailSigners(), s.plugin) {
		return nil, fmt.Errorf("%w: %s", errSignerUnavailable, s.plugin)
	}
	tctx, cancel := context.WithTimeout(ctx, time.Duration(limits.Value(a.Config.Get(), limits.SDKSignSeconds))*time.Second)
	defer cancel()
	res, err := a.Instance.SDK.SignMail(tctx, s.plugin, &pluginv1.SignMailRequest{Content: content, From: from, MessageId: msgID})
	if err != nil {
		return nil, fmt.Errorf("the mail signer %s did not answer: %w", s.plugin, err)
	}
	switch res.GetResult() {
	case pluginv1.SignMailResponse_RESULT_SIGNED:
	case pluginv1.SignMailResponse_RESULT_NO_CERTIFICATE:
		if s.sendUnsigned {
			return nil, nil
		}
		return nil, fmt.Errorf("%w: the mail signer %s has no certificate for %s", mail.ErrHold, s.plugin, from)
	default:
		return nil, fmt.Errorf("the mail signer %s cannot sign now: %s", s.plugin, previewText(res.GetMessage(), 200))
	}
	sig := res.GetSignature()
	if err := checkMailSignature(content, sig, from, time.Now()); err != nil {
		if aerr := audit.Log(ctx, a.DB, "mail.signature_refused", "mail", msgID, nil,
			map[string]any{"plugin": s.plugin, "from": from, "reason": err.Error()}); aerr != nil {
			a.Log.Warn("audit log of a refused signature", "err", aerr)
		}
		return nil, fmt.Errorf("the signature of the mail signer %s was refused: %w", s.plugin, err)
	}
	return sig, nil
}

// checkMailSignature checks a detached signature from a plugin before the
// message goes out: valid over exactly content, one signer, SHA-256, a
// certificate valid at now that names the sender. Trust in the issuer is
// the receiver's decision, as with every S/MIME signature.
func checkMailSignature(content, sig []byte, from string, now time.Time) error {
	if len(sig) == 0 || len(sig) > maxMailSignature {
		return fmt.Errorf("no signature or one larger than %d bytes", maxMailSignature)
	}
	p7, err := pkcs7.Parse(sig)
	if err != nil {
		return fmt.Errorf("not a CMS signature: %w", err)
	}
	if len(p7.Content) > 0 {
		return errors.New("the signature is not detached")
	}
	if len(p7.Signers) != 1 {
		return fmt.Errorf("%d signers instead of one", len(p7.Signers))
	}
	if !p7.Signers[0].DigestAlgorithm.Algorithm.Equal(pkcs7.OIDDigestAlgorithmSHA256) {
		return errors.New("the digest is not SHA-256")
	}
	p7.Content = content
	if err := p7.Verify(); err != nil {
		return fmt.Errorf("the signature does not match the message: %w", err)
	}
	cert := p7.GetOnlySigner()
	if cert == nil {
		return errors.New("the certificate of the signer is missing")
	}
	if now.Before(cert.NotBefore) || now.After(cert.NotAfter) {
		return errors.New("the certificate of the signer is not valid now")
	}
	if !slices.ContainsFunc(cert.EmailAddresses, func(e string) bool { return strings.EqualFold(e, from) }) {
		return fmt.Errorf("the certificate does not name the sender %s", from)
	}
	return nil
}

// MailSignerView is the choice of the signer with the signers to choose
// from.
type MailSignerView struct {
	config.MailSignerChoice
	// Plugins are the SDK plugins that can sign (with mail.sign confirmed).
	Plugins []string `json:"plugins"`
	// Available: the chosen plugin can sign now (false: e-mail is held).
	Available bool `json:"available"`
}

// MailSigner returns the choice of the signer of outgoing e-mail.
func (a *App) MailSigner() *MailSignerView {
	v := &MailSignerView{MailSignerChoice: a.Config.Get().Plugins.MailSigner, Plugins: []string{}, Available: true}
	if a.Instance != nil && a.Instance.SDK != nil {
		if p := a.Instance.SDK.MailSigners(); p != nil {
			v.Plugins = p
		}
	}
	if v.Plugin != "" {
		v.Available = slices.Contains(v.Plugins, v.Plugin)
	}
	return v
}

// SetMailSigner stores the choice of the signer of outgoing e-mail: an SDK
// plugin that can sign, or none (signature.smime).
func (a *App) SetMailSigner(ctx context.Context, in config.MailSignerChoice) (*MailSignerView, error) {
	in.Plugin = strings.TrimSpace(in.Plugin)
	if in.Plugin != "" && !slices.Contains(a.MailSigner().Plugins, in.Plugin) {
		return nil, apperr.BadRequest("the plugin %s cannot sign e-mail (mail_signer with the grant mail.sign confirmed)", in.Plugin)
	}
	before := a.Config.Get().Plugins.MailSigner
	if err := a.Instance.Config.Base().Update(func(c *config.Config) error {
		c.Plugins.MailSigner = in
		return nil
	}); err != nil {
		return nil, err
	}
	if err := audit.Log(ctx, a.DB, "mail.signer", "mail", 0, before, in); err != nil {
		return nil, err
	}
	return a.MailSigner(), nil
}
