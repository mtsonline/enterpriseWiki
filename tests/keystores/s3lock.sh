#!/usr/bin/env bash
# Starts an S3 storage with object lock for the tests of the key log
# (TestRealObjectLock, TestRealS3Lock): the gateway versitygw (Apache-2.0)
# on a directory, with versioning, which object lock needs. The access
# key and its secret are made fresh at every start. Only for the tests.
#
# Note: versitygw enforces the lock in the gateway; whoever can reach the
# directory beneath could still change it. Real deployments use storage
# that enforces the lock itself.
#
#   eval "$(tests/keystores/s3lock.sh)"    # starts it, prints the environment
#   tests/keystores/s3lock.sh stop         # stops it
set -Eeuo pipefail
cd "$(dirname "$0")/../.."

work="${EWIKI_S3_WORK:-/tmp/ewiki-s3lock}"
port="${EWIKI_S3_PORT:-7070}"
name=ewiki-test-s3lock
# renovate: datasource=docker depName=versity/versitygw
VERSITYGW_VERSION=latest@sha256:8319a530d08d537426e2f855bae5280709795dc73a3f0c347973ef915d6343c5
image="versity/versitygw:$VERSITYGW_VERSION"
log() { echo "$*" >&2; }

if [ "${1:-}" = stop ]; then
	docker rm -f "$name" >/dev/null 2>&1 || true
	exit 0
fi
docker rm -f "$name" >/dev/null 2>&1 || true
rm -rf "$work"
mkdir -p "$work/root" "$work/versions"
chmod -R a+rwX "$work" # written by the user of the container
access="ewiki$(openssl rand -hex 6)"
secret="$(openssl rand -hex 24)"
docker run -d --name "$name" -p "127.0.0.1:$port:7070" -v "$work:/data" \
	-e "ROOT_ACCESS_KEY_ID=$access" -e "ROOT_SECRET_ACCESS_KEY=$secret" \
	"$image" posix --versioning-dir /data/versions /data/root >/dev/null
for _ in $(seq 1 30); do
	# any answer (403 without a signature) means it listens
	code="$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$port/" || true)"
	[ "$code" != 000 ] && break
	sleep 1
done
if [ "${code:-000}" = 000 ]; then
	log "versitygw did not start:"
	docker logs --tail 20 "$name" >&2 || true
	exit 1
fi
echo "export EWIKI_TEST_S3_URL=http://127.0.0.1:$port"
echo "export EWIKI_TEST_S3_ACCESS=$access"
echo "export EWIKI_TEST_S3_SECRET=$secret"
