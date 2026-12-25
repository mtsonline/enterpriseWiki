package pluginmgr

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestUpdateScriptProbe: scripts/update.sh probes the installed SDK plugins
// with the new program before it backs up and switches over. A plugin that
// does not pass stops the update and the running version stays; with
// --plugins-off the update goes on and that plugin is switched off after
// the restart. The commands around it (sudo, systemctl, curl, pg_dump) are
// stand-ins that log their calls; git and the scripts are real.
func TestUpdateScriptProbe(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the script runs on Linux hosts")
	}
	for _, c := range []string{"bash", "git"} {
		if _, err := exec.LookPath(c); err != nil {
			t.Skip("no " + c)
		}
	}
	script, err := os.ReadFile("../../scripts/update.sh")
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		code      int
		out, logs string
		program   string // what bin/ewiki is afterwards
		head      string // the commit checked out afterwards
		running   string // the commit of the running version
	}
	run := func(t *testing.T, probe string, args ...string) result {
		t.Helper()
		base := t.TempDir()
		dir, origin, fake := filepath.Join(base, "wiki"), filepath.Join(base, "origin.git"), filepath.Join(base, "fake")
		calls := filepath.Join(base, "calls")
		git := func(d string, a ...string) string {
			t.Helper()
			cmd := exec.Command("git", a...)
			cmd.Dir = d
			cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("git %v: %v\n%s", a, err, out)
			}
			return strings.TrimSpace(string(out))
		}
		write := func(p, s string, mode os.FileMode) {
			t.Helper()
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(s), mode); err != nil {
				t.Fatal(err)
			}
		}
		// the installation: a checkout with the running program
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		git(base, "init", "-q", "--bare", origin)
		git(dir, "init", "-q")
		write(filepath.Join(dir, "scripts", "update.sh"), string(script), 0o755)
		write(filepath.Join(dir, "scripts", "build.sh"), "#!/usr/bin/env bash\necho old build\n", 0o755)
		write(filepath.Join(dir, ".gitignore"), "bin/\nbackups/\n.env\nconfig.yaml\n", 0o644)
		git(dir, "add", ".")
		git(dir, "commit", "-q", "-m", "running")
		running := git(dir, "rev-parse", "HEAD")
		// the release: its build makes a program that answers the probe
		// with the exit code of FAKE_PROBE and logs every other call
		program := `#!/usr/bin/env bash
case "$1" in
version) echo "ewiki v2.0.0 (new)" ;;
__ewiki-sdk-probe) echo '{"passed":false}'; [ "${FAKE_PROBE:-0}" = 0 ] || echo "probe: acme.board 1.0.0 (package 7): NOT PASSED" >&2; exit "${FAKE_PROBE:-0}" ;;
--config) shift 2; case "$*" in "config get server.listen") echo 127.0.0.1:8080 ;; *) echo "new program: $*" >> "$FAKE_CALLS" ;; esac ;;
esac
`
		write(filepath.Join(dir, "scripts", "build.sh"), "#!/usr/bin/env bash\ncat > \"$EWIKI_BUILD_OUT\" <<'P'\n"+program+"P\nchmod 755 \"$EWIKI_BUILD_OUT\"\n", 0o755)
		git(dir, "add", ".")
		git(dir, "commit", "-q", "-m", "release")
		git(dir, "tag", "v2.0.0")
		git(dir, "remote", "add", "origin", origin)
		git(dir, "push", "-q", "origin", "HEAD:refs/heads/main", "--tags")
		git(dir, "-c", "advice.detachedHead=false", "checkout", "-q", running)
		write(filepath.Join(dir, "bin", "ewiki"), "#!/bin/sh\necho old program\n", 0o755)
		write(filepath.Join(dir, ".env"), "EWIKI_DATABASE_URL=postgres://ewiki@localhost/ewiki\n", 0o600)
		write(filepath.Join(dir, "config.yaml"), "server: {}\n", 0o600)
		// stand-ins
		write(filepath.Join(fake, "sudo"), "#!/usr/bin/env bash\n[ \"$1\" = -u ] && shift 2\nexec \"$@\"\n", 0o755)
		for _, c := range []string{"systemctl", "pg_dump", "psql"} {
			write(filepath.Join(fake, c), "#!/bin/sh\necho \""+c+" $*\" >> \"$FAKE_CALLS\"\n", 0o755)
		}
		write(filepath.Join(fake, "curl"), "#!/bin/sh\nexit 0\n", 0o755)
		cmd := exec.Command("bash", append([]string{filepath.Join(dir, "scripts", "update.sh")}, args...)...)
		cmd.Env = append(os.Environ(), "PATH="+fake+":"+os.Getenv("PATH"), "FAKE_CALLS="+calls, "FAKE_PROBE="+probe)
		out, _ := cmd.CombinedOutput()
		logs, _ := os.ReadFile(calls)
		prog, _ := os.ReadFile(filepath.Join(dir, "bin", "ewiki"))
		return result{cmd.ProcessState.ExitCode(), string(out), string(logs), string(prog), git(dir, "rev-parse", "HEAD"), running}
	}

	t.Run("passes", func(t *testing.T) {
		r := run(t, "0")
		if r.code != 0 || !strings.Contains(r.out, "probing the installed SDK plugins") || !strings.Contains(r.program, "__ewiki-sdk-probe") ||
			!strings.Contains(r.logs, "pg_dump") || strings.Contains(r.logs, "disable") {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("a plugin does not pass", func(t *testing.T) {
		r := run(t, "1")
		if r.code == 0 || !strings.Contains(r.out, "keeping the running version") || r.program != "#!/bin/sh\necho old program\n" ||
			strings.Contains(r.logs, "pg_dump") || strings.Contains(r.logs, "systemctl") || r.head != r.running {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("the probe cannot run", func(t *testing.T) {
		r := run(t, "2", "--plugins-off")
		if r.code == 0 || !strings.Contains(r.out, "could not run") || strings.Contains(r.logs, "systemctl") {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("--plugins-off", func(t *testing.T) {
		r := run(t, "1", "--plugins-off")
		if r.code != 0 || !strings.Contains(r.logs, "new program: plugin sdk disable 7") || !strings.Contains(r.out, "switched off the SDK plugin of package 7") ||
			!strings.Contains(r.program, "__ewiki-sdk-probe") {
			t.Fatalf("%+v", r)
		}
		// switched off only after the backup and the restart
		if strings.Index(r.logs, "disable") < strings.Index(r.logs, "systemctl restart") {
			t.Fatalf("order: %s", r.logs)
		}
	})
}
