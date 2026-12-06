#!/usr/bin/env bash
# Starts a real SoftHSM with ML-DSA and the helper ewiki-pkcs11 for the
# tests of the key store driver "pkcs11" (TestRealPKCS11):
#
#   - SoftHSM built from the source pinned in tests/keystores/softhsm/go.mod
#     (fetched through the Go module proxy, checked against go.sum)
#   - a token "ewiki" with a fresh PIN, in Docker
#   - the helper, built here with cgo, running in that container as the
#     user ewiki-pkcs11 (uid 30100), serving only the user running this
#     script (the tests); its socket in $EWIKI_PKCS11_WORK/run
#
#   eval "$(tests/keystores/pkcs11.sh)"    # starts it, prints the environment
#   tests/keystores/pkcs11.sh stop         # stops it
set -Eeuo pipefail
cd "$(dirname "$0")/../.."

work="${EWIKI_PKCS11_WORK:-/tmp/ewiki-pkcs11}"
name=ewiki-test-pkcs11
image=ewiki-test-softhsm
log() { echo "$*" >&2; }

stop() { docker rm -f "$name" >/dev/null 2>&1 || true; }
if [ "${1:-}" = stop ]; then
	stop
	exit 0
fi
stop

# the source of SoftHSM, checked against go.sum
version=$(sed -n 's/^require github.com\/softhsm\/softhsmv2 //p' tests/keystores/softhsm/go.mod)
src=$(cd tests/keystores/softhsm && GOFLAGS=-mod=mod go mod download -json "github.com/softhsm/softhsmv2@$version" | sed -n 's/.*"Dir": "\(.*\)",/\1/p')
[ -d "$src" ] || { log "SoftHSM source not found"; exit 1; }
ctx=$(mktemp -d)
trap 'rm -rf "$ctx"' EXIT
cp tests/keystores/softhsm/Dockerfile "$ctx/"
cp -r "$src" "$ctx/src"
chmod -R u+w "$ctx/src"
log "building $image (SoftHSM $version)"
docker build -q -t "$image" "$ctx" >/dev/null

# the helper, with cgo (it loads the module of the HSM)
rm -rf "$work"
mkdir -p "$work/bin" "$work/run"
CGO_ENABLED=1 go build -o "$work/bin/ewiki-pkcs11" ./cmd/ewiki-pkcs11
# the socket directory belongs to the helper and nobody else can write to it
chmod 0755 "$work/run"
chown 30100:30100 "$work/run" 2>/dev/null || sudo chown 30100:30100 "$work/run"

pin=$(head -c 18 /dev/urandom | od -An -tx1 | tr -d ' \n')
wiki_uid=$(id -u)
docker run -d --name "$name" --user 30100:30100 -e "PIN=$pin" \
	-v "$work/bin:/opt/ewiki:ro" -v "$work/run:/run/ewiki-pkcs11" \
	"$image" sh -c '
		set -e
		mkdir -p /tmp/tokens /tmp/pin && chmod 700 /tmp/pin
		printf "directories.tokendir = /tmp/tokens\nobjectstore.backend = file\n" > /tmp/softhsm2.conf
		export SOFTHSM2_CONF=/tmp/softhsm2.conf
		softhsm2-util --init-token --free --label ewiki --pin "$PIN" --so-pin "$PIN" >/dev/null
		umask 077 && printf "%s" "$PIN" > /tmp/pin/pin && unset PIN
		exec /opt/ewiki/ewiki-pkcs11 -module /usr/local/lib/softhsm/libsofthsm2.so -token ewiki \
			-pin-file /tmp/pin/pin -socket /run/ewiki-pkcs11/helper.sock -wiki-uid '"$wiki_uid"'
	' >/dev/null
for _ in $(seq 1 60); do
	[ -S "$work/run/helper.sock" ] && break
	sleep 1
done
[ -S "$work/run/helper.sock" ] || {
	log "the helper did not start; its log:"
	docker logs --tail 40 "$name" >&2 || true
	exit 1
}
echo "export EWIKI_TEST_PKCS11_SOCKET=$work/run/helper.sock"
echo "export EWIKI_TEST_PKCS11_HELPER_UID=30100"
