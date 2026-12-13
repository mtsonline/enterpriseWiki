//go:build linux

package sdkhost

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"

	"github.com/mtsonline/enterprisewiki/internal/safe"
)

// databaseSocketName is the name libpq and pgx look for in the directory
// given as host: the plugin connects with host=<run directory>.
const databaseSocketName = ".s.PGSQL.5432"

// prepareDatabase readies the plugin's schema before the process starts.
// A refusal (a migration that fails, a schema the package is too old for)
// switches the plugin off; anything else (the database out of reach) is
// tried again with the next run.
func (p *Plugin) prepareDatabase() error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	safe.Go(p.log, "plugin database: stop", func() {
		select {
		case <-p.stop:
			cancel()
		case <-ctx.Done():
		}
	})
	err := p.spec.Database.Prepare(ctx)
	switch {
	case errors.Is(err, ErrSpawnRefused):
		return fmt.Errorf("%w: database: %v", errRefused, err)
	case err != nil:
		return fmt.Errorf("database: %w", err)
	}
	return nil
}

// databaseSocket opens the socket of the plugin's database in the run's
// directory and starts serving it. The listener accepts only the
// plugin's process once its peer is set; the password of every
// connection is a token of this run, given to the plugin in the
// handshake only.
func (p *Plugin) databaseSocket(runDir string, mode os.FileMode) (*peerListener, string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, "", err
	}
	token := hex.EncodeToString(raw)
	sock := filepath.Join(runDir, databaseSocketName)
	// runDir is still private to the wiki's user (see runOnce)
	l, err := net.Listen("unix", sock)
	if err != nil {
		return nil, "", fmt.Errorf("%w: database socket: %v", errRefused, err)
	}
	if err := os.Chmod(sock, mode); err != nil {
		_ = l.Close()
		return nil, "", fmt.Errorf("%w: database socket: %v", errRefused, err)
	}
	lis := &peerListener{Listener: l}
	p.spec.Database.Serve(lis, token)
	return lis, DatabaseURL(runDir, token), nil
}

// DatabaseURL is the connection the plugin gets: the run's socket, the
// token as password. User and database name are placeholders: the host
// connects with the plugin's role to the wiki's database whatever they
// say.
func DatabaseURL(dir, token string) string {
	u := url.URL{Scheme: "postgres", User: url.UserPassword("plugin", token), Path: "/plugin",
		RawQuery: url.Values{"host": {dir}, "sslmode": {"disable"}}.Encode()}
	return u.String()
}
