#!/usr/bin/env bash
# Checks and tests the Pro plugins (repository enterprisewiki-pro) against
# the SDK of this commit, as the wiki does with any SDK plugin: every
# plugins/<id>/ with its own go.mod is built in a Go workspace with sdk/,
# then gofmt, go vet, the race detector, gosec, ewiki-plugin lint --strict
# (texts in English and German, permissive licences, migrations, no
# secrets) and ewiki-plugin test (handshake, Start, Ping, its actions,
# Stop). Used by the CI job "Pro plugins" and by scripts/precheck.sh when
# the repository is checked out next to this one.
#
# Usage: tests/pro/test.sh DIR
set -euo pipefail

core="$(cd "$(dirname "$0")/../.." && pwd)"
pro="$(cd "${1:?usage: tests/pro/test.sh DIR}" && pwd)"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
(cd "$core/sdk" && go build -o "$work/ewiki-plugin" ./cmd/ewiki-plugin)

found=0
for mod in "$pro"/plugins/*/go.mod; do
	[ -e "$mod" ] || continue
	found=1
	dir="$(dirname "$mod")"
	name="$(basename "$dir")"
	echo "== $name"
	ws="$work/$name"
	mkdir -p "$ws"
	(
		cd "$dir"
		export GOWORK="$ws/go.work"
		go work init . "$core/sdk"
		out="$(gofmt -l .)"
		[ -z "$out" ] || { echo "gofmt: $out"; exit 1; }
		go vet ./...
		go test -race -count=1 ./...
		GOTOOLCHAIN="$(go env GOVERSION)" go run github.com/securego/gosec/v2/cmd/gosec@latest -quiet -exclude-generated ./...
		"$work/ewiki-plugin" lint --strict .
		"$work/ewiki-plugin" test ${EWIKI_PRO_TEST_DB:+--database "$EWIKI_PRO_TEST_DB"} .
	)
done
[ "$found" = 1 ] || echo "no Pro plugins yet: the checkout works, nothing to test"
