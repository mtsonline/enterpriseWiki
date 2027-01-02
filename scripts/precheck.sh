#!/usr/bin/env bash
# Local check before a pull request: the checks of the CI, in the order that
# finds mistakes fastest. Quick checks first (about 3 minutes, stop at the
# first mistake), then the long ones, side by side where the machine allows.
#
#   scripts/precheck.sh                 # fast + go + e2e (what most changes need)
#   scripts/precheck.sh fast            # only the quick checks
#   scripts/precheck.sh fast go         # quick checks and all Go tests
#   scripts/precheck.sh all             # fast go e2e security docker
#   scripts/precheck.sh a11y            # only the quick accessibility run (a few minutes)
#
# Parts:
#   fast      gofmt, generated plugin imports, go vet, staticcheck, plugin contract,
#             the Pro plugins (tools/procheck, tests/pro/test.sh pro),
#             licences, documentation, traps
#             fit, npm release age, build, typecheck and unit tests of the
#             frontend
#   go        all Go tests with the race detector against PostgreSQL, the
#             server tests in three parts (each its own database),
#             and the Pro plugins in a wiki of their own (tests/pro/wiki.sh)
#   e2e       build, a fresh wiki, all browser tests with axe, every action
#             of the interface used (tools/uicoverage)
#   a11y      build, a fresh wiki, axe and the overlap check on the key pages
#             at three widths, light and dark, with the skip link focused
#             (web/tests/a11y-quick.mjs; a part of e2e as well, so not in all)
#   security  govulncheck, gosec, npm audit
#   docker    images and the Docker tests of the CI (needs a running Docker)
#
# Needs: Go, Node, a PostgreSQL user that may create databases:
#   EWIKI_PRECHECK_PG=postgres://wiki:wiki@localhost:5432   (default)
# Optional: EWIKI_PRECHECK_PORT (default 18080; a11y uses the port after it),
# EWIKI_PRECHECK_JOBS (parallel
# long parts, default: number of CPUs, at most 4),
# EWIKI_PRECHECK_GO_PARTS (the parts of "go", default "1 2 3 0 pro": three
# shards of internal/server, the other packages and the Pro plugins in a
# wiki; a slow machine can run them in two calls, each part green once).
set -euo pipefail
cd "$(dirname "$0")/.."

PG="${EWIKI_PRECHECK_PG:-postgres://wiki:wiki@localhost:5432}"
PORT="${EWIKI_PRECHECK_PORT:-18080}"
CPUS="$(nproc 2>/dev/null || echo 2)"
JOBS="${EWIKI_PRECHECK_JOBS:-$(( CPUS > 4 ? 4 : CPUS ))}"
WORK="$(mktemp -d /tmp/ewiki-precheck.XXXXXX)"
ADMIN_PW='Precheck-Passw0rd!'
export GOFLAGS="${GOFLAGS:-}"

