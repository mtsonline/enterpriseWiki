#!/usr/bin/env bash
# Sets up the SDK's example plugins in the development mode of a wiki (for
# the browser tests): builds sdk/examples/hello and sdk/examples/notes into
# DIR, copies their manifests (and the migrations of notes) there and enters
# them in plugins.sdk_dev of the configuration ./bin/ewiki uses
# (EWIKI_CONFIG or the default), notes with the grants of its manifest
# (audit log, notifications, mail, content, people and their addresses).
# It also allows unsigned packages (plugins.sdk_unsigned), so the tests
# can hand one in for installation.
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
# its texts lie next to the manifest (manifest: languages)
rm -rf "$dir/locales"
cp -r sdk/examples/hello/locales "$dir/locales"
# and the scripts of its views that draw themselves (manifest: ui, asset)
rm -rf "$dir/ui"
cp -r sdk/examples/hello/ui "$dir/ui"
cp sdk/examples/notes/plugin.yaml "$dir/notes/plugin.yaml"
rm -rf "$dir/notes/migrations"
cp -r sdk/examples/notes/migrations "$dir/notes/migrations"
./bin/ewiki config set plugins.sdk_dev "[{program: $dir/hello, manifest: $dir/plugin.yaml, grants: [content.inspect, workflow.run, files.inspect, audit.export, 'ui.slot:dashboard.tile', 'ui.slot:admin.dashboard.tile', 'ui.slot:element.panel', 'ui.slot:element.action', 'ui.slot:space.sidebar', 'ui.slot:macro.island', 'ui.slot:macro.editor', analytics.read, content.read, media.read, 'ui.slot:file.view', mail.inbound, mail.sign]}, {program: $dir/notes/notes, manifest: $dir/notes/plugin.yaml, grants: [audit.write, notify.send, mail.send, content.read, content.write, users.read, emails.read]}]"
./bin/ewiki config set plugins.sdk_unsigned true
# the example to install from a package (not in the development mode)
rm -rf "$dir/package-src" "$dir/example.package.ewp"
mkdir -p "$dir/package-src/bin/linux-$(go env GOARCH)"
(cd sdk && CGO_ENABLED=0 go build -o "$dir/package-src/bin/linux-$(go env GOARCH)/example.package" ./examples/package)
cp sdk/examples/package/plugin.yaml "$dir/package-src/plugin.yaml"
cp sdk/examples/package/sbom.cdx.json "$dir/package-src/sbom.cdx.json"
(cd sdk && go run ./cmd/ewiki-plugin pack "$dir/package-src" "$dir/example.package.ewp")
# version 1.1.0 of it, for the update (plan P5d): the program states its
# version in main.go and embeds its manifest, so both are replaced through
# a build overlay instead of changing the sources
rm -rf "$dir/package-src-1.1.0" "$dir/package-1.1.0" "$dir/example.package-1.1.0.ewp"
mkdir -p "$dir/package-1.1.0" "$dir/package-src-1.1.0/bin/linux-$(go env GOARCH)"
sed 's/^version: 1\.0\.0$/version: 1.1.0/' sdk/examples/package/plugin.yaml > "$dir/package-1.1.0/plugin.yaml"
sed 's/"1\.0\.0"/"1.1.0"/g' sdk/examples/package/main.go > "$dir/package-1.1.0/main.go"
printf '{"Replace": {"%s": "%s", "%s": "%s"}}' \
	"$PWD/sdk/examples/package/plugin.yaml" "$dir/package-1.1.0/plugin.yaml" \
	"$PWD/sdk/examples/package/main.go" "$dir/package-1.1.0/main.go" > "$dir/package-1.1.0/overlay.json"
(cd sdk && CGO_ENABLED=0 go build -overlay "$dir/package-1.1.0/overlay.json" -o "$dir/package-src-1.1.0/bin/linux-$(go env GOARCH)/example.package" ./examples/package)
cp "$dir/package-1.1.0/plugin.yaml" "$dir/package-src-1.1.0/plugin.yaml"
cp sdk/examples/package/sbom.cdx.json "$dir/package-src-1.1.0/sbom.cdx.json"
(cd sdk && go run ./cmd/ewiki-plugin pack "$dir/package-src-1.1.0" "$dir/example.package-1.1.0.ewp")
