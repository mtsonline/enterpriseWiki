#!/usr/bin/env bash
# Runs the whole test routine against a throw-away instance on this machine:
# own PostgreSQL cluster, fresh database, the wiki built from this checkout.
#
#   tests/qa/local.sh                 everything (about 25 minutes)
#   tests/qa/local.sh functional      one part: functional | load | pentest (after a seed)
#   tests/qa/local.sh scale           a very large wiki (tests/qa/scale.sql) and its response times
#   tests/qa/local.sh live            live collaboration of many working groups (editors, whiteboards)
#
# Environment:
#   EWIKI_QA_WORK      working directory (default /tmp/ewiki-qa); results in $EWIKI_QA_WORK/results
#   EWIKI_QA_DATABASE_URL  use this (empty!) database instead of an own cluster
#   EWIKI_QA_PROXY=caddy  put the reverse proxy of the Docker setup in front (TLS with its own
#                      authority, HTTP/2, compression); needs "caddy" in PATH or EWIKI_QA_CADDY
#   EWIKI_QA_PORT      port of the wiki (default 18080); EWIKI_QA_PROXY_PORT that of the proxy (18443)
#   EWIKI_QA_STAGES    users per load stage (default 100,500,1000,2500,5000,10000)
#   EWIKI_QA_HOLD      measured time per stage (default 40s)
#   EWIKI_QA_SPIKE     simultaneous requests of the spike test (default 10000, 0: none)
#   EWIKI_QA_USERS     QA accounts (default 100)
#   EWIKI_QA_LIVE_STAGES  live: pages x instances x persons per stage (default 1x1x5,1x20x6,10x10x6,50x10x6)
#   EWIKI_QA_LIVE_HOLD    live: measured time per stage (default 60s)
#   EWIKI_QA_LIVE_OFFICE  live: office documents x persons per stage (default 10x4,50x4)
#   EWIKI_QA_SKIP_BUILD=1  use the existing bin/ewiki
#   EWIKI_QA_KEEP=1    leave wiki and database running afterwards
#   EWIKI_QA_SCALE     scale test: share of the full size (default 1: 100 000 categories,
#                      500 000 pages, 2 million revisions; 0.1 needs about a tenth of the space)
set -euo pipefail
REPO="$(cd "$(dirname "$0")/../.." && pwd)"
WORK="${EWIKI_QA_WORK:-/tmp/ewiki-qa}"
PORT="${EWIKI_QA_PORT:-18080}"
PGPORT="${EWIKI_QA_PGPORT:-54329}"
CMD="${1:-all}"
mkdir -p "$WORK"
PGPID=""; WIKIPID=""; PROXYPID=""
PROXY="${EWIKI_QA_PROXY:-}"; PROXYPORT="${EWIKI_QA_PROXY_PORT:-18443}"
BASE="http://127.0.0.1:$PORT"; [ "$PROXY" = caddy ] && BASE="https://127.0.0.1:$PROXYPORT"

cleanup() {
  if [ "${EWIKI_QA_KEEP:-}" = 1 ]; then
    echo "==> left running: wiki pid $WIKIPID on port $PORT (admin password in $WORK/admin-password)"
    return
  fi
  [ -n "$PROXYPID" ] && kill "$PROXYPID" 2>/dev/null || true
  [ -n "$WIKIPID" ] && kill "$WIKIPID" 2>/dev/null || true
  if [ -n "$PGPID" ]; then as_pg "$PGBIN/pg_ctl -D $WORK/pg -m immediate stop" >/dev/null 2>&1 || true; fi
}
trap cleanup EXIT

# PostgreSQL refuses to run as root: use the account "postgres" then
as_pg() { if [ "$(id -u)" = 0 ]; then su postgres -c "$1"; else bash -c "$1"; fi; }

if [ -z "${EWIKI_QA_DATABASE_URL:-}" ]; then
  PGBIN="$(pg_config --bindir 2>/dev/null || true)"
  [ -x "$PGBIN/initdb" ] || PGBIN="$(ls -d /usr/lib/postgresql/*/bin 2>/dev/null | sort -V | tail -1)"
  [ -x "$PGBIN/initdb" ] || { echo "PostgreSQL (initdb) not found: install it or set EWIKI_QA_DATABASE_URL" >&2; exit 1; }
  if [ "$(id -u)" = 0 ]; then id postgres >/dev/null 2>&1 || useradd -m postgres; fi
  as_pg "$PGBIN/pg_ctl -D $WORK/pg -m immediate stop" >/dev/null 2>&1 || true
  rm -rf "$WORK/pg" && mkdir -p "$WORK/pg" && chmod 755 "$WORK"
  [ "$(id -u)" = 0 ] && chown postgres "$WORK/pg"
  echo "==> PostgreSQL cluster in $WORK/pg (port $PGPORT)"
  as_pg "$PGBIN/initdb -D $WORK/pg -A trust -U postgres >/dev/null"
  PGOPTS="-c listen_addresses=127.0.0.1 -c port=$PGPORT -c max_connections=200 -c shared_buffers=256MB -c unix_socket_directories=$WORK/pg"
  # the scale test: statistics of every statement and the plans of slow ones in the log
  [ "$CMD" = scale ] && PGOPTS="$PGOPTS -c shared_preload_libraries=pg_stat_statements,auto_explain -c auto_explain.log_min_duration=250ms -c auto_explain.log_analyze=on -c pg_stat_statements.track=all"
  as_pg "$PGBIN/pg_ctl -D $WORK/pg -w -l $WORK/pg/log -o '$PGOPTS' start >/dev/null"
  PGPID=1
  as_pg "$PGBIN/createdb -h 127.0.0.1 -p $PGPORT -U postgres wiki"
  EWIKI_QA_DATABASE_URL="postgres://postgres@127.0.0.1:$PGPORT/wiki?sslmode=disable"
