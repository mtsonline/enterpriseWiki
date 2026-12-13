// Package keys is the inventory of the keys, certificates and secrets of
// the wiki (concept "key management", phase K1a): the core and every plugin
// name what they hold – purpose, method, where the secret part lives, how
// it is protected, when it was made and when it expires – and each entry
// gets a quantum traffic light:
//
//   - green: safe, also against quantum computers as far as known today
//     (hybrid or post-quantum methods, AES-256, HMAC-SHA256);
//   - yellow: safe today; a signature could be forged later (Ed25519 or
//     RSA/ECDSA signatures alone, certificates of other authorities);
//   - red: act now – recorded data could be decrypted later (RSA
//     encryption), or weak already (RSA below 2048 bits, expired).
//
// The inventory only reads: it never returns a secret part, only facts
// about it. Entries without a rating (the light "") are listed for
// information, for example the passkeys of the users.
package keys

import (
	"cmp"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/x509"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// Light is the quantum traffic light of an entry.
type Light string

// The lights; "" means not rated (listed for information).
const (
	Green  Light = "green"
	Yellow Light = "yellow"
	Red    Light = "red"
)

// Stores: where the secret part of an entry lives.
const (
	StoreDatabase = "database" // in the database (sealed when Protected)
	StoreKeyFile  = "key-file" // the key file of the vault
	StoreProgram  = "program"  // built into the program (public keys)
	StoreNone     = "none"     // nothing secret (public keys, counts)
	StoreUnsealed = "unsealed" // vault in the mode plain: no key at all
	StoreConfig   = "config"   // a setting (config.yaml or of a plugin), not approved
	StoreOpenBao  = "openbao"  // the Transit engine of OpenBao or Vault
	StorePKCS11   = "pkcs11"   // an HSM through the helper ewiki-pkcs11
	StoreTPM      = "tpm"      // the key file of the vault, bound to the TPM of the server
)

// Item is one entry of the inventory.
type Item struct {
	// ID names the entry after the namespace rule: the owner, a slash and
	// a name, optionally @version (core/seal@3, auth.shib/sp).
	ID string `json:"id"`
	// Owner is "core" or the id of the plugin.
	Owner string `json:"owner"`
	// Kind: key, certificate, secrets (a column of secrets), public (public
	// keys of people, counted).
	Kind string `json:"kind"`
	// Purpose is a text key (core or plugin locales) saying what it is for.
	Purpose string `json:"purpose"`
	// Algorithm names the method, e.g. "Ed25519 + ML-DSA-65", "RSA-2048".
	Algorithm string `json:"algorithm"`
	// Store says where the secret part lives (Store… constants).
	Store string `json:"store"`
	// Protected: the secret part is encrypted by the vault (or there is
	// nothing secret to protect).
	Protected bool `json:"protected"`
	// Count of values (a column of secrets, the passkeys of the users).
	Count   *int       `json:"count,omitempty"`
	Created *time.Time `json:"created,omitempty"`
	Expires *time.Time `json:"expires,omitempty"`
	// Retired: only verifies, no longer signs.
	Retired *time.Time `json:"retired,omitempty"`
	// Renewable: core.keys.manage may renew it now (a new version signs,
	// the old one only verifies; see Registry.Renew).
	Renewable bool  `json:"renewable,omitempty"`
	Light     Light `json:"light"`
	// Advice is a text key with what to do (empty: nothing to do).
	Advice string `json:"advice,omitempty"`
}

// Source lists the entries of one owner.
type Source func(ctx context.Context) ([]Item, error)

// Renewer makes a new version of a key and retires the old one (a key of
// its owner; the registry checks the owner) inside tx: the transaction of
// the approved request that asked for it, so a renewal happens exactly once.
type Renewer func(ctx context.Context, tx pgx.Tx) error

// Registry holds the sources of one app.
type Registry struct {
	mu      sync.Mutex
	sources map[string][]Source
	renew   map[string]Renewer // by key name (owner/name)
	// actions are the critical actions that run only through an approved
	// request (approvals.go); onRequest tells about each step
	actions   map[string]Action
	onRequest RequestEvent
	bounds    func() Bounds
	trust     []TrustPurpose // purposes with a trust list (trust.go)
	// Enabled reports whether a plugin is enabled; sources of disabled
	// plugins rest (nil: all count).
	Enabled func(owner string) bool
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{sources: map[string][]Source{}, renew: map[string]Renewer{}}
}

// ErrNotRenewable: nobody registered how to renew that key.
var ErrNotRenewable = errors.New("keys: this key cannot be renewed here")

// RegisterRenewal says how the key name of owner is renewed (only names of
// the owner: a plugin never renews the keys of another).
func (r *Registry) RegisterRenewal(owner, name string, fn Renewer) error {
	if OwnerOf(name) != owner {
		return ErrNotOwner
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.renew[name] = fn
	return nil
}

// Renew renews the key name now in tx (its renewer decides how). Only an
// approved request calls it (approvals.go).
func (r *Registry) Renew(ctx context.Context, tx pgx.Tx, name string) error {
	r.mu.Lock()
	fn := r.renew[name]
	r.mu.Unlock()
	owner := OwnerOf(name)
	if fn == nil || (owner != "core" && r.Enabled != nil && !r.Enabled(owner)) {
		return ErrNotRenewable
	}
	return fn(ctx, tx)
}

// CanRenew reports whether the key name can be renewed now.
func (r *Registry) CanRenew(name string) bool {
	r.mu.Lock()
	fn := r.renew[name]
	r.mu.Unlock()
	owner := OwnerOf(name)
	return fn != nil && (owner == "core" || r.Enabled == nil || r.Enabled(owner))
}

// renewable reports whether an entry of the inventory is a current key
// that can be renewed.
func (r *Registry) renewable(it Item) bool {
	name, _, _ := strings.Cut(it.ID, "@")
	r.mu.Lock()
	defer r.mu.Unlock()
	return it.Kind == "key" && it.Retired == nil && r.renew[name] != nil
}

// Register adds a source of owner ("core" or a plugin id).
func (r *Registry) Register(owner string, src Source) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sources[owner] = append(r.sources[owner], src)
}

// Inventory collects the entries of all sources, sorted by light (red
// first), owner and id. An entry of a source must belong to it (its owner
// is set by the registry, so a plugin cannot name entries of another).
func (r *Registry) Inventory(ctx context.Context) ([]Item, error) {
	r.mu.Lock()
	all := map[string][]Source{}
	for k, v := range r.sources {
		all[k] = slices.Clone(v)
	}
	r.mu.Unlock()
	out := []Item{}
	for owner, srcs := range all {
		if owner != "core" && r.Enabled != nil && !r.Enabled(owner) {
			continue
		}
		for _, src := range srcs {
			items, err := src(ctx)
			if err != nil {
				return nil, fmt.Errorf("keys of %s: %w", owner, err)
			}
			for _, it := range items {
				// a plugin names only its own entries; the core also lists
				// the key store, whose entries carry their owner
				if owner != "core" || it.Owner == "" {
					it.Owner = owner
				}
				it.Renewable = r.renewable(it)
				out = append(out, it)
			}
		}
	}
	rank := map[Light]int{Red: 0, Yellow: 1, Green: 2, "": 3}
	slices.SortFunc(out, func(a, b Item) int {
		return cmp.Or(cmp.Compare(rank[a.Light], rank[b.Light]), cmp.Compare(a.Owner, b.Owner), cmp.Compare(a.ID, b.ID))
	})
	return out, nil
}

// Expired reports whether t lies before now.
func Expired(t *time.Time, now time.Time) bool { return t != nil && t.Before(now) }

// CertificateFacts returns the method of a certificate's key and its
// light: signatures with RSA or ECDSA alone are yellow (could be forged by
// a quantum computer later), RSA below 2048 bits and expired certificates
// red. encrypts: the key also decrypts data (RSA key transport): red,
// because recorded data could be decrypted later.
func CertificateFacts(c *x509.Certificate, encrypts bool, now time.Time) (algorithm string, light Light) {
	light = Yellow
	switch k := c.PublicKey.(type) {
	case *rsa.PublicKey:
		bits := k.N.BitLen()
		algorithm = fmt.Sprintf("RSA-%d", bits)
		if bits < 2048 || encrypts {
			light = Red
		}
	case *ecdsa.PublicKey:
		algorithm = "ECDSA " + k.Curve.Params().Name
	case ed25519.PublicKey:
		algorithm = "Ed25519"
	default:
		algorithm = c.PublicKeyAlgorithm.String()
	}
	if c.NotAfter.Before(now) {
		light = Red
	}
	return algorithm, light
}