parts=("$@")
[ ${#parts[@]} -eq 0 ] && parts=(fast go e2e)
[ "${parts[*]}" = all ] && parts=(fast go e2e security docker)
want() { local p; for p in "${parts[@]}"; do [ "$p" = "$1" ] && return 0; done; return 1; }

start=$(date +%s)
say() { printf '\n== %s (%ds)\n' "$*" $(( $(date +%s) - start )); }
fail() { printf '\nFAILED: %s\n' "$*" >&2; exit 1; }

# psql against the maintenance database of the PostgreSQL server
pgq() { psql -q "$PG/postgres?sslmode=disable" -c "$1" >/dev/null; }
newdb() { pgq "DROP DATABASE IF EXISTS $1" && pgq "CREATE DATABASE $1"; }
pids=()
# stops a part with everything it started (go test runs test binaries)
killtree() {
	local c
	for c in $(pgrep -P "$1" 2>/dev/null); do killtree "$c"; done
	kill "$1" 2>/dev/null || true
}
cleanup() {
	local p
	for p in "${pids[@]}"; do killtree "$p"; done
	# databases of parts that were stopped early
	for p in $(psql -Atq "$PG/postgres?sslmode=disable" -c "SELECT datname FROM pg_database WHERE datname LIKE 'ewiki_precheck_%_$$'" 2>/dev/null); do
		pgq "DROP DATABASE IF EXISTS $p" || true
	done
}
trap cleanup EXIT

# ---------------------------------------------------------------- fast
if want fast; then
	say "quick checks"
	out="$(gofmt -l . | grep -v '^web/node_modules/' || true)"
	[ -z "$out" ] || fail "gofmt: $out"
	out="$(git ls-files -s | awk '$1 == "120000" {print $4}')"
	[ -z "$out" ] || fail "symbolic links in the repository (they point into one machine): $out"
	go run ./tools/genplugins && git diff --quiet -- plugins/all || fail "generated plugin imports changed (go run ./tools/genplugins; commit plugins/all)"
	go vet ./... || fail "go vet"
	# staticcheck with the Go of the repository, as gosec (staticcheck.conf)
	GOTOOLCHAIN="$(go env GOVERSION)" go run honnef.co/go/tools/cmd/staticcheck@latest ./... || fail "staticcheck"
	(cd sdk && go vet ./... && go test -count=1 ./... && go run ./tools/protocheck && go run ./tools/protogen -check) || fail "plugin contract (sdk tests, sdk/tools/protocheck, protogen)"
	# the Pro plugins: kept apart from the core, built and tested against the SDK
	go run ./tools/procheck || fail "Pro plugins and core mixed, or a license not allowed (tools/procheck)"
	newdb "ewiki_precheck_prosdk_$$"
	EWIKI_PRO_TEST_DB="$PG/ewiki_precheck_prosdk_$$?sslmode=disable" tests/pro/test.sh pro || fail "Pro plugins (tests/pro/test.sh pro)"
	pgq "DROP DATABASE IF EXISTS ewiki_precheck_prosdk_$$"
	go run ./tools/notices -check || fail "licences (tools/notices)"
	go run ./tools/docscheck || fail "documentation (tools/docscheck)"
	go run ./tools/traps -fit || fail "a trap no longer fits the code (tools/traps -fit)"
	if git rev-parse -q --verify origin/main >/dev/null; then
		git show origin/main:web/package-lock.json > "$WORK/old-lock.json"
		go run ./tools/releaseage -old "$WORK/old-lock.json" -new web/package-lock.json || fail "npm versions younger than 3 days (tools/releaseage)"
	fi
	(cd web && node build.mjs > "$WORK/web-build.log" 2>&1) || { tail -n 30 "$WORK/web-build.log"; fail "build of the frontend"; }
	(cd web && npm run -s typecheck) || fail "typecheck of the frontend"
	(cd web && npm run -s test:unit > "$WORK/unit.log" 2>&1) || { tail -n 40 "$WORK/unit.log"; fail "unit tests of the frontend"; }
fi

# ---------------------------------------------------------------- long parts, side by side
# each runs in the background with its own log; at most $JOBS at a time
long=()
run() { # name, command...
	local name="$1"; shift
	while [ "$(jobs -rp | wc -l)" -ge "$JOBS" ]; do sleep 2; done
	( "$@" > "$WORK/$name.log" 2>&1; echo $? > "$WORK/$name.status" ) &
	pids+=($!)
	long+=("$name")
}

gotest() { # shard
	local shard="$1" db="ewiki_precheck_s$1_$$" rc=0
	newdb "$db"
	export EWIKI_TEST_DATABASE_URL="$PG/$db?sslmode=disable"
	if [ "$shard" = 0 ]; then
		# shellcheck disable=SC2046
		go test -race -count=1 -timeout 60m $(go list ./... | grep -v '/internal/server$') || rc=$?
	else
		go test -race -count=1 -timeout 60m -run "$(go run ./tools/testshard -shard "$shard" -of 3 ./internal/server)" ./internal/server || rc=$?
	fi
	pgq "DROP DATABASE IF EXISTS $db" || true
	return "$rc"
}

# a fresh wiki for the browser tests: name, port; sets srv (its PID)
startwiki() {
	local db="ewiki_precheck_$1_$$" dir="$WORK/$1" port="$2"
	newdb "$db"
	mkdir -p "$dir"
	export EWIKI_CONFIG="$dir/config.yaml" EWIKI_DATABASE_URL="$PG/$db?sslmode=disable" EWIKI_ADMIN_PASSWORD="$ADMIN_PW"
	./bin/ewiki setup --non-interactive
	./bin/ewiki config set server.listen ":$port"
	./bin/ewiki config set server.base_url "http://localhost:$port"
	./bin/ewiki config set webhooks.allow_private true
	./bin/ewiki config set feeds.allow_private true
	# the vault in its strongest mode, so the browser tests use it for real
	# (sealing, storing again, the key backup)
	./bin/ewiki config set secrets.mode pq
	# an import file in the import folder of the server (browser test)
	mkdir -p "$dir/imports"
	cp web/tests/fixtures/space.ewikiimport "$dir/imports/"
	./bin/ewiki config set import.dir "$dir/imports"
	# the SDK's example plugin in the development mode (browser test)
	[ "$1" = wiki ] && tests/plugins/sdk-dev.sh "$dir/sdk"
	# a second node of the cluster (browser test: Administration -> Cluster)
	[ "$1" = wiki ] && tests/cluster/join-node.sh
	./bin/ewiki serve > "$dir/server.log" 2>&1 &
	srv=$!
	for _ in $(seq 1 60); do curl -fs "http://localhost:$port/readyz" >/dev/null && break; sleep 1; done
}

e2e() {
	local db="ewiki_precheck_wiki_$$" dir="$WORK/wiki" srv
	# a real CrowdSec for its page in the administration (as in the CI);
	# the programs are downloaded once to /tmp/ewiki-crowdsec-cache
	local cs="$WORK/crowdsec"
	EWIKI_CROWDSEC_WORK="$cs" EWIKI_CROWDSEC_CACHE=/tmp/ewiki-crowdsec-cache EWIKI_CROWDSEC_PORT=$((PORT + 1000)) \
		tests/crowdsec/start.sh > "$WORK/crowdsec.env" || return 1
	# shellcheck disable=SC1091
	. "$WORK/crowdsec.env"
	startwiki wiki "$PORT"
	local rc=0
	(cd web && EWIKI_E2E_URL="http://localhost:$PORT" EWIKI_E2E_USER=admin EWIKI_E2E_PASSWORD="$ADMIN_PW" \
		EWIKI_E2E_REQUIRE_AXE=1 EWIKI_E2E_UI_REQUESTS="$dir/ui-requests.json" EWIKI_E2E_SDK_PACKAGE="$dir/sdk/example.package.ewp" npm run -s test:e2e) || rc=$?
	[ "$rc" = 0 ] && { go run ./tools/uicoverage -requests "$dir/ui-requests.json" || rc=$?; }
	kill "$srv" 2>/dev/null || true
	EWIKI_CROWDSEC_WORK="$cs" tests/crowdsec/start.sh stop
	[ "$rc" = 0 ] || { echo "--- server log"; tail -n 80 "$dir/server.log"; }
	pgq "DROP DATABASE IF EXISTS $db" || true
	return "$rc"
}

a11y() {
	local port=$((PORT + 1)) db="ewiki_precheck_a11y_$$" dir="$WORK/a11y" srv
	startwiki a11y "$port"
	local rc=0
	(cd web && EWIKI_E2E_URL="http://localhost:$port" EWIKI_E2E_USER=admin EWIKI_E2E_PASSWORD="$ADMIN_PW" npm run -s test:a11y) || rc=$?
	kill "$srv" 2>/dev/null || true
	[ "$rc" = 0 ] || { echo "--- server log"; tail -n 80 "$dir/server.log"; }
	pgq "DROP DATABASE IF EXISTS $db" || true
	return "$rc"
}

# the Pro plugins in a real wiki of their own (tests/pro/wiki.sh), as in the
# CI job "Pro plugins"
prowiki() {
	local db="ewiki_precheck_pro_$$" rc=0
	newdb "$db"
	EWIKI_PRO_WIKI_DB="$PG/$db?sslmode=disable" EWIKI_PRO_PORT=$((PORT + 9)) EWIKI_BIN=bin/ewiki tests/pro/wiki.sh pro || rc=$?
	pgq "DROP DATABASE IF EXISTS $db" || true
	return "$rc"
}

security() {
	scripts/govulncheck.sh
	# gosec with the Go of the repository: with the minimum of the tool (an
	# older Go) it cannot load the packages and checks nothing
	GOTOOLCHAIN="$(go env GOVERSION)" go run github.com/securego/gosec/v2/cmd/gosec@latest -quiet -exclude-generated -exclude-dir=web -conf .gosec.json ./...
	(cd web && npm audit --audit-level=low)
}

dockertests() {
	docker info >/dev/null 2>&1 || { echo "Docker is not running"; return 1; }
	docker build --target lite -t enterprisewiki:ci .
	docker build --target pkcs11 -t enterprisewiki-pkcs11:ci .
	scripts/test-docker-plugins.sh
	scripts/test-docker-proxy.sh enterprisewiki:ci
	scripts/test-docker-runner.sh enterprisewiki:ci
	if [ "$(id -u)" = 0 ]; then scripts/test-docker-setup-root.sh enterprisewiki:ci; else sudo scripts/test-docker-setup-root.sh enterprisewiki:ci; fi
}

# build once before the long parts: a build while Go tests compile (the
# frontend is embedded) would break them
if want go || want e2e || want a11y; then
	say "build"
	./scripts/build.sh > "$WORK/build.log" 2>&1 || { tail -n 40 "$WORK/build.log"; fail "build"; }
fi

if want go; then
	# a real OpenBao for the key store (TestRealOpenBao), as in the CI;
	# without Docker that test is skipped
	if docker info >/dev/null 2>&1; then
		if EWIKI_OPENBAO_WORK="$WORK/openbao" tests/keystores/start.sh > "$WORK/openbao.env" 2> "$WORK/openbao.log"; then
			# shellcheck disable=SC1091
			. "$WORK/openbao.env"
		else
			echo "OpenBao did not start: TestRealOpenBao is skipped (see $WORK/openbao.log)"
		fi
		# a time-stamping authority after RFC 3161 (TestRealTSA)
		if EWIKI_TSA_WORK="$WORK/tsa" tests/keystores/tsa.sh > "$WORK/tsa.env" 2> "$WORK/tsa.log"; then
			# shellcheck disable=SC1091
			. "$WORK/tsa.env"
		else
			echo "The time-stamping authority did not start: TestRealTSA is skipped (see $WORK/tsa.log)"
		fi
		# two software TPMs (TestRealTPM, TestRealTPMKeyFile)
		if EWIKI_TPM_WORK="$WORK/tpm" tests/keystores/tpm.sh > "$WORK/tpm.env" 2> "$WORK/tpm.log"; then
			# shellcheck disable=SC1091
			. "$WORK/tpm.env"
		else
			echo "The software TPMs did not start: TestRealTPM is skipped (see $WORK/tpm.log)"
		fi
		# S3 storage with object lock (TestRealObjectLock, TestRealS3Lock)
		if EWIKI_S3_WORK="$WORK/s3lock" tests/keystores/s3lock.sh > "$WORK/s3lock.env" 2> "$WORK/s3lock.log"; then
			# shellcheck disable=SC1091
			. "$WORK/s3lock.env"
		else
			echo "The S3 storage did not start: TestRealS3Lock is skipped (see $WORK/s3lock.log)"
		fi
		# Bitcoin Core (regtest) and the OpenTimestamps calendar (TestRealOTS)
		if EWIKI_OTS_WORK="$WORK/ots" tests/keystores/ots.sh > "$WORK/ots.env" 2> "$WORK/ots.log"; then
			# shellcheck disable=SC1091
			. "$WORK/ots.env"
		else
			echo "The OpenTimestamps calendar did not start: TestRealOTS is skipped (see $WORK/ots.log)"
		fi
		# SoftHSM with ML-DSA and the helper ewiki-pkcs11 (TestRealPKCS11)
		if EWIKI_PKCS11_WORK="$WORK/pkcs11" tests/keystores/pkcs11.sh > "$WORK/pkcs11.env" 2> "$WORK/pkcs11.log"; then
			# shellcheck disable=SC1091
			. "$WORK/pkcs11.env"
		else
			echo "SoftHSM did not start: TestRealPKCS11 is skipped (see $WORK/pkcs11.log)"
		fi
	fi
	goparts="${EWIKI_PRECHECK_GO_PARTS:-1 2 3 0 pro}"
	say "Go tests (race detector), parts $goparts, $JOBS at a time"
	# the browser tests are the longest part: start them first
	want e2e && run e2e e2e
	for s in $goparts; do
		case "$s" in
		0 | 1 | 2 | 3) run "go-$s" gotest "$s" ;;
		pro) run pro prowiki ;;
		*) echo "EWIKI_PRECHECK_GO_PARTS: unknown part $s" >&2; exit 2 ;;
		esac
	done
elif want e2e; then
	run e2e e2e
fi
want a11y && run a11y a11y
want security && run security security
want docker && run docker dockertests

if [ ${#long[@]} -gt 0 ]; then
	say "waiting for: ${long[*]} (logs in $WORK)"
	wait || true
	want go && tests/keystores/start.sh stop && tests/keystores/pkcs11.sh stop && tests/keystores/tsa.sh stop && tests/keystores/ots.sh stop && tests/keystores/s3lock.sh stop && EWIKI_TPM_WORK="$WORK/tpm" tests/keystores/tpm.sh stop
	bad=()
	for n in "${long[@]}"; do
		[ "$(cat "$WORK/$n.status" 2>/dev/null || echo 1)" = 0 ] || bad+=("$n")
	done
	for n in "${bad[@]}"; do
		printf '\n--- %s (last lines of %s)\n' "$n" "$WORK/$n.log"
		grep -E -- '^(--- FAIL|FAIL|not ok|panic)' "$WORK/$n.log" | head -n 30 || true
		tail -n 30 "$WORK/$n.log"
	done
	[ ${#bad[@]} -eq 0 ] || fail "${bad[*]}"
fi

say "all checks passed: ${parts[*]}"
