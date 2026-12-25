package server

// The packages of SDK plugins (.ewp, sdk/pkg): an administrator reads one
// as the wiki will before installing it, hands it in for installation
// (it then waits for a decision, plan P5c), and refuses one. The checks
// are in internal/app (sdkpackages.go).

import (
	"io"
	"mime"
	"mime/multipart"
	"net/http"

	"github.com/mtsonline/enterprisewiki/internal/app"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
)

func init() {
	// a package is streamed through the reader with its own limits
	limits.RouteBody("POST /api/v1/admin/plugins/sdk/package/inspect", limits.SDKPackageMB)
	limits.RouteBody("POST /api/v1/admin/plugins/sdk/packages", limits.SDKPackageMB)
	limits.RouteBody("POST /api/v1/admin/plugins/sdk/revocations", limits.RequestImportMB)
}

func (s *Server) routesSDKPackages() {
	// action: core.plugins.sdk.keys.list (the keys the wiki trusts for packages; changed through requests of the action core.plugins.sdk.keys)
	s.handle("GET /api/v1/admin/plugins/sdk/keys", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		ks, err := sdkplugins.PackageKeys(r.Context(), s.app.DB)
		if err != nil {
			return nil, err
		}
		official := []string{}
		for _, k := range sdkplugins.OfficialPackageKeys {
			official = append(official, k.ID())
		}
		if ks == nil {
			ks = []sdkplugins.PackageKey{}
		}
		return map[string]any{"action": app.ActionSDKPackageKeys, "keys": ks, "official": official}, nil
	})
	// action: core.plugins.sdk.package.inspect (read a package as the wiki will, before installing it)
	s.handle("POST /api/v1/admin/plugins/sdk/package/inspect", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		part, err := packagePart(r)
		if err != nil {
			return nil, err
		}
		defer part.Close()
		return s.app.ReadSDKPackage(r.Context(), part)
	})
	// action: core.plugins.sdk.packages.list (packages handed in for installation: waiting and refused)
	s.handle("GET /api/v1/admin/plugins/sdk/packages", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		ps, err := s.app.SDKPackages(r.Context())
		if err != nil {
			return nil, err
		}
		return map[string]any{"packages": ps}, nil
	})
	// action: core.plugins.sdk.revocations.list (the revocation list of the project the wiki has)
	s.handle("GET /api/v1/admin/plugins/sdk/revocations", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		return s.app.SDKRevocationList(r.Context())
	})
	// action: core.plugins.sdk.revocations.take (take a newer revocation list signed by the project; revoked plugins are switched off)
	s.handle("POST /api/v1/admin/plugins/sdk/revocations", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		part, err := filePart(r, "list")
		if err != nil {
			return nil, err
		}
		defer part.Close()
		data, err := io.ReadAll(io.LimitReader(part, 4<<20+1))
		if err != nil {
			return nil, err
		}
		return s.app.TakeSDKRevocations(r.Context(), data)
	})
	// action: core.plugins.sdk.packages.submit (hand in a package; it waits for an administrator's decision)
	s.handle("POST /api/v1/admin/plugins/sdk/packages", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		part, err := packagePart(r)
		if err != nil {
			return nil, err
		}
		defer part.Close()
		by := identity.From(r.Context()).ID()
		p, err := s.app.SubmitSDKPackage(r.Context(), part, "upload", optionalID(by))
		if err != nil {
			return nil, err
		}
		_ = audit.Log(r.Context(), s.app.DB, "plugin.sdk.package.submit", "sdk_package", p.ID, nil,
			map[string]any{"plugin": p.PluginID, "version": p.Version, "sha256": p.SHA256, "level": p.Level})
		return h.Created{V: p}, nil
	})
	// action: core.plugins.sdk.packages.refuse (refuse a waiting package, with a reason)
	s.handle("POST /api/v1/admin/plugins/sdk/packages/{id}/refuse", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		id, err := pathID(r)
		if err != nil {
			return nil, err
		}
		var in struct {
			Reason string `json:"reason"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		p, err := s.app.RefuseSDKPackage(r.Context(), id, in.Reason, optionalID(identity.From(r.Context()).ID()))
		if err != nil {
			return nil, err
		}
		_ = audit.Log(r.Context(), s.app.DB, "plugin.sdk.package.refuse", "sdk_package", p.ID, nil,
			map[string]any{"plugin": p.PluginID, "version": p.Version, "sha256": p.SHA256, "reason": p.Reason})
		return p, nil
	})
	// action: core.plugins.sdk.packages.install (critical: install a waiting package with the confirmed grants and targets; needs a recent sign-in)
	s.handle("POST /api/v1/admin/plugins/sdk/packages/{id}/install", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		if err := requireRecentSignIn(r); err != nil {
			return nil, err
		}
		id, err := pathID(r)
		if err != nil {
			return nil, err
		}
		var in app.SDKInstallInput
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		p, err := s.app.InstallSDKPackage(r.Context(), id, in, optionalID(identity.From(r.Context()).ID()))
		if err != nil {
			return nil, err
		}
		_ = audit.Log(r.Context(), s.app.DB, "plugin.sdk.package.install", "sdk_package", p.ID, nil,
			map[string]any{"plugin": p.PluginID, "version": p.Version, "sha256": p.SHA256, "level": p.Level, "state": p.State,
				"grants": p.Grants, "net": p.Net, "allow_internal": p.AllowInternal, "error": p.Error})
		return p, nil
	})
	// action: core.plugins.sdk.packages.verify (check the plugin of a package: its examples on the API and the command line, against a wiki of their own)
	s.handle("POST /api/v1/admin/plugins/sdk/packages/{id}/verify", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		id, err := pathID(r)
		if err != nil {
			return nil, err
		}
		var in struct {
			Grants []string `json:"grants"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		res, err := s.app.VerifySDKPackage(r.Context(), id, in.Grants)
		if err != nil {
			return nil, err
		}
		_ = audit.Log(r.Context(), s.app.DB, "plugin.sdk.package.verify", "sdk_package", id, nil,
			map[string]any{"passed": res.Passed, "checks": len(res.Checks), "grants": in.Grants})
		return res, nil
	})
	// action: core.plugins.sdk.packages.disable (switch an installed plugin off; its data stays)
	s.handle("POST /api/v1/admin/plugins/sdk/packages/{id}/disable", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return s.setSDKPackageActive(r, false)
	})
	// action: core.plugins.sdk.packages.enable (critical: switch an installed plugin on again; needs a recent sign-in)
	s.handle("POST /api/v1/admin/plugins/sdk/packages/{id}/enable", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireRecentSignIn(r); err != nil {
			return nil, err
		}
		return s.setSDKPackageActive(r, true)
	})
	// action: core.plugins.sdk.packages.rollback (critical: go back from an installed plugin to its previous version; needs a recent sign-in)
	s.handle("POST /api/v1/admin/plugins/sdk/packages/{id}/rollback", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		if err := requireRecentSignIn(r); err != nil {
			return nil, err
		}
		id, err := pathID(r)
		if err != nil {
			return nil, err
		}
		p, err := s.app.RollbackSDKPackage(r.Context(), id)
		if err != nil {
			return nil, err
		}
		_ = audit.Log(r.Context(), s.app.DB, "plugin.sdk.package.rollback", "sdk_package", p.ID, nil,
			map[string]any{"plugin": p.PluginID, "version": p.Version, "from_package": id})
		return p, nil
	})
	// action: core.plugins.sdk.packages.remove (critical: remove an installed plugin; its data stays; needs a recent sign-in)
	s.handle("POST /api/v1/admin/plugins/sdk/packages/{id}/remove", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		if err := requireRecentSignIn(r); err != nil {
			return nil, err
		}
		id, err := pathID(r)
		if err != nil {
			return nil, err
		}
		p, err := s.app.RemoveSDKPackage(r.Context(), id)
		if err != nil {
			return nil, err
		}
		_ = audit.Log(r.Context(), s.app.DB, "plugin.sdk.package.remove", "sdk_package", p.ID, nil,
			map[string]any{"plugin": p.PluginID, "version": p.Version})
		return p, nil
	})
	// action: core.plugins.sdk.leftovers (what SDK plugins that are not installed left behind: database, files, settings, events)
	s.handle("GET /api/v1/admin/plugins/sdk/leftovers", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		return s.app.SDKPluginLeftovers(r.Context())
	})
	// action: core.plugins.sdk.data.delete (critical: back up and delete what a plugin that is not installed left behind; needs a recent sign-in)
	s.handle("POST /api/v1/admin/plugins/sdk/{plugin}/data/delete", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		if err := requireRecentSignIn(r); err != nil {
			return nil, err
		}
		var in struct {
			Confirm   string `json:"confirm"`
			OwnBackup bool   `json:"own_backup"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		id := r.PathValue("plugin")
		res, err := s.app.DeleteSDKPluginData(r.Context(), id, in.Confirm, in.OwnBackup)
		if err != nil {
			return nil, err
		}
		_ = audit.Log(r.Context(), s.app.DB, "plugin.sdk.data.delete", "plugin", 0, nil,
			map[string]any{"plugin": id, "backup": res.Backup, "own_backup": in.OwnBackup})
		return res, nil
	})
}

// optionalID is a user id, or nil for the command line on the server.
func optionalID(id int64) *int64 {
	if id == 0 {
		return nil
	}
	return &id
}

// packagePart returns the file field "package" of a multipart/form-data
// request, streamed (nothing is buffered on disk). It must be the only
// part: anything else is refused rather than ignored.
func packagePart(r *http.Request) (*multipart.Part, error) { return filePart(r, "package") }

// filePart is the file of the request in the field of multipart/form-data
// (the only part read).
func filePart(r *http.Request, field string) (*multipart.Part, error) {
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "multipart/form-data" {
		return nil, apperr.BadRequest("send the file as the field %q of multipart/form-data", field)
	}
	mr, err := r.MultipartReader()
	if err != nil {
		return nil, apperr.BadRequest("send the file as the field %q of multipart/form-data", field)
	}
	part, err := mr.NextPart()
	if err != nil || part.FormName() != field || part.FileName() == "" {
		return nil, apperr.BadRequest("send the file as the field %q of multipart/form-data", field)
	}
	return part, nil
}

// setSDKPackageActive switches an installed plugin off or on, with audit.
func (s *Server) setSDKPackageActive(r *http.Request, on bool) (any, error) {
	if err := requireInstance(r); err != nil {
		return nil, err
	}
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	p, err := s.app.SetSDKPackageActive(r.Context(), id, on)
	if err != nil {
		return nil, err
	}
	action := "plugin.sdk.package.disable"
	if on {
		action = "plugin.sdk.package.enable"
	}
	_ = audit.Log(r.Context(), s.app.DB, action, "sdk_package", p.ID, nil, map[string]any{"plugin": p.PluginID, "version": p.Version})
	return p, nil
}
