#!/usr/bin/env bash
# Sets up the SDK's example plugins in the development mode of a wiki (for
# the browser tests): builds sdk/examples/hello and sdk/examples/notes into
# DIR, copies their manifests (and the migrations of notes) there and enters
# them in plugins.sdk_dev of the configuration ./bin/ewiki uses
# (EWIKI_CONFIG or the default), notes with the grants audit.write,
# notify.send, mail.send and content.read. It also allows unsigned packages
# (plugins.sdk_unsigned), so the tests can hand one in for installation.
# notes has a database of its own:
# the wiki's database user needs CREATEROLE and CREATEDB. Start the wiki
# afterwards.
#
#   tests/plugins/sdk-dev.sh DIR
set -euo pipefail
dir="${1:?usage: tests/plugins/sdk-dev.sh DIR}"
mkdir -p "$dir"
dir="$(cd "$dir" && pwd)"
mkdir -p "$dir/notes"
(cd sdk && CGO_ENABLED=0 go build -o "$dir/hello" ./examples/hello && CGO_ENABLED=0 go build -o "$dir/notes/notes" ./examples/notes)
cp sdk/examples/hello/plugin.yaml "$dir/plugin.yaml"
cp sdk/examples/notes/plugin.yaml "$dir/notes/plugin.yaml"
rm -rf "$dir/notes/migrations"
cp -r sdk/examples/notes/migrations "$dir/notes/migrations"
./bin/ewiki config set plugins.sdk_dev "[{program: $dir/hello, manifest: $dir/plugin.yaml}, {program: $dir/notes/notes, manifest: $dir/notes/plugin.yaml, grants: [audit.write, notify.send, mail.send, content.read]}]"
./bin/ewiki config set plugins.sdk_unsigned true
# the example to install from a package (not in the development mode)
rm -rf "$dir/package-src" "$dir/example.package.ewp"
mkdir -p "$dir/package-src/bin/linux-$(go env GOARCH)"
(cd sdk && CGO_ENABLED=0 go build -o "$dir/package-src/bin/linux-$(go env GOARCH)/example.package" ./examples/package)
cp sdk/examples/package/plugin.yaml "$dir/package-src/plugin.yaml"
cp sdk/examples/package/sbom.cdx.json "$dir/package-src/sbom.cdx.json"
(cd sdk && go run ./cmd/ewiki-plugin pack "$dir/package-src" "$dir/example.package.ewp")
