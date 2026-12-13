package pkg

// The revocation list (plan P5b): the project withdraws trust from plugin
// versions, whole plugins or keys (a partner's or an organization's). The
// list is signed with a key of the project and numbered: a wiki keeps the
// newest it has seen and never goes back to an older one, so a list cannot
// be replaced by an earlier one that still trusted something. A wiki
// without internet takes the list as a file; the last one it has stays in
// force.

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
)

// RevocationsFormat is the format of a revocation list.
const RevocationsFormat = "ewiki-plugin-revocations-v1"

// revocationsContext is the ML-DSA context of a revocation list.
const revocationsContext = "ewiki-plugin-revocations"

// maxRevocations bounds the entries of a list.
const maxRevocations = 10000

// Revocation withdraws trust: from versions of a plugin (no versions: all
// of them) or from a key, by its id.
type Revocation struct {
	Plugin   string   `json:"plugin,omitempty"`
	Versions []string `json:"versions,omitempty"`
	Key      string   `json:"key,omitempty"`
	Reason   string   `json:"reason"`
}

// Revocations is a signed revocation list.
type Revocations struct {
	Format  string       `json:"format"`
	Serial  int64        `json:"serial"`
	Issued  time.Time    `json:"issued"`
	By      string       `json:"by"` // the project's key that signed
	Entries []Revocation `json:"entries"`
	Sig     string       `json:"sig,omitempty"`
}

// message is what the project signs: the list without its signature, as
// JSON in the order of the fields (encoding/json writes struct fields in
// order, so the bytes are the same on every side).
func (r *Revocations) message() ([]byte, error) {
	c := *r
	c.Sig = ""
	return json.Marshal(c)
}

func (r *Revocations) check() error {
	switch {
	case r.Format != RevocationsFormat:
		return errors.New("not a revocation list of the format " + RevocationsFormat)
	case r.Serial < 1:
		return errors.New("the revocation list needs a serial number from 1")
	case r.Issued.IsZero():
		return errors.New("the revocation list needs the time it was issued")
	case len(r.Entries) > maxRevocations:
		return fmt.Errorf("the revocation list has more than %d entries", maxRevocations)
	}
	for _, e := range r.Entries {
		if (e.Plugin == "") == (e.Key == "") {
			return errors.New("an entry revokes either a plugin or a key")
		}
		if e.Plugin != "" && !reNamespace.MatchString(e.Plugin) {
			return fmt.Errorf("%q is no plugin id", e.Plugin)
		}
		if e.Key != "" && (len(e.Key) != 64 || strings.Trim(e.Key, "0123456789abcdef") != "") {
			return fmt.Errorf("%q is no key id", e.Key)
		}
		if e.Key != "" && len(e.Versions) > 0 {
			return errors.New("an entry for a key has no versions")
		}
		if e.Reason == "" || len([]rune(e.Reason)) > 500 || strings.ContainsFunc(e.Reason, unicode.IsControl) {
			return errors.New("every entry needs a reason of 1 to 500 characters on one line")
		}
	}
	return nil
}

// Revoke signs a revocation list with a key of the project.
func Revoke(project *PrivateKey, serial int64, issued time.Time, entries []Revocation) ([]byte, error) {
	r := &Revocations{Format: RevocationsFormat, Serial: serial, Issued: issued.UTC().Truncate(time.Second),
		By: project.Public().String(), Entries: entries}
	if r.Entries == nil {
		r.Entries = []Revocation{}
	}
	if err := r.check(); err != nil {
		return nil, err
	}
	msg, err := r.message()
	if err != nil {
		return nil, err
	}
	sig, err := project.sign(msg, revocationsContext)
	if err != nil {
		return nil, err
	}
	r.Sig = base64.StdEncoding.EncodeToString(sig)
	b, err := json.MarshalIndent(r, "", "  ")
	return append(b, '\n'), err
}

// ParseRevocations reads a revocation list and checks that a key of the
// project in official signed it.
func ParseRevocations(b []byte, official []PublicKey) (*Revocations, error) {
	if len(b) > 4<<20 {
		return nil, invalid("the revocation list is too large")
	}
	var r Revocations
	if err := strictJSON(b, &r); err != nil {
		return nil, invalid("the revocation list cannot be read: %v", err)
	}
	if err := r.check(); err != nil {
		return nil, invalid("%v", err)
	}
	by, err := ParsePublicKey(r.By)
	if err != nil || !slices.ContainsFunc(official, func(k PublicKey) bool { return bytes.Equal(k, by) }) {
		return nil, invalid("the revocation list is not signed with a key of the project")
	}
	msg, err := r.message()
	if err != nil {
		return nil, err
	}
	sig, err := base64.StdEncoding.Strict().DecodeString(r.Sig)
	if err != nil || !by.verify(msg, sig, revocationsContext) {
		return nil, invalid("the signature of the revocation list does not verify")
	}
	return &r, nil
}

// Reason returns the reason why the package of plugin id in version,
// signed with the keys (ids), is revoked, or "" (a wiki checks its
// installed plugins with it when it takes a new list).
func (r *Revocations) Reason(id, version string, keys ...string) string {
	return r.revoked(id, version, keys...)
}

// revoked returns the reason why the package of plugin id in version,
// signed with the keys (ids), is revoked, or "".
func (r *Revocations) revoked(id, version string, keys ...string) string {
	if r == nil {
		return ""
	}
	for _, e := range r.Entries {
		switch {
		case e.Plugin == id && (len(e.Versions) == 0 || slices.Contains(e.Versions, version)):
			return e.Reason
		case e.Key != "" && slices.Contains(keys, e.Key):
			return e.Reason
		}
	}
	return ""
}
