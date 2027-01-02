// Command newsletter is the Pro plugin pro.newsletter, an SDK plugin of
// Enterprise Wiki. A newsletter is a page of the wiki (element type
// pro.newsletter.newsletter) and an instance with permissions of its own;
// its contacts and issues live in the plugin's database. An issue goes
// out as list mail of the wiki: one message per contact with the wiki's
// address to leave the list, so the wiki records who left, applies its
// limits of sending, and the plugin can never write to someone who left.
//
// The host checks every permission and every body against plugin.yaml
// before a request arrives; the permissions of a newsletter are checked on
// exactly the newsletter named in the path, and only on pages of its type.
package main

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"sync"

	_ "github.com/jackc/pgx/v5/stdlib" // the driver "pgx"
	"google.golang.org/grpc"

	"github.com/mtsonline/enterprisewiki/sdk/plugin"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

//go:embed plugin.yaml
var manifest []byte

// pluginID and version are those of plugin.yaml.
const (
	pluginID = "pro.newsletter"
	version  = "0.1.0"
)

type newsletter struct {
	pluginv1.UnimplementedPluginServer
	pluginv1.UnimplementedPrivacyServer
	pluginv1.UnimplementedMacrosServer
	pluginv1.UnimplementedViewsServer
	pluginv1.UnimplementedElementTypesServer
	pluginv1.UnimplementedWorkflowTriggersServer
	pluginv1.UnimplementedWorkflowStepsServer
	host *plugin.Host
	mu   sync.Mutex
	db   *sql.DB
	stop context.CancelFunc
}

// Start opens the database and follows the event of the wiki that a
// contact left a newsletter (core.mail.unsubscribed), each exactly once.
func (n *newsletter) Start(context.Context, *pluginv1.StartRequest) (*pluginv1.StartResponse, error) {
	url := n.host.DatabaseURL()
	if url == "" {
		// a host that gives no database (a check without one): the plugin
		// runs, Ping reports it as degraded and the actions answer 503
		fmt.Fprintln(os.Stderr, "no database: the manifest asks for one (database: true)")
		return &pluginv1.StartResponse{}, nil
	}
	db, err := sql.Open("pgx", url)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4) // below the host's limit of connections per plugin
	ctx, stop := context.WithCancel(context.Background())
	go func() {
		err := n.host.Subscribe(ctx, 10, plugin.ExactlyOnce(db, handleEvent))
		if err != nil && ctx.Err() == nil {
			fmt.Fprintln(os.Stderr, "events:", err)
		}
	}()
	n.mu.Lock()
	n.db, n.stop = db, stop
	n.mu.Unlock()
	return &pluginv1.StartResponse{}, nil
}

// handleEvent records that a contact left, in the transaction in which the
// SDK records the event as handled. The wiki itself already refuses list
// mail to that subscription; the plugin keeps only the hash of the address.
func handleEvent(ctx context.Context, tx *sql.Tx, ev *pluginv1.Event) error {
	if ev.GetType() != "core.mail.unsubscribed" {
		return nil
	}
	id, err := strconv.ParseInt(ev.GetObject().GetId(), 10, 64)
	if err != nil {
		return nil // not a subscription of ours
	}
	_, err = tx.ExecContext(ctx, leaveContact+` WHERE id = $1 AND state = 'active'`, id)
	return err
}

func (n *newsletter) Stop(context.Context, *pluginv1.StopRequest) (*pluginv1.StopResponse, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.stop != nil {
		n.stop()
	}
	if n.db != nil {
		_ = n.db.Close()
		n.db = nil
	}
	return &pluginv1.StopResponse{}, nil
}

// Ping reports whether the database answers.
func (n *newsletter) Ping(ctx context.Context, _ *pluginv1.PingRequest) (*pluginv1.PingResponse, error) {
	db := n.database()
	if db == nil {
		return &pluginv1.PingResponse{State: pluginv1.PingResponse_STATE_DEGRADED, Message: "not started"}, nil
	}
	if err := db.PingContext(ctx); err != nil {
		return &pluginv1.PingResponse{State: pluginv1.PingResponse_STATE_DEGRADED, Message: "the database does not answer"}, nil
	}
	return &pluginv1.PingResponse{State: pluginv1.PingResponse_STATE_OK}, nil
}

func (n *newsletter) database() *sql.DB {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.db
}

func (n *newsletter) HandleHTTP(s grpc.BidiStreamingServer[pluginv1.HttpRequestPart, pluginv1.HttpResponsePart]) error {
	return plugin.ServeHTTP(s, n.mux())
}

