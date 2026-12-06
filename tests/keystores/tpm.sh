#!/usr/bin/env bash
# Starts two software TPMs (swtpm, TPM 2.0) for the tests of the key file
# bound to a TPM (TestRealTPM): a key file bound to the first must open
# there and must not open on the second. Each listens on a Unix socket.
# Needs the package swtpm (Debian/Ubuntu: apt-get install swtpm). Only for
# the tests.
#
#   eval "$(tests/keystores/tpm.sh)"    # starts them, prints the environment
#   tests/keystores/tpm.sh stop         # stops them
set -Eeuo pipefail

work="${EWIKI_TPM_WORK:-/tmp/ewiki-tpm}"

stop() {
	for n in 1 2; do
		if [ -f "$work/$n/pid" ]; then
			kill "$(cat "$work/$n/pid")" 2>/dev/null || true
		fi
	done
}
if [ "${1:-}" = stop ]; then
	stop
	exit 0
fi
if ! command -v swtpm >/dev/null; then
	echo "swtpm is missing (apt-get install swtpm)" >&2
	exit 1
fi
stop
rm -rf "$work"
for n in 1 2; do
	mkdir -p "$work/$n"
	swtpm socket --tpm2 --tpmstate "dir=$work/$n" \
		--server "type=unixio,path=$work/$n/sock" --ctrl "type=unixio,path=$work/$n/ctrl" \
		--flags not-need-init,startup-clear --pid "file=$work/$n/pid" --daemon
done
for _ in $(seq 1 20); do
	[ -S "$work/1/sock" ] && [ -S "$work/2/sock" ] && break
	sleep 0.5
done
if [ ! -S "$work/1/sock" ] || [ ! -S "$work/2/sock" ]; then
	echo "swtpm did not start" >&2
	exit 1
fi
echo "export EWIKI_TEST_TPM=unix:$work/1/sock"
echo "export EWIKI_TEST_TPM_OTHER=unix:$work/2/sock"
