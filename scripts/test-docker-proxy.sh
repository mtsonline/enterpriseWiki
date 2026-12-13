#!/usr/bin/env bash
# CI test of the access setup and the bundled reverse proxy:
#   1. docker-setup.sh: HTTPS questions (domain, certificate authority,
#      e-mail) write .env; invalid and malicious input is rejected
#   2. docker-setup.sh: plain HTTP asks for the IP (default 127.0.0.1)
#   3. the proxy runs unprivileged with a read-only file system, redirects
#      HTTP to HTTPS and forwards to the wiki; certificates are only allowed
#      for the wiki's own host names
#   4. with CrowdSec (docker-compose.crowdsec.yml): local only, bans and
#      virtual patches block, wiki content passes, the access log has no
#      query strings, and the wiki stays reachable when CrowdSec is down
#   scripts/test-docker-proxy.sh [IMAGE]   (default: builds the lite image)
set -euo pipefail
src="$(cd "$(dirname "$0")/.." && pwd)"
image="${1:-}"
fail() {
	echo "FAIL: $*" >&2
	grep -v -i 'password\|secret\|token\|key' .env >&2 2>/dev/null || true # never print secrets into (public) CI logs
	docker compose logs --no-color --tail 100 >&2 2>/dev/null || true
	exit 1
}
prepare() { # name
	work="$(mktemp -d)/$1"; mkdir -p "$work"
	cp -r "$src"/{docker-compose.yml,docker-compose.crowdsec.yml,.env.example,docker-setup.sh,docker} "$work/"
	cd "$work"
	export COMPOSE_PROJECT_NAME="ewproxy$1"
}
# runs docker-setup.sh in a pseudo terminal with the given answers (one per line)
interactive() { printf '%s\n' "$@" | script -qec ./docker-setup.sh /dev/null >setup.log 2>&1 || { cat setup.log >&2; fail "setup failed"; }; }
val() { sed -n "s/^$1=//p" .env | tail -n 1; }
expect() { [ "$(val "$1")" = "$2" ] || fail "$1 is '$(val "$1")', want '$2'"; }

echo "== setup: HTTPS via the bundled proxy (ZeroSSL), invalid input rejected"
prepare https
# image: lite; HTTPS: yes; domains: two invalid (injection attempts), then valid;
# CA: invalid, then 2 (ZeroSSL); e-mail: invalid, then valid
# office: invalid choice, then 3 (OnlyOffice); host: the wiki's own domain and an
# injection attempt are rejected, then the default (docs.example.com);
# CrowdSec: the default (yes); the runner of SDK plugins: the default (no)
interactive l y 'evil.com|x' 'a.com;rm -rf /' Wiki.Example.COM 9 2 'x@y' 'it@example.com' 7 3 wiki.example.com 'x.com$(id)' '' '' ''
expect EWIKI_HTTPS proxy
expect COMPOSE_PROFILES proxy,onlyoffice
expect EWIKI_DOMAIN wiki.example.com
expect EWIKI_ONLYOFFICE_HOST docs.example.com
expect EWIKI_ONLYOFFICE_URL https://docs.example.com
expect EWIKI_MEDIA_VIEWER office.onlyoffice
[ "$(val EWIKI_ONLYOFFICE_JWT_SECRET | wc -c)" -ge 40 ] || fail "no JWT secret generated"
grep -q 'id)' .env && fail "malicious office host reached .env"
# CrowdSec: the default answer (yes)
expect EWIKI_SECURITY crowdsec
expect COMPOSE_FILE docker-compose.yml:docker-compose.crowdsec.yml
expect EWIKI_PLUGINS off
[ "$(val CROWDSEC_BOUNCER_KEY | wc -c)" -ge 40 ] || fail "no bouncer key generated"
[[ "$(val CROWDSEC_BOUNCER_KEY)" =~ ^[A-Za-z0-9]+$ ]] || fail "bouncer key with unexpected characters"
[ "$(val EWIKI_CROWDSEC_PASSWORD | wc -c)" -ge 40 ] || fail "no password for the machine ewiki generated"
[ -d data/wiki/crowdsec-exchange ] || fail "no exchange folder for CrowdSec"
expect EWIKI_BASE_URL https://wiki.example.com
expect EWIKI_ACME zerossl
expect EWIKI_ACME_EMAIL it@example.com
expect EWIKI_PORT 127.0.0.1:8080
expect EWIKI_TRUSTED_PROXIES 172.30.80.250
grep -q 'rm -rf' .env && fail "malicious input reached .env"
[ "$(stat -c %a .env)" = 600 ] || fail ".env is not private"