// mux serves the actions of plugin.yaml.
func (n *newsletter) mux() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /newsletters", n.createNewsletter)
	mux.HandleFunc("GET /newsletters/{newsletter}/contacts", n.managed(listContacts))
	mux.HandleFunc("POST /newsletters/{newsletter}/contacts", n.managed(addContact))
	mux.HandleFunc("DELETE /newsletters/{newsletter}/contacts/{contact}", n.managed(removeContact))
	mux.HandleFunc("POST /newsletters/{newsletter}/contacts/import", n.managed(n.importContacts))
	mux.HandleFunc("GET /newsletters/{newsletter}/contacts/export", n.managed(exportContacts))
	mux.HandleFunc("GET /newsletters/{newsletter}/issues", n.managed(listIssues))
	mux.HandleFunc("POST /newsletters/{newsletter}/issues", n.managed(addIssue))
	mux.HandleFunc("POST /newsletters/{newsletter}/issue-pages", n.managed(n.addIssuePage))
	mux.HandleFunc("GET /newsletters/{newsletter}/templates", n.managed(n.listTemplates))
	mux.HandleFunc("POST /newsletters/{newsletter}/templates", n.managed(n.addTemplate))
	mux.HandleFunc("DELETE /newsletters/{newsletter}/templates/{template}", n.managed(removeTemplate))
	mux.HandleFunc("POST /newsletters/{newsletter}/template-imports", n.managed(n.importTemplate))
	mux.HandleFunc("PUT /newsletters/{newsletter}/issues/{issue}", n.managed(updateIssue))
	mux.HandleFunc("DELETE /newsletters/{newsletter}/issues/{issue}", n.managed(n.removeIssue))
	mux.HandleFunc("GET /newsletters/{newsletter}/issues/{issue}/check", n.managed(n.checkIssue))
	mux.HandleFunc("POST /newsletters/{newsletter}/issues/{issue}/test", n.managed(n.testIssue))
	mux.HandleFunc("POST /newsletters/{newsletter}/issues/{issue}/test-people", n.managed(n.testIssue))
	mux.HandleFunc("POST /newsletters/{newsletter}/issues/{issue}/send", n.managed(n.sendIssue))
	mux.HandleFunc("POST /newsletters/{newsletter}/issues/{issue}/send-outdated", n.managed(n.sendIssue))
	mux.HandleFunc("POST /newsletters/{newsletter}/issues/{issue}/review", n.managed(n.askApproval))
	mux.HandleFunc("DELETE /newsletters/{newsletter}/issues/{issue}/review", n.managed(n.withdrawApproval))
	mux.HandleFunc("POST /newsletters/{newsletter}/issues/{issue}/schedule", n.managed(n.scheduleIssue))
	mux.HandleFunc("DELETE /newsletters/{newsletter}/issues/{issue}/schedule", n.managed(n.unscheduleIssue))
	mux.HandleFunc("GET /newsletters/{newsletter}/audience", n.managed(listAudience))
	mux.HandleFunc("POST /newsletters/{newsletter}/audience", n.managed(n.addAudience))
	mux.HandleFunc("DELETE /newsletters/{newsletter}/audience/{kind}/{ref}", n.managed(removeAudience))
	mux.HandleFunc("GET /newsletters/{newsletter}/settings", n.managed(getSettings))
	mux.HandleFunc("PUT /newsletters/{newsletter}/settings", n.managed(n.putSettings))
	mux.HandleFunc("PUT /newsletters/{newsletter}/digest", n.managed(n.setDigest))
	mux.HandleFunc("DELETE /newsletters/{newsletter}/digest", n.managed(n.stopDigest))
	mux.HandleFunc("POST /newsletters/{newsletter}/digest/run", n.managed(n.runDigest))
	mux.HandleFunc("POST /signups/{newsletter}", n.withDB(n.signUp))
	mux.HandleFunc("POST /signup-confirmations", n.withDB(n.confirmSignUp))
	// the buttons of the page of one's subscriptions (preferences.go): guests, with the token
	mux.HandleFunc("POST /preferences/leave", n.withDB(n.leavePreference))
	mux.HandleFunc("POST /preferences/join", n.withDB(n.joinPreference))
	return mux
}

// managed is withDB for the actions on one newsletter: the host checked
// that the page is a newsletter and the caller's permission on it, so the
// plugin notes the newsletter as known (signup.go) before the action runs.
func (n *newsletter) managed(fn func(http.ResponseWriter, *http.Request, *sql.DB)) http.HandlerFunc {
	return n.withDB(func(w http.ResponseWriter, r *http.Request, db *sql.DB) {
		nl, ok := pathID(w, r, "newsletter")
		if !ok {
			return
		}
		if err := n.knowNewsletter(r.Context(), db, siteOf(r), nl); err != nil {
			dbError(w)
			return
		}
		fn(w, r, db)
	})
}

// withDB hands the database to an action, or answers 503 before the start.
func (n *newsletter) withDB(fn func(http.ResponseWriter, *http.Request, *sql.DB)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		db := n.database()
		if db == nil {
			http.Error(w, "not started", http.StatusServiceUnavailable)
			return
		}
		fn(w, r, db)
	}
}

func main() {
	err := plugin.Serve(plugin.Info{ID: pluginID, Version: version, Manifest: manifest},
		func(h *plugin.Host) pluginv1.PluginServer { return &newsletter{host: h} })
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
