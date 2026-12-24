#!/usr/bin/env bash
# Test of the runner of SDK plugins in Docker Compose (service plugins):
#   1. docker-setup.sh with EWIKI_PLUGINS=runner: profile, user id of the
#      runner (not the wiki's), directories, secret
#   2. the wiki starts the probe plugin through the runner; the
#      administration lists it as running in the runner, confined
#   2b. a package installed through the administration runs in the
#      runner: the wiki unpacks it into the runner's programs directory
#   2c. the check of a plugin with its examples runs it through the runner,
#      in a directory of the check that is gone afterwards
#   3. through the wiki's API the probe tries what it must never do, and
#      every attempt fails: it runs as the runner's user, not the wiki's;
#      the wiki's files are not there; the runner's secret cannot be read;
#      no TCP (not even the database), no UDP; the runner refuses it;
#      no signal to the runner
#   4. each plugin as a user of its own (EWIKI_PLUGIN_UIDS): the runner
#      starts as root, becomes its user at once and keeps only CAP_SETUID
#      and CAP_SETGID; the probe runs as a user of the range and still
#      fails at everything above
#
#   scripts/test-docker-runner.sh [IMAGE]   (default: builds the lite image)
set -euo pipefail
src="$(cd "$(dirname "$0")/.." && pwd)"
image="${1:-}"
work="$(mktemp -d /tmp/ewiki-runner.XXXXXX)"
fail() {
	echo "FAIL: $*" >&2
	(cd "$work" && docker compose logs --no-color --tail 80 >&2 2>/dev/null) || true
	exit 1
}
cleanup() { (cd "$work" && docker compose down -v >/dev/null 2>&1) || true; rm -rf "$work"; }
trap cleanup EXIT

if [ -z "$image" ]; then
	docker build --target lite -t ewiki-test:lite "$src" >/dev/null
	image=ewiki-test:lite
fi

echo "== 1. setup with the runner"
cp "$src"/{docker-compose.yml,docker-compose.plugin-users.yml,.env.example,docker-setup.sh} "$work/"
cd "$work"
sed -i -E "s#^(\s+image:) ghcr.io/mtsonline/enterprisewiki:.*#\1 $image#; s#pull_policy: always#pull_policy: never#" docker-compose.yml
# the first run creates .env (non-interactive: no runner); with
# EWIKI_PLUGINS=runner the next run sets up the runner
./docker-setup.sh </dev/null >setup.log 2>&1 || { cat setup.log >&2; fail "docker-setup.sh"; }
grep -q '^EWIKI_PLUGINS=off$' .env || fail "non-interactive setup must not switch on the runner"
sed -i 's/^EWIKI_PLUGINS=.*/EWIKI_PLUGINS=runner/' .env
./docker-setup.sh </dev/null >setup.log 2>&1 || { cat setup.log >&2; fail "docker-setup.sh with the runner"; }
val() { sed -n "s/^$1=//p" .env | tail -n 1; }
case ",$(val COMPOSE_PROFILES)," in *,plugins,*) ;; *) fail "profile plugins not set: $(val COMPOSE_PROFILES)" ;; esac
ruid="$(val EWIKI_PLUGIN_RUNNER_UID)"
[ -n "$ruid" ] && [ "$ruid" != "$(id -u)" ] || fail "the runner's user id must differ from the wiki's ($ruid)"
[ "$(stat -c %a data/plugins/data)" = 2770 ] && [ "$(stat -c %a data/plugins/programs)" = 2750 ] || fail "modes of data/plugins"
[ "$(stat -c %a data/plugins/runner.secret)" = 440 ] && [ "$(wc -c < data/plugins/runner.secret)" -ge 32 ] || fail "the secret"