fi

if [ "${EWIKI_QA_SKIP_BUILD:-}" != 1 ] || [ ! -x "$REPO/bin/ewiki" ]; then
  echo "==> building the wiki"
  (cd "$REPO" && ./scripts/build.sh >"$WORK/build.log" 2>&1) || { tail -20 "$WORK/build.log"; exit 1; }
fi
echo "==> building the test routine"
(cd "$REPO/tests/qa" && go build -o "$WORK/qa" .)

INST="$WORK/instance"
rm -rf "$INST" && mkdir -p "$INST"
export EWIKI_QA_ADMIN_PASSWORD="Qa-$(head -c 12 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c 14)-9a!"
( umask 077; printf '%s\n' "$EWIKI_QA_ADMIN_PASSWORD" > "$WORK/admin-password" )
echo "==> installing the instance in $INST"
(cd "$INST" && EWIKI_DATABASE_URL="$EWIKI_QA_DATABASE_URL" EWIKI_ADMIN_USER=admin EWIKI_ADMIN_PASSWORD="$EWIKI_QA_ADMIN_PASSWORD" EWIKI_BASE_URL="$BASE" \
  EWIKI_LISTEN="127.0.0.1:$PORT" EWIKI_LANGUAGES=de,en EWIKI_SITE_NAME="QA Wiki" "$REPO/bin/ewiki" setup --non-interactive >"$WORK/setup.log" 2>&1) || { tail -20 "$WORK/setup.log"; exit 1; }
# every virtual user gets its own client address (X-Forwarded-For), as behind a reverse
# proxy: the wiki trusts the routine's address (EWIKI_TRUSTED_PROXIES; config.yaml no longer
# holds an empty list that could be replaced)
export EWIKI_TRUSTED_PROXIES=127.0.0.1
ulimit -n "$(ulimit -Hn)" 2>/dev/null || true
start_wiki() {
  (cd "$INST" && EWIKI_DATABASE_URL="$EWIKI_QA_DATABASE_URL" exec "$REPO/bin/ewiki" serve >>"$WORK/server.log" 2>&1) &
  WIKIPID=$!
  for _ in $(seq 120); do curl -fs --noproxy '*' "http://127.0.0.1:$PORT/readyz" >/dev/null 2>&1 && break; sleep 0.5; done
  curl -fs --noproxy '*' "http://127.0.0.1:$PORT/readyz" >/dev/null || { echo "the wiki does not start:" >&2; tail -20 "$WORK/server.log" >&2; exit 1; }
}
: >"$WORK/server.log"
start_wiki

if [ "$PROXY" = caddy ]; then
  # The proxy as in docker/caddy/Caddyfile (same handler: compression, reverse proxy,
  # X-Forwarded-Proto), with two differences of a test on one machine: certificates of
  # its own authority instead of ACME, and the proxy believes the addresses the routine
  # sends (one per virtual user) because the routine stands for the whole internet here.
  CADDY="${EWIKI_QA_CADDY:-$(command -v caddy || true)}"
  [ -x "$CADDY" ] || { echo "caddy not found: install it or set EWIKI_QA_CADDY" >&2; exit 1; }
  rm -rf "$WORK/caddy" && mkdir -p "$WORK/caddy"
  cat >"$WORK/caddy/Caddyfile" <<EOF
{
	admin off
	auto_https disable_redirects
	skip_install_trust
	storage file_system $WORK/caddy/data
	servers {
		protocols h1 h2
		trusted_proxies static 127.0.0.1/32
	}
}
https://127.0.0.1:$PROXYPORT {
	tls internal
	handle {
		encode zstd gzip
		reverse_proxy 127.0.0.1:$PORT {
			header_up X-Forwarded-Proto {scheme}
		}
	}
}
EOF
  XDG_DATA_HOME="$WORK/caddy/xdg" XDG_CONFIG_HOME="$WORK/caddy/xdg" "$CADDY" run --config "$WORK/caddy/Caddyfile" --adapter caddyfile >"$WORK/proxy.log" 2>&1 &
  PROXYPID=$!
  export EWIKI_QA_CA="$WORK/caddy/data/pki/authorities/local/root.crt"
  for _ in $(seq 60); do [ -s "$EWIKI_QA_CA" ] && curl -fs --noproxy '*' --cacert "$EWIKI_QA_CA" "$BASE/readyz" >/dev/null 2>&1 && break; sleep 0.5; done
  curl -fs --noproxy '*' --cacert "$EWIKI_QA_CA" "$BASE/readyz" >/dev/null || { echo "the proxy does not start:" >&2; tail -20 "$WORK/proxy.log" >&2; exit 1; }
  echo "==> reverse proxy: $("$CADDY" version 2>/dev/null | head -1) on $BASE (pid $PROXYPID)"
