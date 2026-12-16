package privacy

import "regexp"

// A copy of one's own data (Art. 15/20 GDPR) holds the rows that name the
// person, but never values that would let someone else sign in or act as
// the person if the copy got into the wrong hands: hashes of passwords and
// tokens, secrets of factors, links with tokens in queued e-mails,
// encrypted secrets of elements. Withheld decides that for a column; the
// copy names the columns it left out.

// withheldNameRe matches column names that hold such values in any table,
// plugins included.
var withheldNameRe = regexp.MustCompile(`(?i)(hash|secret|token|password|passwd|salt|nonce|cipher|sealed|private|_key$|^key$|code|otp|credential|seed)`)

// withheldColumns are further columns whose names do not show it, each
// with the reason.
var withheldColumns = map[string]string{
	"element_secrets.value":                 "an encrypted secret of an element",
	"mfa_enroll.state":                      "the secret of a second factor being set up",
	"mfa_pending.data":                      "the state of a sign-in in progress",
	"sessions.sso_session":                  "the session at the sign-in provider (signs out there)",
	"mail_outbox.body_text":                 "queued e-mails can hold sign-in and reset links",
	"mail_outbox.body_html":                 "queued e-mails can hold sign-in and reset links",
	"mail_outbox.body_calendar":             "queued e-mails can hold sign-in and reset links",
	"mail_outbox.attachments":               "queued e-mails can hold sign-in and reset links",
	"mail_outbox.list_unsubscribe":          "holds a link with a token",
	"key_requests.params":                   "parameters of key actions",
	"plugin_connections.access":             "the access a service gave (acts as the person there)",
	"plugin_connections.refresh":            "renews the access a service gave",
	"plugin_connections_instance.access":    "the access a service gave the wiki",
	"plugin_connections_instance.refresh":   "renews the access a service gave the wiki",
	"sdk_source_kept.answer":                "a list a plugin showed the person, sealed; it is read again on the page",
	"plugin_connection_revocations.access":  "the access of a connection that went, until it is revoked",
	"plugin_connection_revocations.refresh": "renews the access of a connection that went, until it is revoked",
}

// Withheld reports whether column of table stays out of a copy of one's
// own data.
func Withheld(table, column string) bool {
	if withheldNameRe.MatchString(column) {
		return true
	}
	_, ok := withheldColumns[table+"."+column]
	return ok
}
