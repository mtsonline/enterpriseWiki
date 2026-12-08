package server

// The packages of SDK plugins (.ewp, sdk/pkg): an administrator can read
// one as the wiki will before installing it. Nothing is stored or
// started here.

import (
	"errors"
	"mime"
	"mime/multipart"
	"net/http"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/app"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	"github.com/mtsonline/enterprisewiki/sdk/manifest"
	"github.com/mtsonline/enterprisewiki/sdk/pkg"
)

func init() {
	// a package is streamed through the reader with its own limits
	limits.RouteBody("POST /api/v1/admin/plugins/sdk/package/inspect", limits.SDKPackageMB)
}

// packageFile is one file of a package in the answer.
type packageFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// packageGrant is a grant the plugin asks for, with its reason per language.
type packageGrant struct {
	Key    string            `json:"key"`
	Reason map[string]string `json:"reason"`
}

// packageView is what an administrator sees of a package.
type packageView struct {
	ID          string            `json:"id"`
	Version     string            `json:"version"`
	Name        map[string]string `json:"name"`
	Description map[string]string `json:"description"`
	License     string            `json:"license"`
	Programs    map[string]string `json:"programs"`
	Database    bool              `json:"database"`
	Grants      []packageGrant    `json:"grants"`
	Events      []string          `json:"events"`
	Permissions []string          `json:"permissions"`
	Files       []packageFile     `json:"files"`
	// Signature is the level of trust and who signed (an unsigned package
	// runs only in the development mode).
	Signature pkg.Verdict `json:"signature"`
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
		c := s.app.Config.Get()
		lim := pkg.Limits{Files: int(limits.Value(c, limits.SDKPackageFiles)), // #nosec G115 -- bounded limit
			FileBytes: limits.Bytes(c, limits.SDKPackageFileMB), Bytes: limits.Bytes(c, limits.SDKPackageMB)}
		part, err := packagePart(r)
		if err != nil {
			return nil, err
		}
		defer part.Close()
		p, err := pkg.Read(part, lim, nil)
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				return nil, apperr.TooLarge("the package is larger than the limit core.plugins.sdk_package_mb")
			}
			return nil, apperr.BadRequest("%s", err.Error())
		}
		mf, err := manifest.Load(p.Manifest)
		if err != nil {
			return nil, apperr.BadRequest("%s", err.Error())
		}
		if err := p.CheckID(mf.GetId()); err != nil {
			return nil, apperr.BadRequest("%s", err.Error())
		}
		// a signature that does not hold refuses the package, as installing will
		trust, err := sdkplugins.PackageTrust(r.Context(), s.app.DB, time.Now())
		if err != nil {
			return nil, err
		}
		verdict, err := p.Verify(mf.GetId(), mf.GetVersion(), trust)
		if err != nil {
			return nil, apperr.BadRequest("%s", err.Error())
		}
		v := packageView{ID: mf.GetId(), Version: mf.GetVersion(), Name: texts(mf.GetName().GetText()), Description: texts(mf.GetDescription().GetText()),
			License: mf.GetLicense(), Programs: p.Programs(), Database: mf.GetDatabase(), Grants: []packageGrant{}, Events: []string{},
			Permissions: []string{}, Files: []packageFile{}, Signature: verdict}
		for _, g := range mf.GetGrants() {
			v.Grants = append(v.Grants, packageGrant{Key: g.GetKey(), Reason: texts(g.GetReason().GetText())})
		}
		for _, ev := range mf.GetEvents() {
			v.Events = append(v.Events, ev.GetType())
		}
		for _, d := range mf.GetPermissions() {
			v.Permissions = append(v.Permissions, d.GetKey())
		}
		v.Files = append(v.Files, packageFile{Path: pkg.ManifestSums, Size: int64(len(p.SumsFile))})
		if p.SigFile != nil {
			v.Files = append(v.Files, packageFile{Path: pkg.ManifestSig, Size: int64(len(p.SigFile))})
		}
		for _, path := range p.Paths() {
			v.Files = append(v.Files, packageFile{Path: path, Size: p.Sizes[path], SHA256: p.Sums[path]})
		}
		return v, nil
	})
}

// packagePart returns the file field "package" of a multipart/form-data
// request, streamed (nothing is buffered on disk). It must be the only
// part: anything else is refused rather than ignored.
func packagePart(r *http.Request) (*multipart.Part, error) {
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "multipart/form-data" {
		return nil, apperr.BadRequest("send the package as the file field \"package\" of multipart/form-data")
	}
	mr, err := r.MultipartReader()
	if err != nil {
		return nil, apperr.BadRequest("send the package as the file field \"package\" of multipart/form-data")
	}
	part, err := mr.NextPart()
	if err != nil || part.FormName() != "package" || part.FileName() == "" {
		return nil, apperr.BadRequest("send the package as the file field \"package\" of multipart/form-data")
	}
	return part, nil
}

// texts is a text per language, never null in the answer.
func texts(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}
