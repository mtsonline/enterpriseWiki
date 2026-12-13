#!/usr/bin/env bash
# Starts a time-stamping authority after RFC 3161 for the tests of the key
# log anchor (TestRealTSA): OpenSSL answers, a small HTTP server carries
# the answers (tests/keystores/tsa). Its CA and its certificate (extended
# key usage timeStamping, critical) are made fresh at every start.
#
#   eval "$(tests/keystores/tsa.sh)"    # starts it, prints the environment
#   tests/keystores/tsa.sh stop         # stops it
set -Eeuo pipefail
cd "$(dirname "$0")/../.."

work="${EWIKI_TSA_WORK:-/tmp/ewiki-tsa}"
port="${EWIKI_TSA_PORT:-18318}"
name=ewiki-test-tsa
image=ewiki-test-tsa
log() { echo "$*" >&2; }

stop() { docker rm -f "$name" >/dev/null 2>&1 || true; }
if [ "${1:-}" = stop ]; then
	stop
	exit 0
fi
stop
docker build -q -t "$image" tests/keystores/tsa >/dev/null
rm -rf "$work"
mkdir -p "$work"
chmod 0777 "$work" # the container writes the CA there as its own user

docker run -d --name "$name" -p "127.0.0.1:$port:8318" -v "$work:/out" "$image" sh -c '
	set -e
	cd /tsa
	openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 2 -subj "/CN=ewiki test TSA CA" \
		-keyout ca.key -out ca.pem -addext basicConstraints=critical,CA:true -addext keyUsage=critical,keyCertSign,cRLSign 2>/dev/null
	openssl req -new -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -subj "/CN=ewiki test TSA" -keyout tsa.key -out tsa.csr 2>/dev/null
	printf "extendedKeyUsage=critical,timeStamping\nkeyUsage=critical,digitalSignature\nbasicConstraints=critical,CA:false\n" > ext.cnf
	openssl x509 -req -in tsa.csr -CA ca.pem -CAkey ca.key -CAcreateserial -days 2 -extfile ext.cnf -out tsa.pem 2>/dev/null
	cat > tsa.cnf <<CNF
[ tsa ]
default_tsa = tsa_config
[ tsa_config ]
dir = /tsa
serial = /tsa/serial
signer_cert = /tsa/tsa.pem
certs = /tsa/tsa.pem
signer_key = /tsa/tsa.key
signer_digest = sha256
default_policy = 1.3.6.1.4.1.99999.1
digests = sha256, sha384, sha512
accuracy = secs:1
ordering = no
tsa_name = yes
ess_cert_id_chain = no
ess_cert_id_alg = sha256
CNF
	echo 01 > serial
	cp ca.pem /out/ca.pem
	exec python3 /usr/local/bin/tsa-server
' >/dev/null
for _ in $(seq 1 30); do
	[ -s "$work/ca.pem" ] && break
	sleep 1
done
[ -s "$work/ca.pem" ] || { log "the TSA did not start:"; docker logs --tail 20 "$name" >&2 || true; exit 1; }
echo "export EWIKI_TEST_TSA_URL=http://127.0.0.1:$port/"
echo "export EWIKI_TEST_TSA_CA=$work/ca.pem"
