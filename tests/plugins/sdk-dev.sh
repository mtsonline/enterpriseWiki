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
./bin/ewiki config set plugins.sdk_dev "[{program: $dir/hello, manifest: $dir/plugin.yaml, grants: [content.inspect, workflow.run, files.inspect, audit.export, 'ui.slot:dashboard.tile', 'ui.slot:admin.dashboard.tile', 'ui.slot:element.panel', 'ui.slot:element.action', 'ui.slot:space.sidebar', 'ui.slot:macro.island', 'ui.slot:macro.editor', analytics.read, content.read, media.read, files.read, files.write, 'ui.slot:file.view', mail.inbound, mail.sign, chat.request, mandates.use]}, {program: $dir/notes/notes, manifest: $dir/notes/plugin.yaml, grants: [audit.write, notify.send, mail.send, content.read, content.write, users.read, emails.read]}]"
./bin/ewiki config set plugins.sdk_unsigned true
# the example to install from a package (not in the development mode)
rm -rf "$dir/package-src" "$dir/example.package.ewp"
mkdir -p "$dir/package-src/bin/linux-$(go env GOARCH)"
(cd sdk && CGO_ENABLED=0 go build -o "$dir/package-src/bin/linux-$(go env GOARCH)/example.package" ./examples/package)
cp sdk/examples/package/plugin.yaml "$dir/package-src/plugin.yaml"
cp sdk/examples/package/sbom.cdx.json "$dir/package-src/sbom.cdx.json"
(cd sdk && go run ./cmd/ewiki-plugin pack "$dir/package-src" "$dir/example.package.ewp")
# other versions of it: 1.1.0 for the update (plan P5d), 1.2.0 with a
# database of its own and a migration, for going back after migrations
# (plan P5e). The program states its version in main.go and embeds its
# manifest, so both are replaced through a build overlay instead of
# changing the sources.
version_of_package() { # VERSION [MIGRATION-SQL]
	local v="$1" sql="${2:-}" src="$dir/package-src-$1" work="$dir/package-$1"
	rm -rf "$src" "$work" "$dir/example.package-$v.ewp"
	mkdir -p "$work" "$src/bin/linux-$(go env GOARCH)"
	sed "s/^version: 1\.0\.0\$/version: $v/" sdk/examples/package/plugin.yaml > "$work/plugin.yaml"
	if [ -n "$sql" ]; then
		echo "database: true" >> "$work/plugin.yaml"
		mkdir -p "$src/migrations"
		printf '%s\n' "$sql" > "$src/migrations/0001_state.sql"
	fi
	sed "s/\"1\.0\.0\"/\"$v\"/g" sdk/examples/package/main.go > "$work/main.go"
	printf '{"Replace": {"%s": "%s", "%s": "%s"}}' \
		"$PWD/sdk/examples/package/plugin.yaml" "$work/plugin.yaml" \
		"$PWD/sdk/examples/package/main.go" "$work/main.go" > "$work/overlay.json"
	(cd sdk && CGO_ENABLED=0 go build -overlay "$work/overlay.json" -o "$src/bin/linux-$(go env GOARCH)/example.package" ./examples/package)
	cp "$work/plugin.yaml" "$src/plugin.yaml"
	cp sdk/examples/package/sbom.cdx.json "$src/sbom.cdx.json"
	(cd sdk && go run ./cmd/ewiki-plugin pack "$src" "$dir/example.package-$v.ewp")
}
version_of_package 1.1.0
version_of_package 1.2.0 "CREATE TABLE state (id int PRIMARY KEY);"
