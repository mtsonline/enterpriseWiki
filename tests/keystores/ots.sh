#!/usr/bin/env bash
# Starts a Bitcoin node in regtest mode and the OpenTimestamps calendar
# server otsd for the tests of the key log anchor (TestRealOTS). The test
# submits digests to the calendar, mines blocks on the node and checks the
# finished proofs against the node's block headers.
#
# Sources, all pinned:
#   - Bitcoin Core: the image bitcoin/bitcoin by digest; not official, but
#     built in CI from the release binaries of Bitcoin Core with their
#     signatures checked (github.com/willcl-ark/bitcoin-core-docker);
#   - otsd: a fixed commit, fetched through the Go module proxy; the hash
#     is checked against the one below (and by go against sum.golang.org);
#   - Python: the image python:3.11 by digest, packages with hashes
#     (tests/keystores/ots/requirements.lock).
# The RPC password of the node is made fresh at every start.
#
#   eval "$(tests/keystores/ots.sh)"    # starts it, prints the environment
#   tests/keystores/ots.sh stop         # stops it
set -Eeuo pipefail
cd "$(dirname "$0")/../.."

work="${EWIKI_OTS_WORK:-/tmp/ewiki-ots}"
rpc_port="${EWIKI_BTC_RPC_PORT:-18443}"
ots_port="${EWIKI_OTS_PORT:-14788}"
net=ewiki-test-ots
btc=ewiki-test-btc
ots=ewiki-test-otsd
image=ewiki-test-otsd
# renovate: datasource=docker depName=bitcoin/bitcoin
BITCOIN_VERSION=latest@sha256:d2454aaf2ff4ce1ebbc49f4aa05ed044c907b849a80a3f4c0ad23e488e50bbe0
btc_image="bitcoin/bitcoin:$BITCOIN_VERSION"
# otsd has no releases: a fixed commit; a new one needs a new hash below
otsd_module=github.com/opentimestamps/opentimestamps-server
otsd_version=v0.0.0-20260815172209-0508e63fbd4d
otsd_sum=h1:hKg7KHbxYF1dfbbM9wR7spbzvYAdDwSwZBAllgYxamk=
log() { echo "$*" >&2; }

stop() {
	docker rm -f "$ots" "$btc" >/dev/null 2>&1 || true
	docker network rm "$net" >/dev/null 2>&1 || true
}
if [ "${1:-}" = stop ]; then
	stop
	exit 0
fi
stop
rm -rf "$work"
mkdir -p "$work/fetch" "$work/build" "$work/calendar" "$work/bitcoin"

# otsd source through the Go module proxy, checked against the pinned hash.
printf 'module fetch\n\ngo 1.21\n' > "$work/fetch/go.mod"
info="$(cd "$work/fetch" && GOFLAGS=-mod=mod go mod download -json "$otsd_module@$otsd_version")"
dir="$(sed -n 's/^\t"Dir": "\(.*\)",$/\1/p' <<<"$info")"
sum="$(sed -n 's/^\t"Sum": "\(.*\)",$/\1/p' <<<"$info")"
if [ "$sum" != "$otsd_sum" ] || [ ! -f "$dir/otsd" ]; then
	log "otsd: unexpected source ($sum, want $otsd_sum)"
	exit 1
fi
cp -r tests/keystores/ots/. "$work/build/"
cp -r "$dir" "$work/build/src"
chmod -R u+w "$work/build/src"

# The build may need the CA of a proxy for pip; it is handed over as a
# build secret and does not stay in the image.
build=(docker build -q -t "$image")
ca="${EWIKI_PIP_CA:-}"
[ -z "$ca" ] && [ -s "$HOME/.ccr/ca-bundle.crt" ] && ca="$HOME/.ccr/ca-bundle.crt"
if [ -n "$ca" ]; then
	build+=(--network host --secret "id=ca,src=$ca")
	for v in HTTPS_PROXY HTTP_PROXY NO_PROXY https_proxy http_proxy no_proxy; do
		[ -n "${!v:-}" ] && build+=(--build-arg "$v=${!v}")
	done
fi
"${build[@]}" "$work/build" >/dev/null

docker network create "$net" >/dev/null
pass="$(openssl rand -hex 24)"
printf '%s' "$pass" > "$work/rpc-password"
chmod 0600 "$work/rpc-password"
docker run -d --name "$btc" --network "$net" -p "127.0.0.1:$rpc_port:18443" "$btc_image" \
	-regtest -printtoconsole -server -txindex -fallbackfee=0.0002 \
	-rpcbind=0.0.0.0 -rpcallowip=0.0.0.0/0 -rpcuser=ewiki "-rpcpassword=$pass" >/dev/null
cli() { docker exec "$btc" bitcoin-cli -regtest -rpcuser=ewiki "-rpcpassword=$pass" "$@"; }
for _ in $(seq 1 60); do
	cli getblockchaininfo >/dev/null 2>&1 && break
	sleep 1
done
cli getblockchaininfo >/dev/null 2>&1 || { log "bitcoind did not start:"; docker logs --tail 20 "$btc" >&2 || true; exit 1; }
cli createwallet ots >/dev/null
addr="$(cli -rpcwallet=ots getnewaddress)"
cli generatetoaddress 101 "$addr" >/dev/null # makes the first coins spendable

# The calendar: where proofs point to, a random HMAC key, a donation address.
echo "http://127.0.0.1:$ots_port" > "$work/calendar/uri"
openssl rand 32 > "$work/calendar/hmac-key"
echo "$addr" > "$work/calendar/donation_addr"
cat > "$work/bitcoin/bitcoin.conf" <<CONF
regtest=1
rpcconnect=$btc
rpcport=18443
rpcuser=ewiki
rpcpassword=$pass
CONF
chmod -R a+rwX "$work/calendar" # written by the container user
chmod 0644 "$work/bitcoin/bitcoin.conf"
docker run -d --name "$ots" --network "$net" -p "127.0.0.1:$ots_port:14788" \
	-v "$work/calendar:/home/ots/.otsd/calendar" -v "$work/bitcoin/bitcoin.conf:/home/ots/.bitcoin/bitcoin.conf:ro" \
	"$image" --btc-regtest --rpc-address 0.0.0.0 --rpc-port 14788 \
	--btc-min-confirmations 2 --btc-min-tx-interval 1 --btc-conf-target 1 \
	--debug-file /home/ots/.otsd/debug.log >/dev/null
for _ in $(seq 1 60); do
	curl -fsS "http://127.0.0.1:$ots_port/" >/dev/null 2>&1 && break
	sleep 1
done
curl -fsS "http://127.0.0.1:$ots_port/" >/dev/null 2>&1 || { log "otsd did not start:"; docker logs --tail 20 "$ots" >&2 || true; exit 1; }
echo "export EWIKI_TEST_OTS_URL=http://127.0.0.1:$ots_port"
echo "export EWIKI_TEST_BTC_RPC=http://127.0.0.1:$rpc_port"
echo "export EWIKI_TEST_BTC_RPC_USER=ewiki"
echo "export EWIKI_TEST_BTC_RPC_PASSWORD_FILE=$work/rpc-password"
echo "export EWIKI_TEST_BTC_CONTAINER=$btc"
