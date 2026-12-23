package pkg

import (
	"encoding/base64"
	"errors"
	"strings"
	"time"
)

// KeyChange is a publisher's statement that, for one plugin, a new key
// follows the old one (decision of the project owner, 09.12.2026: an
// update from another key is refused, unless the change is signed with
// the old key). Both keys sign it: the old one hands the plugin over, the
// new one shows that its holder takes it. It travels in MANIFEST.sig of
// the packages signed with the new key. It does not make the new key
// trusted: the wiki still needs to trust it (project, endorsement or the
// organization's keys); it only lets an update signed with it replace a
// version signed with the old key.
type KeyChange struct {
	Format string `json:"format"`
	Plugin string `json:"plugin"` // the plugin id (exactly)
	Old    string `json:"old"`    // the former key
	New    string `json:"new"`    // the key that follows it
	Date   string `json:"date"`   // YYYY-MM-DD, when the publisher changed
	OldSig string `json:"old_sig"`
	NewSig string `json:"new_sig"`
}

// message is what both keys sign: every field but the signatures, one per
// line.
func (c *KeyChange) message() []byte {
	return []byte(strings.Join([]string{KeyChangeFormat, c.Plugin, c.Old, c.New, c.Date}, "\n"))
}

// check refuses a key change whose fields are not well formed.
func (c *KeyChange) check() error {
	old, err1 := ParsePublicKey(c.Old)
	nw, err2 := ParsePublicKey(c.New)
	switch {
	case c.Format != KeyChangeFormat:
		return errors.New("the key change has an unknown format")
	case !reNamespace.MatchString(c.Plugin) || !strings.Contains(c.Plugin, "."):
		return errors.New("the key change needs the id of the plugin")
	case err1 != nil || err2 != nil:
		return errors.New("the key change needs the old and the new key")
	case old.ID() == nw.ID():
		return errors.New("the key change needs two different keys")
	}
	if _, err := time.Parse(time.DateOnly, c.Date); err != nil {
		return errors.New("the key change needs its date as YYYY-MM-DD")
	}
	return nil
}

// verify checks the key change for plugin id and the signing key (its
// text form) and returns the old key.
func (c *KeyChange) verify(id, signer string) (PublicKey, error) {
	if err := c.check(); err != nil {
		return nil, invalid("%v", err)
	}
	switch {
	case c.Plugin != id:
		return nil, invalid("the key change is for the plugin %s, not %s", c.Plugin, id)
	case c.New != signer:
		return nil, invalid("the key change is for another key than the one that signed")
	}
	old, _ := ParsePublicKey(c.Old) // checked
	nw, _ := ParsePublicKey(c.New)
	oldSig, err1 := base64.StdEncoding.Strict().DecodeString(c.OldSig)
	newSig, err2 := base64.StdEncoding.Strict().DecodeString(c.NewSig)
	if err1 != nil || err2 != nil || !old.verify(c.message(), oldSig, keyChangeContext) || !nw.verify(c.message(), newSig, keyChangeContext) {
		return nil, invalid("the signatures of the key change do not verify")
	}
	return old, nil
}

// ChangeKey signs, with the old and the new key, that for the plugin id
// the new key follows the old one, on date.
func ChangeKey(old, next *PrivateKey, id string, date time.Time) (*KeyChange, error) {
	c := &KeyChange{Format: KeyChangeFormat, Plugin: id, Old: old.Public().String(), New: next.Public().String(), Date: date.UTC().Format(time.DateOnly)}
	if err := c.check(); err != nil {
		return nil, err
	}
	oldSig, err := old.sign(c.message(), keyChangeContext)
	if err != nil {
		return nil, err
	}
	newSig, err := next.sign(c.message(), keyChangeContext)
	if err != nil {
		return nil, err
	}
	c.OldSig, c.NewSig = base64.StdEncoding.EncodeToString(oldSig), base64.StdEncoding.EncodeToString(newSig)
	return c, nil
}
