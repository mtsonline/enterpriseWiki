package server

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/config"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/keys"
	"github.com/mtsonline/enterprisewiki/internal/version"
)

// routesKeys: the inventory of keys, certificates and secrets with the
// quantum traffic light (internal/keys). Facts only, never a secret part;
// permission core.keys.view (by default administrators only).
func (s *Server) routesKeys() {
	// GET /api/v1/admin/keys → {items, lights: {green, yellow, red}}
	// action: core.keys.list
	s.handle("GET /api/v1/admin/keys", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		items, err := s.app.Keys.Inventory(r.Context())
		if err != nil {
			return nil, err
		}
		lights := map[keys.Light]int{keys.Green: 0, keys.Yellow: 0, keys.Red: 0}
		for _, it := range items {
			if it.Light != "" {
				lights[it.Light]++
			}
		}
		return map[string]any{"items": items, "lights": lights}, nil
	})
	// GET /api/v1/admin/keys/cbom → the inventory as a CBOM (CycloneDX 1.7,
	// facts only, never a secret), for the tools of an organisation
	// action: core.keys.cbom
	s.handle("GET /api/v1/admin/keys/cbom", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		items, err := s.app.Keys.Inventory(r.Context())
		if err != nil {
			return nil, err
		}
		return keys.BuildCBOM(items, s.app.Config.Get().UI.SiteName, version.Version, time.Now()), nil
	})
	// GET /api/v1/admin/keys/log?before=SEQ&limit=N: the key log, newest first
	// action: core.keys.log
	s.handle("GET /api/v1/admin/keys/log", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		return keys.LogPage(r.Context(), s.app.DB, before, limit)
	})
	// GET /api/v1/admin/keys/log/verify: checks the chain and the sealed checkpoints
	// action: core.keys.log.verify
	s.handle("GET /api/v1/admin/keys/log/verify", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		check, err := keys.VerifyLog(r.Context(), s.app.DB)
		if err != nil {
			return nil, err
		}
		pool, err := s.app.TSAPool(r.Context())
		if err != nil {
			return nil, err
		}
		node, err := s.app.BitcoinSource(r.Context())
		if err != nil {
			return nil, err
		}
		store, err := s.app.S3Lock(r.Context())
		if err != nil {
			return nil, err
		}
		anchors, err := keys.VerifyAnchors(r.Context(), s.app.DB, keys.AnchorCheckers{TSA: pool, Node: node, S3: store})
		if err != nil {
			return nil, err
		}
		return struct {
			keys.LogCheck
			Anchors keys.AnchorCheck `json:"anchors"`
		}{check, anchors}, nil
	})
	// GET /api/v1/admin/keys/log/anchor: the time-stamping authority and
	// the OpenTimestamps settings of the key log, and how many checkpoints
	// are anchored
	// action: core.keys.log.anchor.status
	s.handle("GET /api/v1/admin/keys/log/anchor", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		return s.anchorView(r)
	})
	// PUT /api/v1/admin/keys/log/anchor {tsa_url}: sets the authority (empty:
	// none); only the digest of each checkpoint is sent to it
	// action: core.keys.log.anchor.set
	s.handle("PUT /api/v1/admin/keys/log/anchor", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		var in struct {
			URL string `json:"tsa_url"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		in.URL = strings.TrimSpace(in.URL)
		if in.URL != "" {
			u, err := url.Parse(in.URL)
			if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.Fragment != "" || len(in.URL) > 500 {
				return nil, apperr.BadRequest("the address of the time-stamping authority must be an http(s) address")
			}
		}
		before := s.app.Config.Get().KeyLog.TSA
		if err := s.app.Config.Update(func(c *config.Config) error {
			c.KeyLog.TSA = in.URL
			return nil
		}); err != nil {
			return nil, err
		}
		_ = audit.Log(r.Context(), s.app.DB, "keys.log.anchor", "settings", 0, nil, map[string]string{"before": before, "after": in.URL})
		return s.anchorView(r)
	})
	// PUT /api/v1/admin/keys/log/anchor/s3 {endpoint, region, bucket, prefix,
	// access_key_id, secret_access_key, retain_days}: sets the storage with
	// object lock that takes a locked copy of every checkpoint (no endpoint:
	// off); the secret "********" keeps the one set
	// action: core.keys.log.anchor.s3.set
	s.handle("PUT /api/v1/admin/keys/log/anchor/s3", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		var in config.KeyLogS3Lock
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		for _, f := range []*string{&in.Endpoint, &in.Region, &in.Bucket, &in.Prefix, &in.AccessKeyID} {
			*f = strings.TrimSpace(*f)
		}
		in.Endpoint = strings.TrimSuffix(in.Endpoint, "/")
		before := s.app.Config.Get().KeyLog.S3Lock
		if in.SecretAccessKey == secretMask {
			in.SecretAccessKey = before.SecretAccessKey
		}
		if in.Endpoint == "" {
			in = config.KeyLogS3Lock{} // off: nothing kept
		}
		if err := s3SettingsError(config.ValidateKeyLogS3Lock(in)); err != nil {
			return nil, err
		}
		if err := s.app.Config.Update(func(c *config.Config) error {
			c.KeyLog.S3Lock = in
			return nil
		}); err != nil {
			return nil, err
		}
		shown := func(o config.KeyLogS3Lock) map[string]any {
			return map[string]any{"endpoint": o.Endpoint, "region": o.Region, "bucket": o.Bucket, "prefix": o.Prefix,
				"access_key_id": o.AccessKeyID, "secret_set": o.SecretAccessKey != "", "retain_days": o.Days()}
		}
		_ = audit.Log(r.Context(), s.app.DB, "keys.log.anchor.s3", "settings", 0, nil, map[string]any{"before": shown(before), "after": shown(in)})
		return s.anchorView(r)
	})
	// PUT /api/v1/admin/keys/log/anchor/ots {calendars, explorers,
	// bitcoin_rpc, bitcoin_rpc_user, bitcoin_rpc_password, bitcoin_chain}:
	// sets the OpenTimestamps calendars and what the proofs are checked
	// against, block explorers and/or an own Bitcoin node (no calendars:
	// off); the password "********" keeps the one set
	// action: core.keys.log.anchor.ots.set
	s.handle("PUT /api/v1/admin/keys/log/anchor/ots", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		var in config.KeyLogOTS
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		in.BitcoinRPC = strings.TrimSpace(in.BitcoinRPC)
		in.BitcoinUser = strings.TrimSpace(in.BitcoinUser)
		in.BitcoinChain = strings.TrimSpace(in.BitcoinChain)
		in.Calendars = trimmedList(in.Calendars)
		in.Explorers = trimmedList(in.Explorers)
		before := s.app.Config.Get().KeyLog.OTS
		if in.BitcoinPassword == secretMask {
			in.BitcoinPassword = before.BitcoinPassword
		}
		if err := otsSettingsError(config.ValidateKeyLogOTS(in)); err != nil {
			return nil, err
		}
		if err := s.app.Config.Update(func(c *config.Config) error {
			c.KeyLog.OTS = in
			return nil
		}); err != nil {
			return nil, err
		}
		shown := func(o config.KeyLogOTS) map[string]any {
			return map[string]any{"calendars": o.Calendars, "explorers": o.Explorers, "bitcoin_rpc": o.BitcoinRPC, "bitcoin_rpc_user": o.BitcoinUser,
				"bitcoin_rpc_password_set": o.BitcoinPassword != "", "bitcoin_chain": o.Chain()}
		}
		_ = audit.Log(r.Context(), s.app.DB, "keys.log.anchor.ots", "settings", 0, nil, map[string]any{"before": shown(before), "after": shown(in)})
		return s.anchorView(r)
	})
	// POST /api/v1/admin/keys/log/anchor/run: seals the newest entries in a
	// checkpoint and asks for the missing time stamps now (otherwise hourly)
	// action: core.keys.log.anchor.run
	s.handle("POST /api/v1/admin/keys/log/anchor/run", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		kl := s.app.Config.Get().KeyLog
		if kl.TSA == "" && !kl.OTS.Enabled() && !kl.S3Lock.Enabled() {
			return nil, apperr.BadRequest("no time-stamping authority, no OpenTimestamps calendar and no storage with object lock is set")
		}
		if err := s.app.CheckpointKeyLogNow(r.Context()); err != nil {
			return nil, err
		}
		runErr := s.app.AnchorKeyLog(r.Context())
		v, err := s.anchorView(r)
		if err != nil {
			return nil, err
		}
		if runErr != nil && v.LastError == "" && v.OTS.LastError == "" && v.S3.LastError == "" {
			v.LastError = runErr.Error()
		}
		return v, nil
	})
	s.routesKeyRequests()
}

// anchorView is the state of the anchors of the key log: the time-stamping
// authority with its counts, and the OpenTimestamps settings (the password
// of the node only as set or not) with theirs.
type anchorView struct {
	keys.AnchorStatus
	OTS otsView `json:"ots"`
	S3  s3View  `json:"s3"`
}

type s3View struct {
	Endpoint    string `json:"endpoint"`
	Region      string `json:"region"`
	Bucket      string `json:"bucket"`
	Prefix      string `json:"prefix"`
	AccessKeyID string `json:"access_key_id"`
	SecretSet   bool   `json:"secret_set"`
	RetainDays  int    `json:"retain_days"`
	keys.S3Status
}

type otsView struct {
	Calendars   []string `json:"calendars"`
	Explorers   []string `json:"explorers"`
	BitcoinRPC  string   `json:"bitcoin_rpc"`
	BitcoinUser string   `json:"bitcoin_rpc_user"`
	PasswordSet bool     `json:"bitcoin_rpc_password_set"`
	Chain       string   `json:"bitcoin_chain"`
	keys.OTSStatus
}

func (s *Server) anchorView(r *http.Request) (anchorView, error) {
	kl := s.app.Config.Get().KeyLog
	st, err := keys.GetAnchorStatus(r.Context(), s.app.DB, kl.TSA)
	if err != nil {
		return anchorView{}, err
	}
	o, err := keys.GetOTSStatus(r.Context(), s.app.DB, kl.OTS.Enabled())
	if err != nil {
		return anchorView{}, err
	}
	cals := kl.OTS.Calendars
	if cals == nil {
		cals = []string{}
	}
	s3, err := keys.GetS3Status(r.Context(), s.app.DB, kl.S3Lock.Enabled())
	if err != nil {
		return anchorView{}, err
	}
	sl := kl.S3Lock
	exps := kl.OTS.Explorers
	if exps == nil {
		exps = []string{}
	}
	return anchorView{AnchorStatus: st, OTS: otsView{Calendars: cals, Explorers: exps, BitcoinRPC: kl.OTS.BitcoinRPC, BitcoinUser: kl.OTS.BitcoinUser,
		PasswordSet: kl.OTS.BitcoinPassword != "", Chain: kl.OTS.Chain(), OTSStatus: o},
		S3: s3View{Endpoint: sl.Endpoint, Region: sl.Region, Bucket: sl.Bucket, Prefix: sl.Prefix, AccessKeyID: sl.AccessKeyID,
			SecretSet: sl.SecretAccessKey != "", RetainDays: sl.Days(), S3Status: s3}}, nil
}

// otsSettingsError gives the error of the OpenTimestamps settings as a
// message in the user's language.
func otsSettingsError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, config.ErrOTSAddress):
		return apperr.BadRequest("calendars, explorers and the Bitcoin node need http(s) addresses without access data, query or closing slash")
	case errors.Is(err, config.ErrOTSCalendars):
		return apperr.BadRequest("at most 8 calendars and 8 explorers, each once")
	case errors.Is(err, config.ErrOTSNodeHTTPS):
		return apperr.BadRequest("the Bitcoin node and the explorers need https unless they run on the same computer")
	case errors.Is(err, config.ErrOTSNeedsNode):
		return apperr.BadRequest("the calendars need a Bitcoin node or an explorer to check the proofs")
	case errors.Is(err, config.ErrOTSAccess):
		return apperr.BadRequest("the access data of the Bitcoin node is too long")
	case errors.Is(err, config.ErrOTSChain):
		return apperr.BadRequest("unknown Bitcoin chain")
	}
	return err
}

// s3SettingsError gives the error of the storage settings as a message in
// the user's language.
func s3SettingsError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, config.ErrS3Endpoint):
		return apperr.BadRequest("the storage needs an https address (http only on the same computer) without access data, query or path")
	case errors.Is(err, config.ErrS3Bucket):
		return apperr.BadRequest("invalid bucket name")
	case errors.Is(err, config.ErrS3Prefix):
		return apperr.BadRequest("the prefix may hold letters, digits, - _ . and / only, not at the start")
	case errors.Is(err, config.ErrS3Access):
		return apperr.BadRequest("the access key and the secret are needed together and must not be too long")
	case errors.Is(err, config.ErrS3Days):
		return apperr.BadRequest("the retention must be between 1 and 36500 days")
	case errors.Is(err, config.ErrS3Region):
		return apperr.BadRequest("invalid region")
	}
	return err
}

// trimmedList drops blank entries and the spaces around the others.
func trimmedList(in []string) []string {
	out := []string{}
	for _, v := range in {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}
