#!/usr/bin/env bash
# Runs the Pro plugins in a real wiki and their wiki tests against it: a
# fresh wiki is set up in an empty database, every plugin of DIR/plugins/
# is built and entered in the development mode of the wiki
# (plugins.sdk_dev) with every grant its manifest asks for, the wiki
# starts, and each plugin's tests with the build tag "wiki" run against it
# (go test -tags wiki), with the address and the administrator in
# EWIKI_PRO_URL, EWIKI_PRO_ADMIN and EWIKI_PRO_PASSWORD; mail goes to files
# in EWIKI_PRO_MAIL_DIR (a sendmail of the test). Used by the CI job
# "Pro plugins".
#
#   EWIKI_PRO_WIKI_DB=postgres://…/empty_db EWIKI_BIN=bin/ewiki tests/pro/wiki.sh pro
#
# The database must be empty; its user needs CREATEROLE and CREATEDB (the
# plugins have databases of their own).
set -euo pipefail

core="$(cd "$(dirname "$0")/../.." && pwd)"
pro="$(cd "${1:?usage: tests/pro/wiki.sh DIR}" && pwd)"
db="${EWIKI_PRO_WIKI_DB:?set EWIKI_PRO_WIKI_DB to an empty database}"
bin="$(cd "$(dirname "${EWIKI_BIN:-$core/bin/ewiki}")" && pwd)/$(basename "${EWIKI_BIN:-$core/bin/ewiki}")"
[ -x "$bin" ] || { echo "no wiki program at $bin (./scripts/build.sh, or EWIKI_BIN)" >&2; exit 1; }
port="${EWIKI_PRO_PORT:-18190}"
work="$(mktemp -d)"
pid=""
cleanup() {
	[ -n "$pid" ] && kill "$pid" 2>/dev/null && wait "$pid" 2>/dev/null
	# the databases and roles of the plugins this wiki made (the wiki's
	# database itself is the caller's)
	if command -v psql >/dev/null; then
		for role in $(psql "$db" -Atc "SELECT role_name FROM sdk_plugin_db" 2>/dev/null | grep -E '^ewp_[0-9a-f]{24}$'); do
			psql "$db" -qc "DROP DATABASE IF EXISTS $role" -c "DROP ROLE IF EXISTS ewo_${role#ewp_}" -c "DROP ROLE IF EXISTS $role" >/dev/null 2>&1 || true
		done
	fi
	rm -rf "$work"
}
trap cleanup EXIT

password="Pro-$(head -c 12 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c 16)-7a!"
mkdir -p "$work/instance" "$work/plugins"
cd "$work/instance"
EWIKI_DATABASE_URL="$db" EWIKI_ADMIN_USER=admin EWIKI_ADMIN_PASSWORD="$password" EWIKI_BASE_URL="http://127.0.0.1:$port" \
	EWIKI_LISTEN="127.0.0.1:$port" EWIKI_LANGUAGES=en,de EWIKI_SITE_NAME="Pro test" "$bin" setup --non-interactive >"$work/setup.log" 2>&1 ||
	{ tail -20 "$work/setup.log"; exit 1; }

# grants of a manifest: the keys listed under "grants:" (two spaces, dash)
grants() {
	awk '/^grants:/ {on = 1; next} /^[a-z_]+:/ {on = 0} on && /^  - key: / {sub(/^  - key: /, ""); print}' "$1" | paste -sd, -
}
entries=()
for mod in "$pro"/plugins/*/go.mod; do
	[ -e "$mod" ] || continue
	src="$(dirname "$mod")"
	name="$(basename "$src")"
	dst="$work/plugins/$name"
	mkdir -p "$dst"
	(cd "$src" && GOWORK="$work/go.work.$name" && export GOWORK && go work init . "$core/sdk" && CGO_ENABLED=0 go build -o "$dst/$name" .)
	cp "$src/plugin.yaml" "$dst/plugin.yaml"
	[ -d "$src/migrations" ] && cp -r "$src/migrations" "$dst/migrations"
	[ -d "$src/locales" ] && cp -r "$src/locales" "$dst/locales"
	[ -d "$src/ui" ] && cp -r "$src/ui" "$dst/ui"
	entries+=("{program: $dst/$name, manifest: $dst/plugin.yaml, grants: [$(grants "$src/plugin.yaml")]}")
done
if [ "${#entries[@]}" = 0 ]; then
	echo "no Pro plugins yet: nothing to run in a wiki"
	exit 0
fi
# mail goes to files (a sendmail of the test), so the tests can follow
# the address to leave a list like a person would
mkdir -p "$work/mails"
printf '#!/bin/sh\ncat >"%s/$(date +%%s%%N).eml"\n' "$work/mails" >"$work/sendmail"
chmod 700 "$work/sendmail"
for kv in "mail.transport sendmail" "mail.sendmail $work/sendmail" "mail.from wiki@example.com"; do
	# shellcheck disable=SC2086
	EWIKI_DATABASE_URL="$db" "$bin" config set $kv >/dev/null
done
EWIKI_DATABASE_URL="$db" "$bin" config set plugins.sdk_dev "[$(IFS=,; echo "${entries[*]}")]" >/dev/null
(EWIKI_DATABASE_URL="$db" exec "$bin" serve >"$work/server.log" 2>&1) &
pid=$!
for _ in $(seq 120); do curl -fs --noproxy '*' "http://127.0.0.1:$port/readyz" >/dev/null 2>&1 && break; sleep 0.5; done
curl -fs --noproxy '*' "http://127.0.0.1:$port/readyz" >/dev/null || { echo "the wiki does not start:" >&2; tail -30 "$work/server.log" >&2; exit 1; }

status=0
for mod in "$pro"/plugins/*/go.mod; do
	src="$(dirname "$mod")"
	echo "== $(basename "$src") in a wiki"
	(
		cd "$src"
		export GOWORK="$work/go.work.$(basename "$src")"
		EWIKI_PRO_URL="http://127.0.0.1:$port" EWIKI_PRO_ADMIN=admin EWIKI_PRO_PASSWORD="$password" EWIKI_PRO_MAIL_DIR="$work/mails" \
			go test -tags wiki -race -count=1 ./...
	) || status=1
done
if [ "$status" != 0 ]; then
	echo "--- server log" >&2
	tail -50 "$work/server.log" >&2
fi
exit "$status"
