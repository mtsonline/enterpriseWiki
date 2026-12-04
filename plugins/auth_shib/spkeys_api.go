package auth_shib

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

// spPairView describes a key pair (facts only, never the key).
type spPairView struct {
	Algorithm   string    `json:"algorithm"`
	Fingerprint string    `json:"fingerprint"`
	Created     time.Time `json:"created,omitzero"`
	Expires     time.Time `json:"expires"`
}

func viewOf(p *spPair) *spPairView {
	if p == nil {
		return nil
	}
	return &spPairView{Algorithm: fmt.Sprintf("RSA-%d", p.key.N.BitLen()), Fingerprint: fingerprintDER(p.cert.Raw), Created: p.created, Expires: p.cert.NotAfter}
}

// spKeyRoutes: the state of the key pairs, preparing a successor and
// switching to it (permission core.settings.manage, like the settings of
// the sign-in). The worker does the same once a year on its own.
func spKeyRoutes(host *coreplugin.Host, forget func()) {
	status := func(ctx context.Context) (any, error) {
		// looking does not make a key pair (it is made with the first use of SAML)
		exists := false
		if err := host.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM plugin_shib_sp WHERE id=1)`).Scan(&exists); err != nil {
			return nil, err
		}
		if !exists {
			return map[string]any{"current": nil, "next": nil, "previous": nil}, nil
		}
		ks, err := loadSPKeys(ctx, host.DB, host.OwnKeys())
		if err != nil {
			return nil, err
		}
		return map[string]any{"current": viewOf(ks.current), "next": viewOf(ks.next), "previous": viewOf(ks.prev),
			"prepare_before_days": int(spPrepareBefore.Hours() / 24), "publish_days": int(spPublishFor.Hours() / 24)}, nil
	}
	// GET /sp-keys → {current, next, previous}
	// action: auth.shib.sp_keys
	host.Handle("GET", "/sp-keys", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := perm.Require(r.Context(), "core.settings.manage"); err != nil {
			return nil, err
		}
		return status(r.Context())
	})
	// POST /sp-keys/next prepares a successor (published in the metadata)
	// action: auth.shib.sp_prepare
	host.Handle("POST", "/sp-keys/next", func(w http.ResponseWriter, r *http.Request) (any, error) {
		ctx := r.Context()
		if err := perm.Require(ctx, "core.settings.manage"); err != nil {
			return nil, err
		}
		// the first pair is made if there is none yet, then its successor
		if _, err := loadSPKeys(ctx, host.DB, host.OwnKeys()); err != nil {
			return nil, err
		}
		if err := prepareSPKey(ctx, host.DB, host.OwnKeys(), time.Now()); err != nil {
			return nil, err
		}
		forget()
		v, err := status(ctx)
		return h.Created{V: v}, err
	})
	// POST /sp-keys/switch makes the prepared successor the current pair
	// action: auth.shib.sp_switch
	host.Handle("POST", "/sp-keys/switch", func(w http.ResponseWriter, r *http.Request) (any, error) {
		ctx := r.Context()
		if err := perm.Require(ctx, "core.settings.manage"); err != nil {
			return nil, err
		}
		if err := switchSPKey(ctx, host.DB, host.OwnKeys()); err != nil {
			return nil, err
		}
		forget()
		return status(ctx)
	})
	host.RegisterWorker("sp-keys", 6*time.Hour, func(ctx context.Context) error {
		if err := renewSPKeys(ctx, host.DB, host.OwnKeys(), time.Now()); err != nil {
			return err
		}
		forget()
		return nil
	})
}
