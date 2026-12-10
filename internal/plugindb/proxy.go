package plugindb

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"

	"github.com/mtsonline/enterprisewiki/internal/safe"
)

// Limits of the proxy itself.
const (
	startupTimeout  = 15 * time.Second // from accepting to a connection ready for queries
	maxStartupBody  = 16 << 10         // the plugin's startup and password messages
	cancelGrace     = 30 * time.Second // a cancelled query still running then ends the connection
	maxAppNameRunes = 40
)

// Server is the proxy of one plugin's database.
type Server struct {
	acct Account
	base *pgconn.Config
	lim  Limits
	log  *slog.Logger
	// connect signs in with the plugin's role (a variable for tests).
	connect func(ctx context.Context, cfg *pgconn.Config) (*pgconn.PgConn, error)
}

// NewServer prepares the proxy for acct in the database of wikiURL (the
// wiki's own connection string: host, port, database and TLS are taken
// from it; user, password and every parameter are the plugin's).
func NewServer(wikiURL string, acct Account, lim Limits, log *slog.Logger) (*Server, error) {
	cfg, err := connConfig(wikiURL, acct)
	if err != nil {
		return nil, err
	}
	return &Server{acct: acct, base: cfg, lim: lim, log: log.With("plugin", acct.PluginID), connect: pgconn.ConnectConfig}, nil
}

// connConfig is the connection of the plugin's role: the server and TLS
// settings of the wiki, nothing else of it.
func connConfig(wikiURL string, acct Account) (*pgconn.Config, error) {
	cfg, err := pgconn.ParseConfig(wikiURL)
	if err != nil {
		return nil, fmt.Errorf("database url: %w", err)
	}
	asPlugin(cfg, acct)
	return cfg, nil
}

// asPlugin turns the wiki's connection into one of the plugin's role.
func asPlugin(cfg *pgconn.Config, acct Account) {
	// the plugin's own database: role and database have the same name
	cfg.User, cfg.Password, cfg.Database = acct.Role, acct.Password, acct.Role
	// only what the proxy sets: the wiki's search path or options must
	// not reach the plugin's sessions
	cfg.RuntimeParams = map[string]string{"search_path": acct.Role}
	// the proxy passes messages through as they are: both sides speak 3.0
	cfg.MinProtocolVersion, cfg.MaxProtocolVersion = "3.0", "3.0"
	cfg.ConnectTimeout = startupTimeout
	cfg.OnNotice, cfg.OnNotification, cfg.OnPgError = nil, nil, nil
}

// Serve answers connections on lis until it is closed; it returns at
// once. When lis is closed (the run ended), open connections are ended
// too.
func (s *Server) Serve(lis net.Listener, token string) {
	slots := make(chan struct{}, max(s.lim.Connections, 1))
	// everything here reads what the plugin sends: a panic ends only the
	// connection (or the accepting, which closes the open connections)
	safe.Go(s.log, "plugin database: accepting", func() {
		var mu sync.Mutex
		open := map[net.Conn]struct{}{}
		defer func() {
			mu.Lock()
			for c := range open {
				_ = c.Close()
			}
			mu.Unlock()
		}()
		for {
			c, err := lis.Accept()
			if err != nil {
				return
			}
			select {
			case slots <- struct{}{}:
			default:
				// like PostgreSQL: read the start before answering, else the
				// plugin may only see a broken connection; on its own, so
				// accepting goes on
				safe.Go(s.log, "plugin database: refusing", func() { refuseAtStart(c, "53300", "too many connections of this plugin to its database") })
				continue
			}
			mu.Lock()
			open[c] = struct{}{}
			mu.Unlock()
			safe.Go(s.log, "plugin database: connection", func() {
				defer func() {
					mu.Lock()
					delete(open, c)
					mu.Unlock()
					_ = c.Close()
					<-slots
				}()
				if err := s.handle(c, token); err != nil {
					s.log.Debug("plugin database connection ended", "err", err)
				}
			})
		}
	})
}

// refuse answers the plugin with an error and closes the connection.
func refuse(c net.Conn, code, msg string) {
	_ = c.SetWriteDeadline(time.Now().Add(time.Second))
	b, _ := (&pgproto3.ErrorResponse{Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: code, Message: msg}).Encode(nil)
	_, _ = c.Write(b)
	_ = c.Close()
}

// refuseAtStart reads the start of a connection (an encryption request
// is declined) and then refuses it, within the startup time limit.
func refuseAtStart(c net.Conn, code, msg string) {
	_ = c.SetDeadline(time.Now().Add(startupTimeout))
	be := pgproto3.NewBackend(c, c)
	be.SetMaxBodyLen(maxStartupBody)
	for range 3 {
		m, err := be.ReceiveStartupMessage()
		if err != nil {
			_ = c.Close()
			return
		}
		switch m.(type) {
		case *pgproto3.SSLRequest, *pgproto3.GSSEncRequest:
			if _, err := c.Write([]byte{'N'}); err != nil {
				_ = c.Close()
				return
			}
		default:
			refuse(c, code, msg)
			return
		}
	}
	_ = c.Close()
}