fi

VERSION="$(cd "$REPO" && git describe --tags --always --dirty 2>/dev/null || echo dev)"
ARGS=(-base "$BASE" -out "$WORK/results" -spoof-ips -server-pid "$WIKIPID" -users "${EWIKI_QA_USERS:-100}"
  -routes "$REPO/docs/en/developer/api.md" -repo "$REPO" -version "$VERSION"
  -stages "${EWIKI_QA_STAGES:-100,500,1000,2500,5000,10000}" -hold "${EWIKI_QA_HOLD:-40s}" -spike "${EWIKI_QA_SPIKE:-10000}"
  -live-stages "${EWIKI_QA_LIVE_STAGES:-1x1x5,1x20x6,10x10x6,50x10x6}" -live-hold "${EWIKI_QA_LIVE_HOLD:-60s}"
  -live-office "${EWIKI_QA_LIVE_OFFICE:-10x4,50x4}")
echo "==> qa $CMD (wiki pid $WIKIPID, version $VERSION)"
if [ "$CMD" != all ] && [ "$CMD" != seed ]; then "$WORK/qa" seed "${ARGS[@]}"; fi
if [ "$CMD" = scale ]; then
  # the area and template rows through the API, multiplied in the database,
  # then the wiki starts again with the large data (its caches built anew)
  LINE="$("$WORK/qa" scale-seed "${ARGS[@]}" | grep '^scale-seed:')"
  eval "$(printf '%s' "$LINE" | sed -n 's/^scale-seed: root=\([0-9]*\) tpl=\([0-9]*\) admin=\([0-9]*\) readers=\([0-9]*\)$/S_ROOT=\1 S_TPL=\2 S_ADMIN=\3 S_READERS=\4/p')"
  [ -n "${S_ROOT:-}" ] || { echo "scale-seed gave no ids: $LINE" >&2; exit 1; }
  F="${EWIKI_QA_SCALE:-1}"
  n() { awk -v f="$F" -v x="$1" 'BEGIN { v = int(x * f); if (v < 1) v = 1; print v }'; }
  PSQL="psql"; [ -n "${PGBIN:-}" ] && PSQL="$PGBIN/psql"
  echo "==> scale data (share $F): $(n 100000) categories, $(n 500000) pages"
  "$PSQL" "$EWIKI_QA_DATABASE_URL" -q -v seed=0.42 -v root="$S_ROOT" -v tpl="$S_TPL" -v admin="$S_ADMIN" -v readers="$S_READERS" \
    -v cats="$(n 100000)" -v pages="$(n 500000)" -v revs=4 -v users="$(n 5000)" -v groups="$(n 200)" -v rules="$(n 20000)" \
    -v erules="$(n 5000)" -v props="$(n 100000)" -f "$REPO/tests/qa/scale.sql" | tee "$WORK/scale-data.log"
  kill "$WIKIPID"; wait "$WIKIPID" 2>/dev/null || true
  [ -n "$PGPID" ] && "$PSQL" "$EWIKI_QA_DATABASE_URL" -qc "CREATE EXTENSION IF NOT EXISTS pg_stat_statements; SELECT pg_stat_statements_reset();" >/dev/null
  start_wiki
  ARGS+=(-server-pid "$WIKIPID")
  "$WORK/qa" scale "${ARGS[@]}"
  mkdir -p "$WORK/results"
  cp "$WORK/scale-data.log" "$WORK/results/scale-data.txt"
  if [ -n "$PGPID" ]; then
    "$PSQL" "$EWIKI_QA_DATABASE_URL" -c "SELECT calls, round(mean_exec_time::numeric, 1) AS mean_ms, round(max_exec_time::numeric, 1) AS max_ms, round(total_exec_time::numeric) AS total_ms, left(regexp_replace(query, '\s+', ' ', 'g'), 300) AS query FROM pg_stat_statements ORDER BY total_exec_time DESC LIMIT 20" >"$WORK/results/scale-queries.txt"
    grep -A40 'duration: .* plan:' "$WORK/pg/log" >"$WORK/results/scale-plans.txt" || true
  fi
else
  "$WORK/qa" "$CMD" "${ARGS[@]}"
fi
if [ "$CMD" != all ]; then "$WORK/qa" report "${ARGS[@]}"; fi
echo "==> results: $WORK/results (report.md, *.json), server log: $WORK/server.log"