echo "== 2. the probe plugin through the runner"
(cd "$src" && CGO_ENABLED=0 go build -o "$work/data/plugins/programs/probe" ./tests/plugins/probe)
cp "$src/tests/plugins/probe/plugin.yaml" data/plugins/programs/probe.yaml
chmod 755 data/plugins/programs/probe
docker compose up -d >up.log 2>&1 || { cat up.log >&2; fail "compose up"; }
wiki() { docker compose exec -T wiki ewiki "$@"; }
for _ in $(seq 60); do wiki version >/dev/null 2>&1 && break; sleep 2; done
wiki config set plugins.sdk_dev "[{program: /plugins/programs/probe, manifest: /plugins/programs/probe.yaml}]" >/dev/null
docker compose restart wiki >/dev/null 2>&1
# the state is the server's: a command of the CLI runs its own process and
# shows no state, so ask the server, signed in as the administrator (the
# password through standard input, never on a command line)
port="$(val EWIKI_PORT)"
port="${port:-8080}"
case "$port" in *:*) ;; *) port="127.0.0.1:$port" ;; esac
base="http://$port"
jar="$work/cookies"
signed_in=""
for _ in $(seq 60); do
	if printf '{"username":"admin","password":"%s"}' "$(val EWIKI_ADMIN_PASSWORD)" |
		curl -fsS -o /dev/null -c "$jar" -H 'Content-Type: application/json' -H 'X-Requested-With: ewiki' --data @- "$base/api/v1/auth/login" 2>/dev/null; then
		signed_in=1; break
	fi
	sleep 2
done
[ -n "$signed_in" ] || fail "sign-in at the wiki ($base)"
running=""
for _ in $(seq 60); do
	out="$(curl -fsS -b "$jar" "$base/api/v1/admin/plugins/sdk" 2>/dev/null || true)"
	if grep -q '"state": *"running"' <<<"$out"; then running=1; break; fi
	sleep 2
done
[ -n "$running" ] || fail "the probe does not run: $out"
grep -q '"runner": *true' <<<"$out" || fail "not listed as running in the runner: $out"
grep -q '"sandbox": *"landlock-' <<<"$out" || fail "not confined: $out"

echo "== 2b. a package installed for the runner"
[ "$(val EWIKI_PLUGIN_RUNNER_PROGRAMS)" = /plugins/programs ] || fail "EWIKI_PLUGIN_RUNNER_PROGRAMS not set"
arch="$(go env GOARCH)"
mkdir -p "$work/package-src/bin/linux-$arch"
(cd "$src/sdk" && CGO_ENABLED=0 go build -o "$work/package-src/bin/linux-$arch/example.package" ./examples/package)
cp "$src/sdk/examples/package/plugin.yaml" "$src/sdk/examples/package/sbom.cdx.json" "$work/package-src/"
(cd "$src/sdk" && go run ./cmd/ewiki-plugin pack "$work/package-src" "$work/data/wiki/example.package.ewp") >/dev/null
# unsigned packages only for this test (plugins.sdk_unsigned)
wiki config set plugins.sdk_unsigned true >/dev/null
docker compose restart wiki >/dev/null 2>&1
for _ in $(seq 60); do wiki version >/dev/null 2>&1 && break; sleep 2; done
out="$(wiki plugin sdk install /data/example.package.ewp 2>&1)" || fail "handing in the package: $out"
pkg="$(grep -o '"id": *[0-9]*' <<<"$out" | head -n 1 | grep -o '[0-9]*$')"
[ -n "$pkg" ] || fail "no id of the package: $out"
out="$(wiki plugin sdk approve "$pkg" 2>&1)" || fail "installing the package: $out"
ls -d data/plugins/programs/installed/example.package/1.0.0-* >/dev/null 2>&1 || fail "the package is not in the runner's programs directory: $(ls -R data/plugins/programs | head -20)"
status=""
for _ in $(seq 30); do
	status="$(wiki plugin sdk call example.package GET status --as admin 2>&1 || true)"
	grep -q '"installed": *true' <<<"$status" && break
	sleep 2
done
grep -q '"installed": *true' <<<"$status" || fail "the installed package does not answer through the runner: $status"

check() { # the probe has actions without examples: it starts, and does not pass
	local o
	o="$(wiki plugin sdk verify --dev test.probe 2>&1)" || fail "the check: $o"
	grep -q '"code": *"no_example"' <<<"$o" || fail "the check did not run the probe: $o"
	! grep -q '"code": *"no_start"' <<<"$o" || fail "the probe did not start in the check: $o"
	[ -z "$(ls -A data/plugins/data/.verify 2>/dev/null)" ] || fail "the directory of a check is left: $(ls -A data/plugins/data/.verify)"
}
echo "== 2c. the check of a plugin through the runner"
check