// handle signs the plugin in, connects with its role and passes the
// messages through.
func (s *Server) handle(c net.Conn, token string) error {
	_ = c.SetDeadline(time.Now().Add(startupTimeout))
	be := pgproto3.NewBackend(c, c)
	be.SetMaxBodyLen(maxStartupBody)
	var app string
	for start := false; !start; {
		msg, err := be.ReceiveStartupMessage()
		if err != nil {
			return err
		}
		switch m := msg.(type) {
		case *pgproto3.SSLRequest, *pgproto3.GSSEncRequest:
			// a local socket: no encryption, and the plugin goes on in plain
			if _, err := c.Write([]byte{'N'}); err != nil {
				return err
			}
		case *pgproto3.StartupMessage:
			if m.ProtocolVersion != pgproto3.ProtocolVersion30 {
				refuse(c, "08P01", "only protocol 3.0 is supported")
				return errors.New("protocol version")
			}
			if _, ok := m.Parameters["replication"]; ok {
				refuse(c, "42501", "replication is not possible")
				return errors.New("replication")
			}
			// the only parameter taken over; user, database and options
			// are the proxy's
			app = cleanAppName(m.Parameters["application_name"])
			start = true
		default:
			// a cancel request: the proxy cancels on its own, see watch
			_ = c.Close()
			return nil
		}
	}
	be.Send(&pgproto3.AuthenticationCleartextPassword{})
	if err := be.Flush(); err != nil {
		return err
	}
	if err := be.SetAuthType(pgproto3.AuthTypeCleartextPassword); err != nil {
		return err
	}
	msg, err := be.Receive()
	if err != nil {
		return err
	}
	pw, ok := msg.(*pgproto3.PasswordMessage)
	if !ok || subtle.ConstantTimeCompare([]byte(pw.Password), []byte(token)) != 1 {
		refuse(c, "28P01", "password authentication failed")
		return errors.New("wrong token")
	}

	cfg := s.base.Copy()
	cfg.RuntimeParams["application_name"] = strings.TrimSpace("plugin " + s.acct.PluginID + " " + app)
	ctx, cancel := context.WithTimeout(context.Background(), startupTimeout)
	defer cancel()
	pc, err := s.connect(ctx, cfg)
	if err != nil {
		// the details (host, server's message) stay in the wiki's log
		s.log.Warn("plugin database: cannot connect", "err", err)
		refuse(c, "08006", "the database is not reachable")
		return err
	}
	if err := pc.SyncConn(ctx); err != nil {
		_ = pc.Close(ctx)
		refuse(c, "08006", "the database is not reachable")
		return err
	}
	hc, err := pc.Hijack()
	if err != nil {
		_ = pc.Close(ctx)
		refuse(c, "08006", "the database is not reachable")
		return err
	}
	server := hc.Conn
	defer server.Close()
	// used only to send cancel requests to the server, never for queries
	canceller, err := pgconn.Construct(hc)
	if err != nil {
		refuse(c, "08006", "the database is not reachable")
		return err
	}

	be.Send(&pgproto3.AuthenticationOk{})
	for k, v := range hc.ParameterStatuses {
		be.Send(&pgproto3.ParameterStatus{Name: k, Value: v})
	}
	// a key of the proxy's own: a cancel request of the plugin never
	// reaches the server
	key := make([]byte, 4)
	if _, err := rand.Read(key); err != nil {
		return err
	}
	be.Send(&pgproto3.BackendKeyData{ProcessID: hc.PID, SecretKey: key})
	be.Send(&pgproto3.ReadyForQuery{TxStatus: hc.TxStatus})
	if err := be.Flush(); err != nil {
		return err
	}
	_ = c.SetDeadline(time.Time{})
	return s.pipe(c, server, canceller, hc.TxStatus)
}

// cleanAppName keeps a short, printable application name of the plugin.
func cleanAppName(s string) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n == maxAppNameRunes {
			break
		}
		if r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune(" -_.:/", r)) {
			b.WriteRune(r)
			n++
		}
	}
	return b.String()
}

// state is what the proxy knows of a connection from the frames passing
// through: whether a query runs (since when) and whether a transaction
// is open.
type state struct {
	mu        sync.Mutex
	pending   int       // queries sent and not yet answered with ReadyForQuery
	busySince time.Time // the oldest of them started then
	tx        byte      // last transaction status: 'I' idle, 'T' in a transaction, 'E' failed one
	readyAt   time.Time // last ReadyForQuery
	cancelled time.Time // a cancel request was sent for the running query
}

