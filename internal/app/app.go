// Package app wires configuration, database, services and plugins together.
package app

import (
	"context"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/feedfetch"
	"github.com/mtsonline/enterprisewiki/internal/notify"
	"log/slog"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/auth"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/db/migrations"
	"github.com/mtsonline/enterprisewiki/internal/events"
	"github.com/mtsonline/enterprisewiki/internal/i18n"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/kernel"
	"github.com/mtsonline/enterprisewiki/internal/keys"
	"github.com/mtsonline/enterprisewiki/internal/library"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/mail"
	"github.com/mtsonline/enterprisewiki/internal/media"
	"github.com/mtsonline/enterprisewiki/internal/pagecache"
	"github.com/mtsonline/enterprisewiki/internal/pgversion"
	"github.com/mtsonline/enterprisewiki/internal/privacy"
	"github.com/mtsonline/enterprisewiki/internal/secrets"
	"github.com/mtsonline/enterprisewiki/internal/signature"
	"github.com/mtsonline/enterprisewiki/internal/storage"
	"github.com/mtsonline/enterprisewiki/internal/watch"
	"github.com/mtsonline/enterprisewiki/internal/webhook"
	"github.com/mtsonline/enterprisewiki/internal/worker"
)

// App holds all services.
type App struct {
	// busy keeps the answers of calendars about busy times (sdkfreebusy.go)
	busy busyCache
	// Filters are the request filters of the plugins (for example the web
	// application firewall), checked by the server for every request.
	Filters *coreplugin.RequestFilters
	// Downloads are the listeners of the plugins for files downloaded.
	Downloads *coreplugin.Downloads
	// Analytics passes the hits of the statistics on to SDK plugins (sdkanalytics.go).
	Analytics *coreplugin.Analytics
	// Calendars passes events of a person to their calendar (sdkcalendar.go).
	Calendars *coreplugin.Calendars
	Config    *config.Store
	DB        *pgxpool.Pool
	Bus       *events.Bus
	Auth      *auth.Service
	ACL       *acl.Service
	Content   *content.Service
	I18n      *i18n.Service
	Files     *storage.Store
	Media     *media.Service
	// Library lists the files of every source for the media library.
	Library *library.Service
	Mail    *mail.Service
	Feeds   *feedfetch.Cache
	Watch   *watch.Service
	// Webhooks sends HTTP notifications about events.
	// PGVersion checks the PostgreSQL version (log, e-mails).
	PGVersion *pgversion.Notifier
	Webhooks  *webhook.Service
	// Notify stores notifications (bell) and e-mails them.
	Notify *notify.Service
	// Signatures keeps signature methods and sealed evidence.
	Signatures *signature.Service
	// Keys is the inventory of keys, certificates and secrets.
	Keys *keys.Registry
	// KeyStore holds the keys of the core and the plugins (table keys).
	KeyStore *keys.Store
	// AuditForward sends the audit log to other systems.
	AuditForward *audit.Forwarder
	Cache        *pagecache.Cache
	Workers      *worker.Registry
	// Privacy is the register of personal data (internal/privacy)
	Privacy *privacy.Registry
	Kernel  *kernel.Kernel
	Log     *slog.Logger
	// Mux receives core and plugin routes.
	Mux *http.ServeMux
	// Root is the source directory (for plugin installation / rebuilds).
	Root string
	// Site is the name of this site ("main" for the first one); Instance
	// holds the shared resources and the other sites.
	Site     string
	Instance *Instance
	// SeparateAccounts: the site has its own users, groups and roles in its
	// schema instead of the shared accounts of the instance.
	SeparateAccounts bool
	owner            bool // Close also closes the instance (opened by New)
	// hostnames served by this site (normalized)
	hostnames []string
	// stop cancels the site's background work (set by the server)
	stop func()
	// privacyDisabled: a view of a disabled site for the privacy of a
	// person (privacyView); it has only DB, register, texts and settings
	privacyDisabled bool
	// privacyFields: for such a view, the fields of the type person in
	// data of blocks, from the site that reads it (dataPersonFields)
	privacyFields []string
	// Scope identifies this app in its process: contexts of its requests
	// and jobs carry it, so process-wide registries find its instances.
	Scope identity.Scope
	// closers run when the app closes (registries forget this app)
	closersMu sync.Mutex
	closers   []func()
}

// OnClose registers fn to run when the app closes, before its database
// connections are closed.
func (a *App) OnClose(fn func()) {
	a.closersMu.Lock()
	a.closers = append(a.closers, fn)
	a.closersMu.Unlock()
}

