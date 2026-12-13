package cli

// Commands of the backup of the key file (key management K4b): making a
// backup and the test run go through the API (as the person given with
// --as); restoring the key file works on the server without the wiki
// (secrets restore-key; approved by the project owner on 05.12.2026 as an
// exception to the way through the API: without the key file the wiki
// cannot start). Binding the key file to the TPM and undoing it work on
// the file as well (secrets tpm-wrap, tpm-unwrap; approved by the project
// owner on 06.12.2026); whether a backup of the keys exists is asked
// through the API.

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/app"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/keys"
	"github.com/mtsonline/enterprisewiki/internal/secrets"
)

// backupPasswordEnv may hold the recovery password (else the first line of
// the standard input): never on the command line, where others could see it.
const backupPasswordEnv = "EWIKI_BACKUP_PASSWORD" // #nosec G101 -- the name of a variable, not a password

// stdinLines reads the non-empty lines of the standard input.
func (e *env) stdinLines() []string {
	var out []string
	sc := bufio.NewScanner(e.stdin)
	for sc.Scan() {
		if l := strings.TrimSpace(sc.Text()); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// backupPassword reads the recovery password.
func (e *env) backupPassword() (string, error) {
	if pw := os.Getenv(backupPasswordEnv); pw != "" {
		return pw, nil
	}
	sc := bufio.NewScanner(e.stdin)
	if sc.Scan() && sc.Text() != "" {
		return sc.Text(), nil
	}
	return "", fmt.Errorf("give the recovery password in %s or on the first line of the standard input", backupPasswordEnv)
}

// keysCmd: the hand-written commands under "keys" (the others come from the
// action register).
func (e *env) keysCmd(args []string) error {
	if len(args) < 2 || args[0] != "backup" {
		return errUnknownCommand
	}
	fs := flag.NewFlagSet("keys backup", flag.ContinueOnError)
	as := fs.String("as", "", "act as this user (the person who asked for the backup)")
	shares := fs.Bool("shares", false, "test: read the shares from the standard input, one per line")
	sub, rest := args[1], args[2:]
	var pos []string
	for len(rest) > 0 {
		if err := fs.Parse(rest); err != nil {
			return err
		}
		rest = fs.Args()
		if len(rest) > 0 {
			pos, rest = append(pos, rest[0]), rest[1:]
		}
	}
	switch sub {
	case "make":
		// ewiki --as NAME keys backup make ID [FILE]
		if len(pos) < 1 || len(pos) > 2 {
			return errors.New("usage: ewiki keys backup make ID [FILE] [--as USER]")
		}
		var made keys.MadeBackup
		body := map[string]string{}
		if len(pos) == 2 {
			pw, err := e.backupPassword()
			if err != nil {
				return err
			}
			body["password"] = pw
		}
		if err := e.callJSON("POST", "/api/v1/admin/keys/requests/"+pos[0]+"/backup", body, *as, &made); err != nil {
			return err
		}
		if made.File != "" {
			if len(pos) < 2 {
				return errors.New("name the FILE the backup is written to")
			}
			if err := os.WriteFile(pos[1], []byte(made.File), 0o600); err != nil {
				return err
			}
			e.printf("backup written to %s (fingerprint %s); keep it apart from the database backups\n", pos[1], made.Backup.Fingerprint)
			return nil
		}
		for i, s := range made.Shares {
			e.printf("share %d of %d: %s\n", i+1, len(made.Shares), s)
		}
		e.printf("any %d of the shares give the key file back (fingerprint %s); give each to another person\n", *made.Backup.Threshold, made.Backup.Fingerprint)
		return nil
	case "test":
		// ewiki keys backup test FILE | --shares
		body := map[string]any{}
		switch {
		case *shares && len(pos) == 0:
			body["shares"] = e.stdinLines()
		case !*shares && len(pos) == 1:
			b, err := os.ReadFile(pos[0]) // #nosec G304 -- the file the operator names
			if err != nil {
				return err
			}
			pw, err := e.backupPassword()
			if err != nil {
				return err
			}
			body["file"], body["password"] = string(b), pw
		default:
			return errors.New("usage: ewiki keys backup test FILE | --shares [--as USER]")
		}
		var res struct {
			Fingerprint string `json:"fingerprint"`
		}
		if err := e.callJSON("POST", "/api/v1/admin/keys/backup/test", body, *as, &res); err != nil {
			return err
		}
		e.printf("the backup holds the keys in use (fingerprint %s); nothing was changed\n", res.Fingerprint)
		return nil
	}
	return errUnknownCommand
}

// callJSON calls the API with a JSON body and decodes the answer.
func (e *env) callJSON(method, path string, in any, as string, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	code, raw, _, err := e.callType(method, path, body, "application/json", as)
	if err != nil {
		return err
	}
	if code >= 400 {
		e.ewrite(raw) //nolint:errcheck
		return fmt.Errorf("HTTP %d", code)
	}
	return json.Unmarshal(raw, out)
}

// secretsCmd: secrets restore-key FILE | --shares writes the key file of
// the vault from a backup (where secrets.key_file says), on the server and
// without the wiki; it never replaces a key file. With the password of
// secrets.password_env set, the new key file is wrapped with it.
func (e *env) secretsCmd(args []string) error {
	if len(args) == 1 && (args[0] == "tpm-wrap" || args[0] == "tpm-unwrap") {
		return e.secretsTPM(args[0] == "tpm-wrap")
	}
	if len(args) == 0 || args[0] != "restore-key" {
		return errUnknownCommand
	}
	usage := errors.New("usage: ewiki secrets restore-key FILE | --shares")
	var material []byte
	var err error
	switch {
	case len(args) == 2 && args[1] == "--shares":
		material, err = keys.BackupMaterial("", "", e.stdinLines())
	case len(args) == 2:
		b, rerr := os.ReadFile(args[1]) // #nosec G304 -- the file the operator names
		if rerr != nil {
			return rerr
		}
		pw, perr := e.backupPassword()
		if perr != nil {
			return perr
		}
		material, err = keys.BackupMaterial(string(b), pw, nil)
	default:
		return usage
	}
	if err != nil {
		return err
	}
	// as the wiki finds it: next to config.yaml, with the variables of .env
	root := filepath.Dir(e.configPath)
	_ = config.LoadDotEnv(filepath.Join(root, ".env"))
	st, err := config.Open(e.configPath)
	if err != nil {
		return err
	}
	c := st.Get()
	path := app.SecretsKeyFile(c, root)
	envName := c.Secrets.PasswordEnv
	if envName == "" {
		envName = "EWIKI_SECRETS_PASSWORD"
	}
	if err := secrets.RestoreKeyFile(path, material, os.Getenv(envName)); err != nil {
		return err
	}
	e.printf("key file written to %s (fingerprint %s); start the wiki\n", path, secrets.FingerprintOf(material))
	return nil
}

// secretsTPM: secrets tpm-wrap binds the key file of the vault to the TPM
// named in secrets.tpm, secrets tpm-unwrap undoes it (before moving to
// other hardware). Binding needs a backup of exactly these keys: when the
// server breaks, the TPM and with it the key file are gone.
func (e *env) secretsTPM(wrap bool) error {
	root := filepath.Dir(e.configPath)
	_ = config.LoadDotEnv(filepath.Join(root, ".env"))
	st, err := config.Open(e.configPath)
	if err != nil {
		return err
	}
	c := st.Get()
	if c.Secrets.TPM == "" {
		return errors.New("set secrets.tpm in config.yaml (for example /dev/tpmrm0) first")
	}
	path := app.SecretsKeyFile(c, root)
	envName := c.Secrets.PasswordEnv
	if envName == "" {
		envName = "EWIKI_SECRETS_PASSWORD"
	}
	pw := os.Getenv(envName)
	if !wrap {
		fp, err := secrets.TPMUnwrapKeyFile(path, c.Secrets.TPM, pw)
		if err != nil {
			return err
		}
		e.printf("the key file %s is no longer bound to the TPM (fingerprint %s)\n", path, fp)
		return nil
	}
	var status struct {
		Fingerprint string `json:"fingerprint"`
		Current     bool   `json:"current"`
	}
	if err := e.callJSON("GET", "/api/v1/admin/keys/backup", nil, "", &status); err != nil {
		return err
	}
	if !status.Current {
		return errors.New("there is no backup of the keys in use: make one under Keys and certificates (ewiki keys backup make) first")
	}
	// the file must hold the keys the backup is of
	box, err := secrets.LoadTPM(secrets.ModePlain, path, pw, c.Secrets.TPM, false)
	if err != nil {
		return err
	}
	if box.Fingerprint() != status.Fingerprint {
		return fmt.Errorf("the key file %s holds other keys (%s) than the running wiki (%s)", path, box.Fingerprint(), status.Fingerprint)
	}
	fp, err := secrets.TPMWrapKeyFile(path, c.Secrets.TPM, pw)
	if err != nil {
		return err
	}
	e.printf("the key file %s is bound to the TPM %s (fingerprint %s); copies of the old file elsewhere stay readable – delete them\n",
		path, c.Secrets.TPM, fp)
	return nil
}