// pipe passes the messages in both directions until either side ends or
// a limit ends the connection.
func (s *Server) pipe(client, server net.Conn, canceller *pgconn.PgConn, tx byte) error {
	st := &state{tx: tx, readyAt: time.Now()}
	done := make(chan error, 2)
	safe.GoErr(s.log, "plugin database: to the server", done, func() error { return copyFrames(server, client, st.sent) })
	safe.GoErr(s.log, "plugin database: to the plugin", done, func() error { return copyFrames(client, server, st.ready) })
	stop := make(chan struct{})
	end := func() { _ = client.Close(); _ = server.Close() }
	safe.Go(s.log, "plugin database: limits", func() {
		// without the watch the limits would no longer hold: a panic in it
		// ends the connection
		if err := safe.Do(s.log, "plugin database: limits", func() error { s.watch(st, canceller, stop, end); return nil }); err != nil {
			end()
		}
	})
	err := <-done
	close(stop)
	_ = client.Close()
	_ = server.Close()
	<-done
	if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

// sent notes a message of the plugin: a query, a sync or a function call
// each end with exactly one ReadyForQuery.
func (st *state) sent(kind byte, _ []byte) {
	switch kind {
	case 'Q', 'S', 'F':
		st.mu.Lock()
		if st.pending == 0 {
			st.busySince = time.Now()
		}
		st.pending++
		st.mu.Unlock()
	}
}

// ready notes a message of the server: ReadyForQuery ends one query (the
// next one, if sent, starts now) and tells the transaction status.
func (st *state) ready(kind byte, body []byte) {
	if kind != 'Z' || len(body) != 1 {
		return
	}
	st.mu.Lock()
	now := time.Now()
	if st.pending > 0 {
		st.pending--
	}
	st.busySince, st.cancelled = now, time.Time{}
	st.tx, st.readyAt = body[0], now
	st.mu.Unlock()
}

// watch enforces the limits the plugin could otherwise change with SET:
// a query running too long is cancelled (and the connection ended if
// that does not help), a transaction left open too long ends the
// connection (the server rolls it back).
func (s *Server) watch(st *state, canceller *pgconn.PgConn, stop <-chan struct{}, end func()) {
	tick := min(s.lim.Query, s.lim.IdleTx) / 4
	tick = min(max(tick, 50*time.Millisecond), time.Second)
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
		}
		now := time.Now()
		st.mu.Lock()
		pending, busy, tx, readyAt, cancelled := st.pending, st.busySince, st.tx, st.readyAt, st.cancelled
		if pending > 0 && cancelled.IsZero() && now.Sub(busy) > s.lim.Query {
			st.cancelled = now
		}
		st.mu.Unlock()
		switch {
		case pending > 0 && cancelled.IsZero() && now.Sub(busy) > s.lim.Query:
			s.log.Warn("plugin database: query cancelled (time limit)", "limit", s.lim.Query)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			err := canceller.CancelRequest(ctx)
			cancel()
			if err != nil {
				s.log.Warn("plugin database: cancel failed, connection ended", "err", err)
				end()
				return
			}
		case pending > 0 && !cancelled.IsZero() && now.Sub(cancelled) > cancelGrace:
			s.log.Warn("plugin database: query still running after cancel, connection ended")
			end()
			return
		case pending == 0 && (tx == 'T' || tx == 'E') && now.Sub(readyAt) > s.lim.IdleTx:
			s.log.Warn("plugin database: transaction open too long, connection ended", "limit", s.lim.IdleTx)
			end()
			return
		}
	}
}

// copyFrames passes protocol messages from src to dst (type byte, length,
// body), telling note the type of each and, for short ones, the body.
// Messages are written in batches: what is already read goes out with
// one write.
func copyFrames(dst io.Writer, src io.Reader, note func(kind byte, body []byte)) error {
	r := bufio.NewReaderSize(src, 32<<10)
	w := bufio.NewWriterSize(dst, 32<<10)
	var hdr [5]byte
	for {
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			return err
		}
		n := int64(binary.BigEndian.Uint32(hdr[1:])) - 4
		if n < 0 {
			return errors.New("invalid message length")
		}
		if _, err := w.Write(hdr[:]); err != nil {
			return err
		}
		var body []byte
		if n <= 16 {
			body = make([]byte, n)
			if _, err := io.ReadFull(r, body); err != nil {
				return err
			}
			if _, err := w.Write(body); err != nil {
				return err
			}
		} else if _, err := io.CopyN(w, r, n); err != nil {
			return err
		}
		note(hdr[0], body)
		if r.Buffered() == 0 {
			if err := w.Flush(); err != nil {
				return err
			}
		}
		if hdr[0] == 'X' { // the plugin ends the session
			return io.EOF
		}
	}
}