echo "== setup: HTTPS with Collabora"
prepare collabora
interactive l y wiki.example.org 1 it@example.org 2 '' n ''
expect COMPOSE_PROFILES proxy,collabora
expect EWIKI_COLLABORA_HOST office.example.org
expect EWIKI_COLLABORA_URL http://collabora:9980
expect EWIKI_MEDIA_VIEWER office.collabora
expect EWIKI_SECURITY none
expect COMPOSE_FILE docker-compose.yml

echo "== setup: plain HTTP, default 127.0.0.1, then an explicit IP"
prepare http
interactive l n '' n y
expect EWIKI_HTTPS off
expect EWIKI_PORT 127.0.0.1:8080
expect EWIKI_BASE_URL http://localhost:8080
# the runner of SDK plugins: yes
expect EWIKI_PLUGINS runner
expect COMPOSE_PROFILES plugins
expect EWIKI_PLUGIN_RUNNER_SOCKET /plugins/run/runner.sock
[ "$(val EWIKI_PLUGIN_RUNNER_UID)" != "$(id -u)" ] || fail "the runner would run as the wiki's user"
prepare http2
interactive l n '300.1.1.1' '10.0.0.5' 'http://wiki.intra:8080' y ''
expect EWIKI_PORT 10.0.0.5:8080
expect EWIKI_BASE_URL http://wiki.intra:8080
expect EWIKI_TRUSTED_PROXIES 172.30.80.1
echo "== setup: non-interactive defaults to HTTP on 127.0.0.1"
prepare batch
./docker-setup.sh </dev/null >/dev/null
expect EWIKI_HTTPS off
expect EWIKI_PORT 127.0.0.1:8080

[ -z "${SETUP_ONLY:-}" ] || { echo "OK (setup only)"; exit 0; }
echo "== proxy: unprivileged, read-only, HTTP -> HTTPS, forwards to the wiki"
if [ -z "$image" ]; then
	docker build -q --target lite -t ewiki-test:lite "$src" >/dev/null
	image=ewiki-test:lite
