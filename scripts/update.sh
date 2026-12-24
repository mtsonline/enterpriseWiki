#!/usr/bin/env bash
# Safely updates an installation created with scripts/install.sh.
#
#   sudo scripts/update.sh [--ref TAG] [--plugins-off]   update to the latest release tag (or TAG)
#   sudo scripts/update.sh --enable-timer  install a weekly systemd timer for automatic updates
#
# Steps: fetch -> build into bin/ewiki.new -> self-test -> probe of the
# installed SDK plugins with the new program -> database backup -> swap
# binary -> restart -> health check. If a plugin does not pass the probe,
# the update stops and the running version stays; with --plugins-off the
# update goes on and those plugins are switched off afterwards (their data
# stays). If the health check fails, the previous binary is restored and
# restarted automatically. Database migrations only ever add structures; the
# backup allows a full restore if needed.
set -euo pipefail
DIR="$(cd "$(dirname "$0")/.." && pwd)"
SERVICE=enterprisewiki
REF=""
PLUGINS_OFF=0
while [ $# -gt 0 ]; do
  case "$1" in
    --ref) REF="$2"; shift 2 ;;
    --plugins-off) PLUGINS_OFF=1; shift ;;
    --enable-timer)
      cat > /etc/systemd/system/enterprisewiki-update.service <<UNIT
[Unit]
Description=Enterprise Wiki automatic update
[Service]
Type=oneshot
ExecStart=$DIR/scripts/update.sh
UNIT
      cat > /etc/systemd/system/enterprisewiki-update.timer <<UNIT
[Unit]
Description=Weekly Enterprise Wiki update
[Timer]
OnCalendar=Sun 03:30
RandomizedDelaySec=1h
Persistent=true
[Install]
WantedBy=timers.target
UNIT
      systemctl daemon-reload && systemctl enable --now enterprisewiki-update.timer
      echo "automatic updates enabled (systemctl list-timers enterprisewiki-update.timer)"; exit 0 ;;
    *) echo "unknown option $1" >&2; exit 2 ;;
  esac
done

cd "$DIR"
OWNER="$(stat -c %U "$DIR")"
as_owner() { sudo -u "$OWNER" env HOME="$DIR" "$@"; }
# as_owner with the environment of the service (.env: the database address)
as_owner_env() { sudo -u "$OWNER" env HOME="$DIR" bash -c 'set -a; [ -f .env ] && . ./.env; set +a; exec "$@"' bash "$@"; }

echo "==> fetching"
as_owner git fetch --tags --quiet origin
if [ -z "$REF" ]; then
  REF="$(as_owner git tag --list 'v*' --sort=-v:refname | head -n1)"
  [ -z "$REF" ] && REF="origin/main"
fi
CURRENT="$(as_owner git rev-parse HEAD)"
TARGET="$(as_owner git rev-parse "$REF^{commit}")"
if [ "$CURRENT" = "$TARGET" ]; then echo "already up to date ($REF)"; exit 0; fi
as_owner git -c advice.detachedHead=false checkout --quiet "$TARGET"

echo "==> building $REF"
if ! as_owner env EWIKI_BUILD_OUT="$DIR/bin/ewiki.new" bash scripts/build.sh; then
  echo "build failed - keeping the running version" >&2
  as_owner git checkout --quiet "$CURRENT"; exit 1
fi
as_owner "$DIR/bin/ewiki.new" version

echo "==> probing the installed SDK plugins with $REF"
mkdir -p "$DIR/backups"
probe="$DIR/backups/probe-$(date +%Y%m%d-%H%M%S)"
set +e
as_owner_env "$DIR/bin/ewiki.new" __ewiki-sdk-probe --config "$DIR/config.yaml" > "$probe.json" 2> "$probe.log"
rc=$?
set -e
cat "$probe.log"
# the packages that did not pass (a line "probe: ID VERSION (package N): NOT PASSED" each)
failed="$(sed -n 's/^probe: .* (package \([0-9]*\)): NOT PASSED$/\1/p' "$probe.log")"
if [ "$rc" -ne 0 ] && { [ "$rc" -ne 1 ] || [ "$PLUGINS_OFF" -ne 1 ] || [ -z "$failed" ]; }; then
  if [ "$rc" -eq 1 ]; then
    echo "an SDK plugin does not pass the probe with $REF - keeping the running version ($probe.json; --plugins-off switches such plugins off instead)" >&2
  else
    echo "the probe of the SDK plugins could not run - keeping the running version ($probe.log)" >&2
  fi
  rm -f bin/ewiki.new
  as_owner git checkout --quiet "$CURRENT"; exit 1
fi

echo "==> database backup"
mkdir -p "$DIR/backups"
if command -v pg_dump >/dev/null; then
  set -a; [ -f "$DIR/.env" ] && . "$DIR/.env"; set +a
  stamp="$(date +%Y%m%d-%H%M%S)"
  pg_dump --format=custom --file "$DIR/backups/before-$stamp.dump" "${EWIKI_DATABASE_URL:?EWIKI_DATABASE_URL not set}"
  # the own databases of SDK plugins (internal/plugindb), each into a file
  # of its own; the URL is the wiki's with the plugin's database name
  base="${EWIKI_DATABASE_URL%%\?*}"; query="${EWIKI_DATABASE_URL#"$base"}"
  for db in $(psql "$EWIKI_DATABASE_URL" -tAc "SELECT role_name FROM sdk_plugin_db WHERE ready ORDER BY 1" 2>/dev/null || true); do
    [[ "$db" =~ ^ewp_[0-9a-f]{24}$ ]] || continue
    pg_dump --format=custom --file "$DIR/backups/before-$stamp.$db.dump" "${base%/*}/$db$query"
  done
else
  echo "warning: pg_dump not found, skipping database backup" >&2
fi

echo "==> switching binary"
cp -p bin/ewiki bin/ewiki.prev
mv bin/ewiki.new bin/ewiki
systemctl restart "$SERVICE"

LISTEN="$(as_owner bin/ewiki --config "$DIR/config.yaml" config get server.listen 2>/dev/null | tr -d '"')"
PORT="${LISTEN##*:}"
for i in $(seq 1 30); do
  if curl -fs "http://127.0.0.1:${PORT:-8080}/readyz" >/dev/null; then
    # --plugins-off: the plugins that did not pass the probe are switched
    # off (one already off stays off)
    for id in $failed; do
      as_owner_env bin/ewiki --config "$DIR/config.yaml" plugin sdk disable "$id" >/dev/null 2>&1 &&
        echo "==> switched off the SDK plugin of package $id (did not pass the probe)" ||
        echo "warning: the SDK plugin of package $id could not be switched off (did not pass the probe)" >&2
    done
    echo "==> update to $REF successful"; exit 0
  fi
  sleep 2
done

echo "health check failed - rolling back" >&2
mv bin/ewiki.prev bin/ewiki
as_owner git checkout --quiet "$CURRENT"
systemctl restart "$SERVICE"
exit 1
