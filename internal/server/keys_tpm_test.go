package server_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/app"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/secrets"
)

// TestRealTPMKeyFile (key management K6): the key file of the vault bound
// to a real TPM 2.0 (swtpm, tests/keystores/tpm.sh). The wiki does not
// start with a bound key file whose keys have no backup; the command line
// binds only after a backup of exactly these keys; then the wiki starts,
// the inventory shows the binding, and unbinding gives the plain file back.
func TestRealTPMKeyFile(t *testing.T) {
	tpm := os.Getenv("EWIKI_TEST_TPM")
	if tpm == "" {
		t.Skip("EWIKI_TEST_TPM not set (tests/keystores/tpm.sh)")
	}
	e := setupWith(t, func(c *config.Config) {
		c.Secrets.Mode = "pq"
		c.Secrets.TPM = tpm
	})
	ctx := context.Background()
	keyFile := app.SecretsKeyFile(e.app.Config.Get(), filepath.Dir(e.cfg))
	open := func() error {
		in, err := app.OpenInstance(ctx, app.InstanceOptions{ConfigPath: e.cfg})
		if err == nil {
			in.Close()
		}
		return err
	}

	// without a backup: the command refuses, and a file bound anyway
	// (around the command) stops the start
	if code, _, errs := runCLIIn(t, e.cfg, "", "secrets", "tpm-wrap"); code == 0 || !strings.Contains(errs, "no backup") {
		t.Fatalf("tpm-wrap without a backup: %d %s", code, errs)
	}
	if _, err := secrets.TPMWrapKeyFile(keyFile, tpm, ""); err != nil {
		t.Fatal(err)
	}
	if err := open(); err == nil || !strings.Contains(err.Error(), "no backup") {
		t.Fatalf("start with a bound key file without a backup: %v", err)
	}
	if code, out, errs := runCLIIn(t, e.cfg, "", "secrets", "tpm-unwrap"); code != 0 || !strings.Contains(out, "no longer bound") {
		t.Fatalf("tpm-unwrap: %d %s %s", code, out, errs)
	}

	// a backup of the keys (approved by the person who asks), then binding
	origin := passkeyEnv(t, e)
	admin := e.client()
	admin.login("admin", adminPW)
	keeper := newKeyVoter(t, admin, origin)
	r := keeper.request(t, "core.keys.backup", map[string]any{"form": "password"})
	if _, after := keeper.vote(t, r.ID, "confirm"); after.State != "done" {
		t.Fatalf("backup not approved: %+v", after)
	}
	var made madeBackup
	admin.must("POST", fmt.Sprintf("/api/v1/admin/keys/requests/%d/backup", r.ID), map[string]any{"password": "long enough recovery"}, &made, 200)
	code, out, errs := runCLIIn(t, e.cfg, "", "secrets", "tpm-wrap")
	if code != 0 || !strings.Contains(out, "bound to the TPM") {
		t.Fatalf("tpm-wrap: %d %s %s", code, out, errs)
	}
	if err := open(); err != nil {
		t.Fatalf("start with a bound key file and a backup: %v", err)
	}
	if raw, _ := os.ReadFile(keyFile); !strings.Contains(string(raw), `"tpm"`) || strings.Contains(string(raw), `"mlkem"`) {
		t.Fatal("the key file is not bound, or its keys stand in the clear")
	}
	// the running wiki still opens its secrets; the inventory of a newly
	// opened instance names the binding
	in, err := app.OpenInstance(ctx, app.InstanceOptions{ConfigPath: e.cfg})
	if err != nil {
		t.Fatal(err)
	}
	bound := in.Secrets.TPMBound()
	in.Close()
	if !bound {
		t.Fatal("the instance does not report the binding")
	}
	if code, _, _ := runCLIIn(t, e.cfg, "", "secrets", "tpm-wrap"); code == 0 {
		t.Fatal("bound twice")
	}
	if code, out, errs := runCLIIn(t, e.cfg, "", "secrets", "tpm-unwrap"); code != 0 || !strings.Contains(out, "no longer bound") {
		t.Fatalf("tpm-unwrap: %d %s %s", code, out, errs)
	}
	if raw, _ := os.ReadFile(keyFile); strings.Contains(string(raw), `"tpm"`) {
		t.Fatal("still bound after tpm-unwrap")
	}
}
