#!/usr/bin/env bash
# Prepares the test of OpenTimestamps proofs against real block explorers
# (TestRealExplorer): a real proof of the Bitcoin main chain, the example
# gdp2q25-2nd.pdf.ots of the OpenTimestamps client (block 912095), fetched
# at a fixed commit through the Go module proxy with its hash checked, and
# the public explorers asked. Only for the tests; nothing here is shipped.
#
#   eval "$(tests/keystores/explorer.sh)"
set -Eeuo pipefail
cd "$(dirname "$0")/../.."

work="${EWIKI_EXPLORER_WORK:-/tmp/ewiki-explorer}"
module=github.com/opentimestamps/opentimestamps-client
version=v0.0.0-20260207225706-cd71c7609421
want=h1:eGB6DRL4dVgVqDFK55/rD4+W+fXoFaBFX/TkVdaFPZo=

rm -rf "$work"
mkdir -p "$work/fetch"
printf 'module fetch\n\ngo 1.21\n' > "$work/fetch/go.mod"
info="$(cd "$work/fetch" && GOFLAGS=-mod=mod go mod download -json "$module@$version")"
dir="$(sed -n 's/^\t"Dir": "\(.*\)",$/\1/p' <<<"$info")"
sum="$(sed -n 's/^\t"Sum": "\(.*\)",$/\1/p' <<<"$info")"
if [ "$sum" != "$want" ] || [ ! -f "$dir/examples/gdp2q25-2nd.pdf.ots" ]; then
	echo "OpenTimestamps examples: unexpected source ($sum, want $want)" >&2
	exit 1
fi
echo "export EWIKI_TEST_OTS_EXAMPLES=$dir/examples"
echo "export EWIKI_TEST_EXPLORERS='https://blockstream.info/api https://mempool.space/api'"
