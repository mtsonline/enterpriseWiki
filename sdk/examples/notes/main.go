// Command notes is an SDK plugin with its own database schema: it keeps
// short notes in a table of its own (GET notes, POST notes, DELETE
// notes/{note}). The host makes the plugin's role and schema, runs the
// migrations in migrations/ before the start and gives the plugin a
// connection string (Host.DatabaseURL) to a socket of the host: the
// plugin never sees a password of the database and reaches nothing but
// its own schema. Any PostgreSQL driver works; this one uses pgx with
// database/sql.
package main

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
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

type notes struct {
	pluginv1.UnimplementedPluginServer
	host *plugin.Host
	mu   sync.Mutex
	db   *sql.DB
}

// Start opens the database. The host has prepared the schema before the
// process started; the connections are made when they are needed.
func (n *notes) Start(context.Context, *pluginv1.StartRequest) (*pluginv1.StartResponse, error) {
	url := n.host.DatabaseURL()
	if url == "" {
		return nil, errors.New("no database: the manifest asks for one (database: true)")
	}
	db, err := sql.Open("pgx", url)
	if err != nil {
		return nil, err
	}
	// below the host's limit of connections per plugin
	db.SetMaxOpenConns(4)
	n.mu.Lock()
	n.db = db
	n.mu.Unlock()
	return &pluginv1.StartResponse{}, nil
}

func (n *notes) Stop(context.Context, *pluginv1.StopRequest) (*pluginv1.StopResponse, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.db != nil {
		_ = n.db.Close()
		n.db = nil
	}
	return &pluginv1.StopResponse{}, nil
}

// Ping reports whether the database answers.
func (n *notes) Ping(ctx context.Context, _ *pluginv1.PingRequest) (*pluginv1.PingResponse, error) {
	db := n.database()
	if db == nil {
		return &pluginv1.PingResponse{State: pluginv1.PingResponse_STATE_DEGRADED, Message: "not started"}, nil
	}
	if err := db.PingContext(ctx); err != nil {
		return &pluginv1.PingResponse{State: pluginv1.PingResponse_STATE_DEGRADED, Message: "the database does not answer"}, nil
	}
	return &pluginv1.PingResponse{State: pluginv1.PingResponse_STATE_OK}, nil
}

func (n *notes) database() *sql.DB {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.db
}

func (n *notes) HandleHTTP(s grpc.BidiStreamingServer[pluginv1.HttpRequestPart, pluginv1.HttpResponsePart]) error {
	return plugin.ServeHTTP(s, n.mux())
}

// mux serves the actions. The host has checked the permission and the
// body against plugin.yaml before a request arrives.
func (n *notes) mux() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /notes", func(w http.ResponseWriter, r *http.Request) {
		db := n.database()
		if db == nil {
			http.Error(w, "not started", http.StatusServiceUnavailable)
			return
		}
		rows, err := db.QueryContext(r.Context(), `SELECT id, text, author FROM notes ORDER BY id LIMIT 100`)
		if err != nil {
			http.Error(w, "the database did not answer", http.StatusBadGateway)
			return
		}
		defer rows.Close()
		type note struct {
			ID     int64  `json:"id"`
			Text   string `json:"text"`
			Author string `json:"author"`
		}
		out := []note{}
		for rows.Next() {
			var x note
			if err := rows.Scan(&x.ID, &x.Text, &x.Author); err != nil {
				http.Error(w, "the database did not answer", http.StatusBadGateway)
				return
			}
			out = append(out, x)
		}
		if rows.Err() != nil {
			http.Error(w, "the database did not answer", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"notes": out})
	})
	mux.HandleFunc("POST /notes", func(w http.ResponseWriter, r *http.Request) {
		db := n.database()
		if db == nil {
			http.Error(w, "not started", http.StatusServiceUnavailable)
			return
		}
		var in struct {
			Text string `json:"text"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}
		author := plugin.Call(r.Context()).GetPrincipal().GetPerson().GetUsername()
		var id int64
		if err := db.QueryRowContext(r.Context(), `INSERT INTO notes (text, author) VALUES ($1, $2) RETURNING id`, in.Text, author).Scan(&id); err != nil {
			http.Error(w, "the database did not answer", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": id})
	})
	mux.HandleFunc("DELETE /notes/{note}", func(w http.ResponseWriter, r *http.Request) {
		db := n.database()
		if db == nil {
			http.Error(w, "not started", http.StatusServiceUnavailable)
			return
		}
		id, err := strconv.ParseInt(r.PathValue("note"), 10, 64)
		if err != nil {
			http.Error(w, "invalid note", http.StatusBadRequest)
			return
		}
		res, err := db.ExecContext(r.Context(), `DELETE FROM notes WHERE id = $1`, id)
		if err != nil {
			http.Error(w, "the database did not answer", http.StatusBadGateway)
			return
		}
		if k, _ := res.RowsAffected(); k == 0 {
			http.Error(w, "no such note", http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}

func main() {
	err := plugin.Serve(plugin.Info{ID: "example.notes", Version: "1.0.0", Manifest: manifest},
		func(h *plugin.Host) pluginv1.PluginServer { return &notes{host: h} })
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