fi
prepare run
./docker-setup.sh </dev/null >/dev/null
sed -i -E "s#^(\s+image:) ghcr.io/mtsonline/enterprisewiki:.*#\1 $image#; s#pull_policy: always#pull_policy: never#" docker-compose.yml
cat >> .env <<'EOF'
COMPOSE_PROFILES=proxy
EWIKI_ACME=letsencrypt-staging
EWIKI_ACME_EMAIL=ci@example.com
EWIKI_HTTP_PORT=18081
EWIKI_HTTPS_PORT=18443
EWIKI_SUBNET=172.30.90.0/24
EWIKI_IP_RANGE=172.30.90.0/25
EWIKI_PROXY_IP=172.30.90.250
EWIKI_TRUSTED_PROXIES=172.30.90.250
EOF
sed -i 's#^EWIKI_BASE_URL=.*#EWIKI_BASE_URL=https://wiki.example.com#; s#^EWIKI_PORT=.*#EWIKI_PORT=127.0.0.1:18080#' .env
docker compose up -d >up.log 2>&1 || { cat up.log >&2; fail "compose up"; }
trap 'docker compose down -v >/dev/null 2>&1 || true' EXIT
for _ in $(seq 1 120); do curl -fs http://127.0.0.1:18080/readyz >/dev/null && break; sleep 1; done
curl -fs http://127.0.0.1:18080/readyz >/dev/null || fail "wiki not ready"
pid="$(docker compose ps -q proxy)"
[ -n "$pid" ] && [ "$(docker inspect -f '{{.State.Running}}' "$pid")" = true ] || fail "proxy not running"
[ "$(docker inspect -f '{{.Config.User}}' "$pid")" = "$(id -u):$(id -g)" ] || fail "proxy runs as $(docker inspect -f '{{.Config.User}}' "$pid")"
[ "$(docker inspect -f '{{.HostConfig.ReadonlyRootfs}}' "$pid")" = true ] || fail "proxy root file system writable"
grep -q ALL <<<"$(docker inspect -f '{{.HostConfig.CapDrop}}' "$pid")" || fail "capabilities not dropped"
loc="$(curl -s -o /dev/null -w '%{redirect_url}' -H 'Host: wiki.example.com' http://127.0.0.1:18081/some/page)"
[ "$loc" = https://wiki.example.com/some/page ] || fail "HTTP redirect: '$loc'"
# certificates only for the wiki's own host names (asked by Caddy)
code() { docker compose exec -T proxy wget -q -S -O /dev/null "http://wiki:8080/tls-allowed?domain=$1" 2>&1 | grep -o 'HTTP/[0-9.]* [0-9][0-9][0-9]' | head -n 1 | awk '{print $2}'; }
[ "$(code wiki.example.com)" = 200 ] || fail "own host not allowed"
[ "$(code evil.example.org)" = 404 ] || fail "foreign host allowed"
# the wiki is not reachable from outside the host (127.0.0.1 only)
grep -q '^127.0.0.1:' <<<"$(docker compose port wiki 8080)" || fail "wiki port not bound to 127.0.0.1"
docker compose down -v >/dev/null 2>&1 || true
trap - EXIT

echo "== proxy with CrowdSec: local only, bans and virtual patches block, wiki content passes, works without CrowdSec"
prepare crowdsec
./docker-setup.sh </dev/null >/dev/null
sed -i -E "s#^(\s+image:) ghcr.io/mtsonline/enterprisewiki:.*#\1 $image#; s#pull_policy: always#pull_policy: never#" docker-compose.yml
{
	echo COMPOSE_PROFILES=proxy
	echo COMPOSE_FILE=docker-compose.yml:docker-compose.crowdsec.yml
	echo EWIKI_SECURITY=crowdsec
	echo "CROWDSEC_BOUNCER_KEY=$(head -c 4096 /dev/urandom | LC_ALL=C tr -dc 'A-Za-z0-9' | cut -c 1-48)"
	echo "EWIKI_CROWDSEC_PASSWORD=$(head -c 4096 /dev/urandom | LC_ALL=C tr -dc 'A-Za-z0-9' | cut -c 1-48)"
	echo EWIKI_ACME=letsencrypt-staging
	echo EWIKI_ACME_EMAIL=ci@example.com
	echo EWIKI_HTTP_PORT=18091
	echo EWIKI_HTTPS_PORT=18453
	echo EWIKI_SUBNET=172.30.91.0/24
	echo EWIKI_IP_RANGE=172.30.91.0/25
	echo EWIKI_PROXY_IP=172.30.91.250
	echo EWIKI_TRUSTED_PROXIES=172.30.91.250
} >>.env
sed -i 's#^EWIKI_BASE_URL=.*#EWIKI_BASE_URL=https://wiki.example.com#; s#^EWIKI_PORT=.*#EWIKI_PORT=127.0.0.1:18090#' .env
mkdir -p data/caddy/logs data/crowdsec/data data/crowdsec/config data/wiki/crowdsec-exchange
docker compose up -d --build >up.log 2>&1 || { cat up.log >&2; fail "compose up (CrowdSec)"; }
trap 'docker compose down -v >/dev/null 2>&1 || true' EXIT
cs() { docker compose exec -T crowdsec "$@"; }
for _ in $(seq 1 180); do cs cscli lapi status >/dev/null 2>&1 && curl -fs http://127.0.0.1:18090/readyz >/dev/null && break; sleep 1; done
cs cscli lapi status >/dev/null 2>&1 || fail "CrowdSec not ready"
pid="$(docker compose ps -q proxy)"
[ "$(docker inspect -f '{{.Config.User}}' "$pid")" = "$(id -u):$(id -g)" ] || fail "proxy (CrowdSec build) runs as $(docker inspect -f '{{.Config.User}}' "$pid")"
[ "$(docker inspect -f '{{.HostConfig.ReadonlyRootfs}}' "$pid")" = true ] || fail "proxy (CrowdSec build) root file system writable"
grep -qx 'http.handlers.appsec' <<<"$(docker compose exec -T proxy caddy list-modules)" || fail "proxy without the AppSec handler"
# local only: no online API (no console, no shared signals)
if cs sh -c 'grep -q online_client /etc/crowdsec/config.yaml'; then fail "CrowdSec online API configured"; fi
grep -q '"caddy"' <<<"$(cs cscli bouncers list -o json)" || fail "bouncer caddy not registered"
# the wiki signs in to the Local API as the machine "ewiki" (registered by
# docker/crowdsec/ewiki-sync.sh) and changes the allowed addresses through
# the exchange folder; the script lifts the block of an allowed address
csw() { docker compose exec -T wiki ewiki crowdsec "$@"; }
for _ in $(seq 1 60); do grep -Eq '"?connected"?: *true' <<<"$(csw status 2>/dev/null)" && break; sleep 1; done
grep -Eq '"?connected"?: *true' <<<"$(csw status 2>&1)" || fail "the wiki does not reach CrowdSec: $(csw status 2>&1)"
cs cscli decisions add --ip 192.0.2.44 --duration 10m --reason ci >/dev/null || fail "decision for 192.0.2.44 not added"
csw allowlist-set --json '{"entries":[{"value":"192.0.2.44","note":"ci"}]}' >/dev/null || fail "allowed addresses not saved"
for _ in $(seq 1 60); do grep -q '192.0.2.44' <<<"$(cs cscli allowlists inspect ewiki -o raw 2>/dev/null)" && break; sleep 1; done
grep -q '192.0.2.44' <<<"$(cs cscli allowlists inspect ewiki -o raw 2>&1)" || fail "CrowdSec did not apply the allowed address"
if grep -q '192.0.2.44' <<<"$(cs cscli decisions list -o raw 2>/dev/null)"; then fail "the block of an allowed address stays"; fi
csw allowlist-set --json '{"entries":[]}' >/dev/null || fail "allowed addresses not cleared"
if grep -q 'crowdsecurity/http-crawl-non_statics' <<<"$(cs cscli scenarios list -o raw)"; then fail "crawl scenario active (would block busy readers)"; fi
get() { curl -s -o /dev/null -w '%{http_code}' -H 'Host: wiki.example.com' "$@"; }
for _ in $(seq 1 60); do [ "$(get http://127.0.0.1:18091/start)" = 301 ] && break; sleep 1; done
[ "$(get http://127.0.0.1:18091/start)" = 301 ] || fail "request through the proxy: $(get http://127.0.0.1:18091/start)"
# a page with code, SQL and HTML is wiki content, not an attack
content='{"body":{"format":"markdown","source":"Sort the list\n<script>alert(1)</script>\nSELECT * FROM users WHERE id=1 OR 1=1"}}'
[ "$(get -X POST -H 'Content-Type: application/json' --data "$content" http://127.0.0.1:18091/api/v1/drafts)" = 301 ] || fail "wiki content blocked by AppSec"
# a virtual patch blocks a known attack (reading .env files)
for _ in $(seq 1 30); do [ "$(get http://127.0.0.1:18091/.env)" = 403 ] && break; sleep 1; done
[ "$(get http://127.0.0.1:18091/.env)" = 403 ] || fail "AppSec does not block /.env: $(get http://127.0.0.1:18091/.env)"
# the access log has no query strings (tokens)
get -H 'Referer: https://wiki.example.com/feed.xml?token=SECRET456' 'http://127.0.0.1:18091/feed.xml?token=SECRET123' >/dev/null
sleep 1
if grep -q 'SECRET123\|SECRET456' data/caddy/logs/access.log; then fail "query string with a token in the access log"; fi
ip="$(grep -o '"remote_ip":"[0-9.]*"' data/caddy/logs/access.log | tail -n 1 | cut -d'"' -f4)"
[ -n "$ip" ] || fail "no client address in the access log"
# a ban decision blocks the address, removing it lets the address in again
cs cscli decisions add --ip "$ip" --duration 10m --reason ci >/dev/null || fail "decision not added"
for _ in $(seq 1 40); do [ "$(get http://127.0.0.1:18091/start)" = 403 ] && break; sleep 1; done
[ "$(get http://127.0.0.1:18091/start)" = 403 ] || fail "banned address not blocked"
cs cscli decisions delete --ip "$ip" >/dev/null || fail "decision not deleted"
for _ in $(seq 1 40); do [ "$(get http://127.0.0.1:18091/start)" = 301 ] && break; sleep 1; done
[ "$(get http://127.0.0.1:18091/start)" = 301 ] || fail "address still blocked after the decision was removed"
# without CrowdSec the wiki stays reachable (the bouncer lets requests through)
docker compose stop crowdsec >/dev/null 2>&1
sleep 2
[ "$(get http://127.0.0.1:18091/start)" = 301 ] || fail "proxy without CrowdSec: $(get http://127.0.0.1:18091/start)"
echo "OK"