// SetStop registers the function that stops the site's background work
// (called when the site is disabled or deleted).
func (a *App) SetStop(f func()) { a.stop = f }

// Options configures New.
type Options struct {
	ConfigPath string
	Log        *slog.Logger
	// Migrate applies pending migrations on start.
	Migrate bool
	// Site selects the site (default "main").
	Site string
	// Settings: see InstanceOptions.Settings.
	Settings map[string]any
}

// New loads the configuration, connects to the database and initializes all
// services and plugins of one site (default "main").
func New(ctx context.Context, o Options) (*App, error) {
	site := o.Site
	if site == "" {
		site = "main"
	}
	in, err := OpenInstance(ctx, InstanceOptions{ConfigPath: o.ConfigPath, Log: o.Log, Migrate: o.Migrate, Sites: []string{site}, Settings: o.Settings})
	if err != nil {
		return nil, err
	}
	a := in.Site(site)
	if a == nil {
		in.Close()
		return nil, fmt.Errorf("site %q not found or disabled", site)
	}
	a.owner = true
	return a, nil
}

// newSite initializes the services and plugins of a site.
func newSite(ctx context.Context, in *Instance, site string, migrate bool) (*App, error) {
	log := in.Log.With("site", site)
	if site == "main" {
		log = in.Log
	}
	cfg := in.Config
	if site != "main" {
		var err error
		if cfg, err = config.OpenSite(in.Config, site); err != nil {
			return nil, err
		}
		if err := cfg.AttachDB(ctx, configBackend{pool: in.Shared, scope: siteScope(site), box: in.Secrets}); err != nil {
			return nil, err
		}
		// SDK plugins with settings per site learn of this site's changes
		// (the others follow the instance settings, see Instance)
		in.SDK.SettingsChanged(context.Background(), site, cfg.Get().Settings)
		cfg.OnChange(func(c *config.Config) { in.SDK.SettingsChanged(context.Background(), site, c.Settings) })
	}
	c := cfg.Get()
	// days in the database follow the time zone of the wiki (mail.digest_timezone, else the server's)
	pool, err := db.OpenSiteInZone(ctx, c.Database.URL, c.Database.MaxConns, site, func() string { return cfg.Get().Mail.DigestTimezone })
	if err != nil {
		return nil, err
	}
	a := &App{Config: cfg, DB: pool, Log: log, Mux: http.NewServeMux(), Filters: &coreplugin.RequestFilters{}, Downloads: &coreplugin.Downloads{}, Analytics: &coreplugin.Analytics{}, Calendars: &coreplugin.Calendars{}, Root: in.Root, Site: site, Instance: in, Scope: identity.NewScope()}
	if site != "main" {
		if err := in.Shared.QueryRow(ctx, `SELECT accounts = 'separate' FROM sites WHERE name=$1`, site).Scan(&a.SeparateAccounts); err != nil {
			pool.Close()
			return nil, fmt.Errorf("site %s: %w", site, err)
		}
	}
	a.Kernel = kernel.NewSite(cfg, log, site)
	if migrate {
		if err := a.MigrateDB(ctx); err != nil {
			pool.Close()
			return nil, err
		}
	}
	// the accounts must be where the site expects them; otherwise queries
	// would silently use the accounts of another schema
	if err := a.checkAccounts(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	// limits of the audit log of this app (expert settings of the instance)
	audit.SetAppLimits(a.Scope, site, audit.Limits{
		Value: func(guest bool) int {
			if guest {
				return int(limits.Value(in.Config.Get(), limits.AuditValueGuest))
			}
			return int(limits.Value(in.Config.Get(), limits.AuditValue))
		},
		SearchDays: func() int { return int(limits.Value(in.Config.Get(), limits.AuditSearchDays)) },
	})
	a.OnClose(func() { audit.RemoveAppLimits(a.Scope) })
	a.Bus = events.NewSite(pool, c.Mode == "cluster", log, site)
	a.ACL = acl.New(pool, a.Bus, log)
	a.Auth = auth.New(pool, cfg, a.Bus, log)
	a.Auth.KeyRateMax = func() (int, int) {
		d, _ := limits.Get(limits.RateUser)
		return int(limits.Value(in.Config.Get(), limits.RateUser)), int(d.Max)
	}
	a.Auth.FeedKeysMax = func() int { return int(limits.Value(in.Config.Get(), limits.FeedKeysPerUser)) }
	a.Auth.SeparateAccounts = a.SeparateAccounts
	// the grantors of rules limit them (package acl): read them as the
	// accounts are now, in the transaction of the snapshot
	a.ACL.SetGrantorLoader(func(ctx context.Context, tx pgx.Tx, ids []int64) ([]*identity.Principal, error) {
		return a.Auth.LoadGrantorsQ(ctx, tx, ids)
	})
	// deleting a person keeps the rules they gave as they are
	a.Auth.SetGrantFreezer(a.ACL.FreezeGrants)
	a.Content = content.New(pool, a.ACL, a.Bus, cfg, log)
	// macros of SDK plugins, as they come and go (sdkmacros.go)
	a.Content.SetMacroSource(sdkMacroSource{a})
	a.Content.SetTypeSource(sdkTypeSource{a})
	// link previews stored for all readers, fetched with the connection of
	// the person who saves (linkpreviews.go)
	a.Content.SetLinkPreviewer(a.storedLinkPreview)
	// property types of SDK plugins, checked by the plugin when a value is saved
	a.Content.SetPropertyTypeSource(sdkPropertyTypes{a})
	a.Content.SetPolicySource(sdkPolicies{a})
	a.Content.SetPublishChoiceSource(sdkPublishChoices{a})
	a.Content.SetFormFieldTypeSource(sdkFormFields{a})
	a.Content.SetWorkflowExtSource(sdkWorkflow{a})
	// values of SDK plugins on elements (element_data), as they come and go
	a.Content.SetPluginKinds(func(all bool) []content.DataKind {
		if a.Instance == nil || a.Instance.SDK == nil {
			return nil
		}
		return a.Instance.SDK.ElementDataKinds(all)
	})
	// new rules only for people, groups and roles the caller may list
	a.Content.SetSubjectCheck(func(ctx context.Context, kind string, id int64) bool {
		return a.Auth.SubjectInView(ctx, kind, id) == nil
	})
	a.I18n = i18n.New(pool, cfg, a.Bus)
	a.Files = storage.New(pool, cfg)
	// every file passes the upload scanners of SDK plugins first (sdkscanner.go)
	a.Files.SetScanner(a.scanUpload)
	// previews and search text of SDK plugins (sdkpreviews.go)
	a.Files.SetOnStored(a.queuePreview)
	a.Files.SetTextOf(a.previewText)
	a.Files.AddReference("users", "profile") // profile photos
	a.Mail = mail.New(pool, cfg, log)
	// the administration may choose an SDK plugin as the signer of e-mail (sdkmailsigner.go)
	a.Mail.SetSignerChoice(a.chooseMailSigner)
	a.Mail.Secrets = in.Secrets // the key of the bounce marks
	a.Feeds = feedfetch.NewCache(pool, log, func() bool { return cfg.Get().Feeds.AllowPrivate })
	a.Feeds.Files = a.Files                     // the images of feeds (feedfetch/images.go)
	a.Files.AddReference("feed_images", "hash") // kept while a feed uses them
	a.Workers = worker.New(pool, log, func() bool { return cfg.Get().Mode == "cluster" })
	a.Workers.Site = site
	a.Workers.Scope = a.Scope
	// maintenance: background jobs wait unless they should go on
	a.Workers.Paused = func() bool { m := cfg.Get().Maintenance; return m.Active() && !m.RunJobs }
	a.Workers.Register(worker.Job{Name: "mail", Interval: 10 * time.Second, Run: func(ctx context.Context) error {
		n, err := a.Mail.Process(ctx)
		if n > 0 {
			log.Info("e-mails delivered", "recipients", n)
		}
		return err
	}})
	a.Mail.Kick = func() { time.AfterFunc(300*time.Millisecond, func() { a.Workers.Trigger("mail") }) } // after the commit
	a.registerSDKPackageJobs()
	// changes asked for in chat that nobody decided in time (chatconfirm.go)
	a.Workers.Register(worker.Job{Name: "chat.confirmations.expire", Interval: time.Minute, Run: a.ExpireChatConfirmations})
	a.Workers.Register(worker.Job{Name: "mail.bounces", Interval: 5 * time.Minute, Run: func(ctx context.Context) error {
		n, err := a.Mail.ProcessBounces(ctx)
		if n > 0 {
			log.Info("bounces processed", "failed_recipients", n)
		}
		return err
	}})
	// data of blocks for reports: kinds that are new or have a new version
	// are built from the latest revisions, in batches (content/data.go)
	a.Workers.Register(worker.Job{Name: "data.rebuild", Interval: time.Minute, Run: func(ctx context.Context) error {
		for range 50 {
			more, err := a.Content.RebuildData(ctx, 200)
			if err != nil || !more {
				return err
			}
		}
		return nil
	}})
	// warnings before keys and certificates expire (K2b), a few times a day
	a.Workers.Register(worker.Job{Name: "keys.expiry", Interval: 6 * time.Hour, Run: a.checkKeyExpiry})
	// lists from sources of SDK plugins kept for their readers: expired,
	// of plugins that are gone or whose lists are not kept any more
	// the analytics of SDK plugins: hits of the statistics (sdkanalytics.go)
	a.wireAnalytics()
	a.wireCalendars()
	a.Workers.Register(worker.Job{Name: "plugin.analytics", Interval: 30 * time.Second, Active: func() bool {
		return a.Instance != nil && a.Instance.SDK != nil && len(a.Instance.SDK.AnalyticsPlugins()) > 0
	}, Run: a.deliverAnalytics})
	// exports of pages by SDK plugins for a person (sdkexports.go)
	a.Workers.Register(worker.Job{Name: "plugin.exports", Interval: time.Minute, Active: func() bool {
		return a.Instance != nil && a.Instance.SDK != nil
	}, Run: a.RunExports})
	a.Workers.Register(worker.Job{Name: "plugin.frames.cleanup", Interval: time.Hour, Run: a.cleanFrameTokens})
	a.Workers.Register(worker.Job{Name: "plugin.inbound.cleanup", Interval: time.Hour, Run: a.cleanInboundSeen})
	// e-mail to SDK plugins: read the mailbox, then hand the mails over
	a.Workers.Register(worker.Job{Name: "plugin.mail.fetch", Interval: time.Minute, Run: a.FetchInboundMail})
	a.Workers.Register(worker.Job{Name: "plugin.mail.deliver", Interval: time.Minute, Run: a.DeliverInboundMail})
	// events into the calendars people chose at other services
	a.Workers.Register(worker.Job{Name: "plugin.calendar.deliver", Interval: time.Minute, Run: a.DeliverCalendars})
	a.Workers.Register(worker.Job{Name: JobImportCheck, Interval: time.Minute, Run: a.CheckImports})
	a.Workers.Register(worker.Job{Name: JobImportWrite, Interval: time.Minute, Run: a.WriteImports})
	a.Workers.Register(worker.Job{Name: "plugin.sources.cleanup", Interval: time.Hour, Run: func(ctx context.Context) error {
		return errors.Join(a.cleanKeptSources(ctx), a.cleanGuestCounts(ctx))
	}})
	// copies of one's own data: built when asked for (woken at once),
	// removed after their days; the files stay referenced until then
	a.Workers.Register(worker.Job{Name: "privacy.export", Interval: 5 * time.Minute, Run: a.RunPrivacyExports})
	a.Workers.Register(worker.Job{Name: "privacy.erase_plugins", Interval: time.Minute, Run: a.RunPrivacyErasePlugins})
	// connections of plugins that went: the services are asked to end them
	a.Workers.Register(worker.Job{Name: "plugin.connections.revoke", Interval: time.Minute, Run: a.RunConnectionRevocations})
	a.Files.AddReference("privacy_exports", "file")
	a.Files.AddReference("plugin_exports", "file")
	// copies of files SDK plugins published to sites (sdkfilepublish.go)
	a.Files.AddReference("sdk_file_publications", "hash")
	// checkpoints of the key log (K3a): sealed daily or every 1000 entries
	a.Workers.Register(worker.Job{Name: "keys.log.checkpoint", Interval: time.Hour, Run: a.checkpointKeyLog})
	a.Workers.Register(worker.Job{Name: "keys.log.anchor", Interval: time.Hour, Run: a.AnchorKeyLog})
	// approved requests of critical key actions run after their waiting
	// time; open ones end when they are no longer valid (K3b)
	a.Workers.Register(worker.Job{Name: "keys.requests", Interval: time.Minute, Run: func(ctx context.Context) error {
		return a.Keys.RunDue(ctx, a.DB)
	}})
	a.Workers.Register(worker.Job{Name: "feeds", Interval: 10 * time.Minute, Run: func(ctx context.Context) error {
		return a.Feeds.RefreshAll(ctx)
	}})
	a.Workers.Register(worker.Job{Name: "search.changes.cleanup", Interval: 24 * time.Hour, Run: func(ctx context.Context) error {
		// the change log only serves external search engines; they rebuild
		// their index when they missed changes
		_, err := pool.Exec(ctx, `DELETE FROM search_changes WHERE at < now() - interval '30 days'`)
		return err
	}})
	a.Workers.Register(worker.Job{Name: "mail.cleanup", Interval: 6 * time.Hour, Run: func(ctx context.Context) error {
		if _, err := a.Mail.Cleanup(ctx, cfg.Get().Retention.MailDays); err != nil {
			return err
		}
		_, err := a.Mail.CleanupLimitUsage(ctx)
		return err
	}})
	a.Mail.T = a.I18n.T
	a.Mail.OnLimit = a.tellMailLimit
	// confirmation links of e-mail addresses (sent directly, the link is secret)
	a.Auth.SendConfirmation = func(ctx context.Context, uid int64, addr, link string) error {
		var lang, name string
		if err := pool.QueryRow(ctx, `SELECT language, coalesce(nullif(display_name,''), username) FROM users WHERE id=$1`, uid).Scan(&lang, &name); err != nil {
			return err
		}
		if lang == "" {
			lang = cfg.Get().I18n.DefaultLanguage
		}
		p := map[string]string{"link": link, "site": cfg.Get().UI.SiteName, "name": name, "email": addr, "hours": "48"}
		return a.Mail.SendNow(ctx, mail.Message{To: []string{addr}, Subject: a.I18n.T(ctx, lang, "email.confirm_subject", p),
			Text: a.I18n.T(ctx, lang, "email.confirm_text", p), Source: "auth", NoReport: true})
	}
	a.Auth.MailReady = func() bool { return a.Mail.Enabled() && a.Mail.Transport() != nil }
	// registrations: the link (secret, sent directly) or, for an address that
	// already has an account, a note saying so
	// "Forgot your password?": the link (secret, sent directly) or, for an
	// account without a wiki password, who manages it
	a.Auth.SendPasswordReset = func(ctx context.Context, addr, name, lang, link, provider string) error {
		p := map[string]string{"link": link, "site": cfg.Get().UI.SiteName, "name": name, "email": addr, "minutes": "60",
			"provider": provider, "login": strings.TrimRight(cfg.Get().Server.BaseURL, "/") + "/app/login"}
		key := "email.password_reset"
		if link == "" {
			key = "email.password_reset_external"
		}
		return a.Mail.SendNow(ctx, mail.Message{To: []string{addr}, Subject: a.I18n.T(ctx, lang, key+"_subject", p),
			Text: a.I18n.T(ctx, lang, key+"_text", p), Source: "auth", NoReport: true})
	}
	a.Auth.SendRegistration = func(ctx context.Context, addr, name, lang, link string) error {
		p := map[string]string{"link": link, "site": cfg.Get().UI.SiteName, "name": name, "email": addr, "hours": "48",
			"login": strings.TrimRight(cfg.Get().Server.BaseURL, "/") + "/app/login"}
		key := "email.register"
		if link == "" {
			key = "email.register_exists"
		}
		return a.Mail.SendNow(ctx, mail.Message{To: []string{addr}, Subject: a.I18n.T(ctx, lang, key+"_subject", p),
			Text: a.I18n.T(ctx, lang, key+"_text", p), Source: "auth", NoReport: true})
	}
	a.Workers.Register(worker.Job{Name: "auth.emails", Interval: 24 * time.Hour, Run: func(ctx context.Context) error {
		if err := a.Auth.BackfillEmails(ctx); err != nil {
			return err
		}
		_, err := pool.Exec(ctx, `DELETE FROM email_tokens WHERE expires_at < now() - interval '1 day';
			DELETE FROM identity_links WHERE expires_at < now()`)
		return err
	}})
	a.Watch = watch.New(pool, cfg, a.ACL, a.Auth, a.Content, a.Mail, a.I18n, log)
	// changes whose notifications are not written yet are repeated with
	// the rights of the account that made them
	a.Content.SetActorContext(func(ctx context.Context, uid int64) context.Context {
		if p, err := a.Auth.LoadPrincipal(ctx, uid); err == nil {
			return identity.With(ctx, p)
		}
		return ctx
	})
	a.Workers.Register(worker.Job{Name: "changes", Interval: 30 * time.Second, Run: func(ctx context.Context) error {
		n, err := a.Content.RetryChanges(ctx)
		if n > 0 {
			log.Info("queued changes repeated", "changes", n)
		}
		return err
	}})
	// guest cache: every change invalidates it (here, on other nodes and from CLI processes)
	a.Cache = pagecache.New(pool, cfg, log)
	a.Content.OnChange(func(ctx context.Context, event, etype string, id int64) { a.Cache.Invalidate(ctx, etype+"."+event) })
	a.Media = media.New(pool, a.ACL, a.Files, log)
	a.Library = library.New(pool, a.ACL, a.Media, a.Content)
	// files SDK plugins publish to this site
	a.Library.SetDynamicSources(a.sdkMediaSources)
	// changing an account, or giving it a group or role, never gives more
	// than the caller has: the rights from rules on categories, elements,
	// instances and media are compared (package auth, guardTarget)
	ruleGuard := func(ctx context.Context, caller, target *identity.Principal, within int64) (string, error) {
		if where, err := a.ACL.Exceeds(ctx, caller, target, within); where != "" || err != nil {
			return where, err
		}
		return a.Media.ExceedsOwn(ctx, caller, target, within)
	}
	a.Auth.SetRuleGuard(ruleGuard)
	a.Content.SetRuleGuard(ruleGuard)
	a.Media.UserName = func(ctx context.Context, id int64) string {
		var n string
		_ = pool.QueryRow(ctx, `SELECT coalesce(nullif(display_name, ''), username) FROM users WHERE id=$1`, id).Scan(&n)
		return n
	}
	a.Content.OnChange(func(ctx context.Context, event, etype string, id int64) {
		if etype == "element" && event != "delete" {
			if err := a.Media.RefreshUsage(ctx, id); err != nil {
				log.Warn("media usage", "element", id, "err", err)
			}
		}
	})
	for _, topic := range []string{"auth", "acl", "i18n"} {
		a.Bus.Subscribe(topic, func(string) { a.Cache.Invalidate(context.Background(), topic) })
	}
	a.Workers.Register(worker.Job{Name: "watch", Interval: 30 * time.Second, Run: func(ctx context.Context) error {
		n, err := a.Watch.Send(ctx)
		if n > 0 {
			log.Info("watch notifications queued", "users", n)
			a.Mail.Kick()
		}
		return err
	}})
	// PostgreSQL version: log at start, e-mails to administrators (recommended version, end of support)
	a.PGVersion = &pgversion.Notifier{Pool: pool, Cfg: cfg, Mail: a.Mail, Log: log, T: a.I18n.T}
	a.Workers.Register(worker.Job{Name: "pgversion", Interval: 24 * time.Hour, Run: a.PGVersion.Run})
	// webhooks: content changes here, other events from plugins (Host.Webhooks)
	a.Webhooks = webhook.New(pool, cfg, log)
	a.Webhooks.Box = in.Secrets
	a.Webhooks.T = a.I18n.T
	a.Webhooks.PluginEvents = func() []string {
		var names []string
		for _, ev := range in.SDK.PluginEvents() {
			names = append(names, ev.Def.GetName())
		}
		return names
	}
	a.Webhooks.Kick = func() { time.AfterFunc(300*time.Millisecond, func() { a.Workers.Trigger("webhooks") }) }
	// durable: webhooks of content changes are queued even after an error or
	// a restart (a repeat can deliver an event twice, never zero times)
	a.Content.OnChangeDurable("webhooks", a.emitContent)
	// events for SDK plugins: in the transaction of the change itself
	a.Content.OnChangeTx(a.sdkEvents)
	a.Content.OnChangeTx(a.publishedEvents)
	a.Workers.Register(worker.Job{Name: "webhooks", Interval: 30 * time.Second, Run: func(ctx context.Context) error {
		_, err := a.Webhooks.Deliver(ctx)
		return err
	}})
	// account changes (all sources) become the events user.* and group.*
	a.Workers.Register(worker.Job{Name: "identity.events", Interval: 15 * time.Second, Run: a.identityEvents})
	a.Workers.Register(worker.Job{Name: "identity.changes.cleanup", Interval: time.Hour, Run: func(ctx context.Context) error {
		// personal data of deleted people: one day at most (events go out within seconds)
		_, err := pool.Exec(ctx, `DELETE FROM identity_changes WHERE at < now() - interval '1 day'`)
		return err
	}})
	a.Workers.Register(worker.Job{Name: "webhooks.cleanup", Interval: 24 * time.Hour, Run: func(ctx context.Context) error {
		return a.Webhooks.Cleanup(ctx, cfg.Get().Webhooks.KeepDays)
	}})
	// secrets of element bodies that were never saved with an element
	a.Workers.Register(worker.Job{Name: "secrets.cleanup", Interval: 24 * time.Hour, Run: func(ctx context.Context) error {
		return secrets.Cleanup(ctx, a.DB)
	}})
	// audit log: areas switched off in the settings, forwarding to other systems
	a.OnClose(func() { audit.RemoveAppFilter(a.Scope) })
	audit.SetAppFilter(a.Scope, site, func(action string) bool {
		c := cfg.Get().Audit
		switch {
		case strings.HasPrefix(action, "auth.login") || action == "auth.logout":
			return c.Logins()
		case action == "element.view":
			return c.LogViews
		}
		return !slices.Contains(c.Disabled, audit.Area(action))
	})
	a.AuditForward = &audit.Forwarder{Pool: pool, Cfg: cfg, DataDir: filepath.Dir(cfg.Path()), Site: func() string { return cfg.Get().UI.SiteName }}
	a.Workers.Register(worker.Job{Name: "audit.forward", Interval: 15 * time.Second, Active: func() bool { return len(cfg.Get().Audit.Forward) > 0 }, Run: a.AuditForward.Run})
	// the audit log for SDK plugins that receive it (sdkauditsink.go)
	// preview pictures and search text of SDK plugins (sdkpreviews.go)
	a.Workers.Register(worker.Job{Name: "files.previews", Interval: 15 * time.Second, Active: func() bool {
		return a.Instance != nil && a.Instance.SDK != nil
	}, Run: a.makePreviews})
	a.Workers.Register(worker.Job{Name: "audit.plugins", Interval: 15 * time.Second, Active: func() bool {
		return a.Instance != nil && a.Instance.SDK != nil && len(a.Instance.SDK.AuditSinks()) > 0
	}, Run: a.sendAuditToPlugins})
	a.Notify = notify.New(pool, cfg, a.Mail)
	a.Auth.SetApproverNotice(a.noticeApprovers)
	a.Signatures = signature.New(pool)
	a.Signatures.Box = in.Secrets
	a.KeyStore = keys.NewStore(func() *secrets.Box { return in.Secrets })
	a.Signatures.KeyStore = a.KeyStore
	a.Workers.Register(worker.Job{Name: "views.flush", Interval: time.Minute, Run: a.Content.FlushViews})
	a.Workers.Register(worker.Job{Name: "notifications.cleanup", Interval: 24 * time.Hour, Run: func(ctx context.Context) error { return a.Notify.Cleanup(ctx, 90) }})
	// scheduled publication of drafts (with the permissions of who scheduled it)
	// notifications through channels of SDK plugins (sdknotify.go)
	a.Notify.RegisterChannel(sdkNotifyChannel{a})
	a.Workers.Register(worker.Job{Name: notifyJob, Interval: time.Minute, Run: a.deliverNotifications})
	a.Workers.Register(worker.Job{Name: "drafts.publish", Interval: time.Minute, Run: func(ctx context.Context) error {
		_, err := a.Content.PublishDue(ctx, a.Auth.LoadPrincipal, a.publishRefused)
		return err
	}})
	// expiry dates of elements (with the permissions of who set them)
	a.Workers.Register(worker.Job{Name: "elements.lifecycle", Interval: time.Minute, Run: a.runLifecycle})
	a.Auth.SetEnabledFunc(a.Kernel.Enabled)
	a.Content.SetEnabledFunc(a.Kernel.Enabled)
	a.Content.SetLabelKeysFunc(a.I18n.InstanceLabelKeys)
	a.I18n.InstancesVisible = a.Content.VisibleElements
	a.Content.SetTemplateFunc(a.Kernel.IsTemplate)
	a.Content.SetTemplatePositionsFunc(a.Kernel.TemplatePositions)
	a.Content.SetElementPartsFunc(a.Kernel.ElementParts)
	a.Content.SetTemplateWishesFunc(a.Kernel.TemplateWishes, a.Kernel.BlockPlugin)
	// the category Personal (it holds the personal spaces) exists in every
	// wiki, made at the start like the category Website
	if migrate {
		if err := a.Content.EnsurePersonalCategory(ctx); err != nil {
			a.close()
			return nil, fmt.Errorf("the category Personal: %w", err)
		}
	}
	a.Media.Enabled = a.Kernel.Enabled
	a.Media.LoadPrincipal = a.Auth.LoadPrincipal
	if err := a.I18n.Register("core", i18n.CoreLocales()); err != nil {
		a.close()
		return nil, err
	}
	a.Signatures.Enabled = a.Kernel.Enabled
	a.Keys = keys.NewRegistry()
	a.setUpKeyStores(cfg)
	a.Keys.Enabled = a.Kernel.Enabled
	a.registerCoreKeys(in.Secrets)
	a.registerKeyActions()
	a.Privacy = privacy.NewRegistry()
	base := coreplugin.Host{Privacy: a.Privacy, Keys: a.Keys, KeyStore: a.KeyStore, Notify: a.Notify, Signatures: a.Signatures, Webhooks: a.Webhooks, Secrets: in.Secrets, Config: cfg, DB: pool, ACL: a.ACL, Content: a.Content, Auth: a.Auth, I18n: a.I18n, Files: a.Files, Media: a.Media, Library: a.Library, Mail: a.Mail, Feeds: a.Feeds, Workers: a.Workers,
		Log: log, Mux: a.Mux, IsEnabled: a.Kernel.Enabled, Filters: a.Filters, Downloads: a.Downloads, Analytics: a.Analytics, Calendars: a.Calendars, Scope: a.Scope, OnClose: a.OnClose}
	if err := a.Kernel.Setup(base, a.I18n); err != nil {
		a.close()
		return nil, err
	}
	// language packs of the operator, after every component registered its
	// texts (only known keys are taken); the same folder for every site
	a.I18n.LoadPacks(filepath.Join(in.Config.Get().Storage.Path, "locales"), log)
	return a, nil
}

// MigrateDB applies core and plugin migrations.
func (a *App) MigrateDB(ctx context.Context) error {
	sources := []db.MigrationSource{{Name: "core", Files: migrations.FS}}
	if a.SeparateAccounts { // own accounts first: the site tables refer to them
		sources = append([]db.MigrationSource{{Name: "identity", Files: migrations.Identity}}, sources...)
	}
	sources = append(sources, a.Kernel.Migrations()...)
	applied, err := db.Migrate(ctx, a.DB, sources)
	for _, m := range applied {
		a.Log.Info("migration applied", "migration", m)
	}
	if err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	// the category Website exists in every wiki (it is part of the data,
	// with titles, so it is created here rather than by the schema)
	if err := content.EnsureSiteCategory(ctx, a.DB); err != nil {
		return fmt.Errorf("the category Website: %w", err)
	}
	return nil
}

// checkAccounts verifies that the account tables are in the site schema for
// separate accounts and only in the shared schema otherwise.
func (a *App) checkAccounts(ctx context.Context) error {
	var own bool
	if err := a.DB.QueryRow(ctx, `SELECT to_regclass(quote_ident(current_schema()) || '.users') IS NOT NULL`).Scan(&own); err != nil {
		return err
	}
	if own != a.SeparateAccounts {
		return fmt.Errorf("site %s: accounts are configured as separate=%v, but the schema says %v (refusing to start)", a.Site, a.SeparateAccounts, own)
	}
	return nil
}

// Close releases resources (with New: also the instance).
func (a *App) Close() {
	if a.owner {
		a.Instance.Close()
		return
	}
	a.close()
}

func (a *App) close() {
	// registries forget this app first: nothing may reach it once its
	// connections are closed
	a.closersMu.Lock()
	cl := a.closers
	a.closers = nil
	a.closersMu.Unlock()
	for i := len(cl) - 1; i >= 0; i-- {
		cl[i]()
	}
	// mails still on their way ("Forgot your password?"), at most a minute
	if a.Auth != nil {
		a.Auth.WaitBackground()
	}
	if a.Bus != nil {
		a.Bus.Close()
	}
	if a.Workers != nil {
		a.Workers.Close()
	}
	a.DB.Close()
}

// emitContent turns a content change into a webhook event.
func (a *App) emitContent(ctx context.Context, event, etype string, id int64) error {
	ev := webhook.Event{Name: etype + "." + event, Object: webhook.Object{Type: etype, ID: id}}
	def := a.Config.Get().I18n.DefaultLanguage
	var titles map[string]string
	switch etype {
	case "element":
		var short string
		// acl: webhooks are configured by administrators (who see everything)
		if err := a.DB.QueryRow(context.WithoutCancel(ctx), `SELECT titles, category_id, COALESCE(short_url, '') FROM elements WHERE id=$1`, id).Scan(&titles, &ev.CategoryID, &short); err != nil {
			return gone(err)
		}
		ev.Object.URL = fmt.Sprintf("/e/%d", id)
		if short != "" {
			ev.Object.URL = "/" + short
		}
	case "category":
		if err := a.DB.QueryRow(context.WithoutCancel(ctx), `SELECT titles FROM categories WHERE id=$1`, id).Scan(&titles); err != nil {
			return gone(err)
		}
		ev.CategoryID = id
		ev.Object.URL = fmt.Sprintf("/c/%d", id)
	default:
		return nil
	}
	ev.Object.Title = titles[def]
	if ev.Object.Title == "" {
		for _, t := range titles {
			ev.Object.Title = t
			break
		}
	}
	if event == "delete" {
		ev.Object.URL = ""
	}
	return a.Webhooks.Queue(ctx, ev)
}

// gone: the object no longer exists (nothing to report), every other
// error is repeated.
func gone(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	return err
}
