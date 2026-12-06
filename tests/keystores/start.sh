#!/usr/bin/env bash
# Starts a real OpenBao for the tests of the key store driver "openbao"
# (internal/server/keystore_openbao_test.go):
#
#   - OpenBao in Docker, in development mode with TLS (-dev-tls: its own
#     CA, printed as a file), https://127.0.0.1:18200
#   - the Transit engine at the mount "ewiki-transit"
#   - an AppRole "ewiki" whose policy allows only what the wiki needs:
#     make and read keys and sign with them below its mount, nothing else
#     (no export, no deletion, no change of a key's configuration, no
#     rotation); the same policy is documented for operators
#
#   eval "$(tests/keystores/start.sh)"    # starts it, prints the environment
#   tests/keystores/start.sh stop         # stops it
#
# Work directory: $EWIKI_OPENBAO_WORK (default /tmp/ewiki-openbao). The
# root token and the secret id are generated on every start; only the
# secret id is printed (as environment variable), the root token stays in
# the container.
set -Eeuo pipefail

# renovate: datasource=docker depName=openbao/openbao
OPENBAO_VERSION=2.7.3
OPENBAO_IMAGE=openbao/openbao:$OPENBAO_VERSION

work="${EWIKI_OPENBAO_WORK:-/tmp/ewiki-openbao}"
port="${EWIKI_OPENBAO_PORT:-18200}"
name=ewiki-test-openbao
log() { echo "$*" >&2; }

stop() { docker rm -f "$name" >/dev/null 2>&1 || true; }
if [ "${1:-}" = stop ]; then
	stop
	exit 0
fi
stop
rm -rf "$work"
mkdir -p "$work/tls"
chmod 0777 "$work/tls" # the container writes its CA there as another user

root=$(head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n')
docker run -d --name "$name" -p "127.0.0.1:$port:8200" --cap-add IPC_LOCK \
	-e "BAO_DEV_ROOT_TOKEN_ID=$root" -v "$work/tls:/tls" \
	"$OPENBAO_IMAGE" server -dev -dev-tls -dev-tls-cert-dir=/tls -dev-listen-address=0.0.0.0:8200 >/dev/null

ca="$work/tls/vault-ca.pem"
for _ in $(seq 1 60); do
	if [ -s "$ca" ] && curl -fsS --cacert "$ca" "https://127.0.0.1:$port/v1/sys/health" >/dev/null 2>&1; then
		break
	fi
	sleep 1
done
curl -fsS --cacert "$ca" "https://127.0.0.1:$port/v1/sys/health" >/dev/null || {
	log "OpenBao did not start; last lines of its log:"
	docker logs --tail 40 "$name" >&2 || true
	exit 1
}

bao() { # method path [json]
	curl -fsS --cacert "$ca" -H "X-Vault-Token: $root" -X "$1" ${3:+-d "$3"} "https://127.0.0.1:$port/v1/$2"
}
bao POST sys/mounts/ewiki-transit '{"type":"transit"}' >/dev/null
bao POST sys/auth/approle '{"type":"approle"}' >/dev/null
# "+" is one segment of the path: keys/NAME, never keys/NAME/config
# (export, deletion) or keys/NAME/rotate. Transit makes a key with update.
policy='path "ewiki-transit/keys/+" { capabilities = ["create", "update", "read"] }
path "ewiki-transit/sign/+" { capabilities = ["update"] }'
bao PUT sys/policies/acl/ewiki "$(jq -n --arg p "$policy" '{policy: $p}')" >/dev/null
bao POST auth/approle/role/ewiki '{"token_policies":["ewiki"],"token_ttl":"20m","token_max_ttl":"1h","secret_id_num_uses":0}' >/dev/null
role_id=$(bao GET auth/approle/role/ewiki/role-id | jq -r .data.role_id)
secret_id=$(bao POST auth/approle/role/ewiki/secret-id '{}' | jq -r .data.secret_id)

cp "$ca" "$work/ca.pem"
echo "export EWIKI_TEST_OPENBAO_ADDR=https://127.0.0.1:$port"
echo "export EWIKI_TEST_OPENBAO_CA=$work/ca.pem"
echo "export EWIKI_TEST_OPENBAO_MOUNT=ewiki-transit"
echo "export EWIKI_TEST_OPENBAO_ROLE_ID=$role_id"
echo "export EWIKI_TEST_OPENBAO_SECRET_ID=$secret_id"
