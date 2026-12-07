#!/usr/bin/env bash
# Sets up the SDK's example plugin in the development mode of a wiki (for
# the browser tests): builds sdk/examples/hello into DIR, copies its
# manifest there and enters both in plugins.sdk_dev of the configuration
# ./bin/ewiki uses (EWIKI_CONFIG or the default). Start the wiki afterwards.
#
#   tests/plugins/sdk-dev.sh DIR
set -euo pipefail
dir="${1:?usage: tests/plugins/sdk-dev.sh DIR}"
mkdir -p "$dir"
dir="$(cd "$dir" && pwd)"
(cd sdk && CGO_ENABLED=0 go build -o "$dir/hello" ./examples/hello)
cp sdk/examples/hello/plugin.yaml "$dir/plugin.yaml"
./bin/ewiki config set plugins.sdk_dev "[{program: $dir/hello, manifest: $dir/plugin.yaml}]"