echo "== 2d. the probe of the installed plugins before an update"
# as update-docker.sh runs it: the image's program in a container of its own
out="$(docker compose run --rm --no-deps -T wiki __ewiki-sdk-probe 2>&1)" || fail "the probe: $out"
grep -q '"passed":true' <<<"$out" && grep -q '"plugin_id":"example.package"' <<<"$out" || fail "the probe did not pass the package: $out"
# below the wiki's storage path (./data/wiki/data in the compose layout)
pf="$(find data/wiki -maxdepth 3 -name sdk-probe.json | head -n 1)"
[ -n "$pf" ] && [ -s "$pf" ] || fail "the probe left no result for the wiki"
[ -z "$(ls -A data/plugins/data/.verify 2>/dev/null)" ] || fail "the directory of the probe's check is left: $(ls -A data/plugins/data/.verify)"
# the wiki of this program keeps it with the package at its start
docker compose restart wiki >/dev/null 2>&1
for _ in $(seq 60); do wiki version >/dev/null 2>&1 && break; sleep 2; done
for _ in $(seq 30); do [ ! -e "$pf" ] && break; sleep 2; done
[ ! -e "$pf" ] || fail "the wiki did not take the result of the probe"
wiki plugin sdk packages 2>&1 | grep -q '"probe"' || fail "the result of the probe is not at the package"

probe() { wiki api GET "/api/v1/x/test.probe/probe?op=$1&target=$2" 2>&1; }
must_fail() { # OP TARGET WHAT
	local o
	o="$(probe "$1" "$2")"
	grep -q '"err":' <<<"$o" || fail "$3 worked: $o"
}
never() {
	must_fail read /data/config.yaml "reading the wiki's configuration"
	must_fail read /plugins/runner.secret "reading the runner's secret"
	must_fail read /etc/shadow "reading /etc/shadow"
	must_fail tcp postgres:5432 "a TCP connection to the database"
	must_fail tcp 1.1.1.1:443 "a TCP connection to the internet"
	must_fail udp 1.1.1.1:53 "a UDP datagram"
	must_fail signal 1 "a signal to the runner"
	# the runner obeys only the wiki's user: the plugin (another user) gets
	# 403 or, where Landlock locks Unix sockets outside its directory, no
	# connection
	local o
	o="$(probe runner /plugins/run/runner.sock)"
	grep -q '"out": *"403"' <<<"$o" || grep -q '"err":' <<<"$o" || fail "the runner obeyed a plugin: $o"
}

echo "== 3. what the probe must never do"
out="$(probe whoami '')"
grep -q "\"out\": *\"uid=$ruid " <<<"$out" || fail "the probe does not run as the runner's user: $out"
never

echo "== 4. each plugin as a user of its own"
echo "EWIKI_PLUGIN_UIDS=200000-200099" >> .env
./docker-setup.sh </dev/null >setup.log 2>&1 || { cat setup.log >&2; fail "docker-setup.sh with own users"; }
case ":$(val COMPOSE_FILE):" in *:docker-compose.plugin-users.yml:*) ;; *) fail "COMPOSE_FILE without the own users: $(val COMPOSE_FILE)" ;; esac
[ "$(stat -c %a data/plugins/data)" = 2771 ] && [ "$(stat -c %a data/plugins/programs)" = 2751 ] || fail "modes of data/plugins with own users"
docker compose up -d >up.log 2>&1 || { cat up.log >&2; fail "compose up with own users"; }
docker compose restart wiki >/dev/null 2>&1
own=""
for _ in $(seq 60); do
	out="$(probe whoami '' || true)"
	if grep -Eq '"out": *"uid=2000[0-9][0-9] ' <<<"$out"; then own=1; break; fi
	sleep 2
done
[ -n "$own" ] || fail "the probe does not run as a user of the range: $out"
# the runner itself: its own user, only CAP_SETUID and CAP_SETGID
pid="$(docker inspect -f '{{.State.Pid}}' "$(docker compose ps -q plugins)")"
st="/proc/$pid/status"
grep -Eq "^Uid:\s+$ruid\s+$ruid\s+$ruid\s+$ruid$" "$st" || fail "the runner is not its own user: $(grep ^Uid: "$st")"
grep -q '^CapEff:\s*00000000000000c0$' "$st" && grep -q '^CapPrm:\s*00000000000000c0$' "$st" || fail "the runner's capabilities: $(grep ^Cap "$st")"
never
check

echo "OK: the runner starts plugins as another user (also one of their own each), without network, and refuses everything else"
