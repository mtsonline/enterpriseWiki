#!/usr/bin/env bash
# Starts a real Nextcloud with Talk for the tests of the Talk bot and of
# Nextcloud Files (TestChatNextcloudReal and TestStorageNextcloudReal in
# internal/server):
#
#   - Nextcloud with SQLite on http://127.0.0.1:${EWIKI_NEXTCLOUD_PORT:-8090}
#     in the network of the host (so its webhooks reach the test server of
#     the wiki on 127.0.0.1), local addresses allowed for webhooks;
#   - the app Talk (spreed) from the app store of Nextcloud;
#   - the account alice with a generated password.
#
#   eval "$(tests/nextcloud/start.sh)"    # starts it, prints the environment
#   tests/nextcloud/start.sh stop         # stops it
#
# Passwords are generated on every start and only printed as environment
# variables. Needs internet (the image and the app store).
set -Eeuo pipefail

# renovate: datasource=docker depName=nextcloud
NEXTCLOUD_VERSION=35.0.4-apache
NEXTCLOUD_IMAGE=nextcloud:$NEXTCLOUD_VERSION

name=ewiki-test-nextcloud
port="${EWIKI_NEXTCLOUD_PORT:-8090}"
log() { echo "$*" >&2; }

if [ "${1:-}" = stop ]; then
	docker rm -f "$name" >/dev/null 2>&1 || true
	exit 0
fi
docker rm -f "$name" >/dev/null 2>&1 || true

secret() { head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n'; }
admin_pw="Adm-$(secret)"
alice_pw="Alice-$(secret)"

docker pull -q "$NEXTCLOUD_IMAGE" >/dev/null
docker run -d --name "$name" --network host \
	-e SQLITE_DATABASE=nextcloud -e NEXTCLOUD_ADMIN_USER=admin -e NEXTCLOUD_ADMIN_PASSWORD="$admin_pw" \
	-e NEXTCLOUD_TRUSTED_DOMAINS="127.0.0.1 localhost" \
	--entrypoint sh "$NEXTCLOUD_IMAGE" -c \
	"sed -i 's/^Listen 80$/Listen $port/' /etc/apache2/ports.conf && sed -i 's/<VirtualHost \*:80>/<VirtualHost *:$port>/' /etc/apache2/sites-available/000-default.conf && exec /entrypoint.sh apache2-foreground" >/dev/null

# the first start installs Nextcloud: wait until status.php says so
for _ in $(seq 1 300); do
	if curl -fsS "http://127.0.0.1:$port/status.php" 2>/dev/null | grep -q '"installed":true'; then
		break
	fi
	sleep 1
done
if ! curl -fsS "http://127.0.0.1:$port/status.php" 2>/dev/null | grep -q '"installed":true'; then
	log "Nextcloud did not start; last lines of its log:"
	docker logs --tail 40 "$name" >&2 || true
	exit 1
fi

occ() { docker exec -u www-data "$name" php occ "$@"; }
# Talk from the app store (up to three tries: the store fails now and then)
for try in 1 2 3; do occ app:install spreed >/dev/null 2>&1 && break; occ app:enable spreed >/dev/null 2>&1 && break; [ "$try" = 3 ] && { log "Talk could not be installed"; exit 1; }; sleep $((try * 10)); done
# webhooks of the bot go to the test server on 127.0.0.1
occ config:system:set allow_local_remote_servers --value=true --type=boolean >/dev/null
# the address Talk names as the sender of its webhooks (X-Nextcloud-Talk-Backend)
occ config:system:set overwrite.cli.url --value="http://127.0.0.1:$port" >/dev/null
docker exec -u www-data -e OC_PASS="$alice_pw" "$name" php occ user:add --password-from-env --display-name Alice alice >/dev/null

echo "export EWIKI_TEST_NEXTCLOUD_URL=http://127.0.0.1:$port"
echo "export EWIKI_TEST_NEXTCLOUD_CONTAINER=$name"
echo "export EWIKI_TEST_NEXTCLOUD_USER=alice"
echo "export EWIKI_TEST_NEXTCLOUD_PASSWORD=$alice_pw"
