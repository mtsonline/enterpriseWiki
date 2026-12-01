#!/usr/bin/env bash
# Scans Docker images for known vulnerabilities that already have a fix
# (Trivy, every severity, unfixed ones left out) and prints one Markdown
# table row per finding:
#   | image | severity | vulnerability | package | installed | fixed in | where | title |
# Exit status: 0 no finding, 10 findings, anything else an error of the scan.
#
#   scripts/image-scan.sh ghcr.io/mtsonline/enterprisewiki:latest ghcr.io/mtsonline/enterprisewiki:full
#
# The images must be pulled before (private images need docker login). Used
# by .github/workflows/image-watch.yml; runs locally the same way.
set -euo pipefail
[ $# -gt 0 ] || { echo "usage: $0 IMAGE..." >&2; exit 2; }
trivy=${TRIVY_IMAGE:-aquasec/trivy:latest}
found=0
for image in "$@"; do
	json=$(docker run --rm -v /var/run/docker.sock:/var/run/docker.sock -v "${TRIVY_CACHE:-$HOME/.cache/trivy}:/root/.cache/trivy" \
		"$trivy" image --quiet --scanners vuln --ignore-unfixed \
		--severity UNKNOWN,LOW,MEDIUM,HIGH,CRITICAL --format json "$image")
	rows=$(jq -r --arg img "$image" '
		[.Results[]? | .Target as $where | .Vulnerabilities[]? | . + {Where: ((.PkgPath // $where) | tostring)} ]
		| unique_by(.VulnerabilityID + .PkgName + .Where)[] |
		"| \($img) | \(.Severity) | \(.VulnerabilityID) | \(.PkgName) | \(.InstalledVersion) | \(.FixedVersion) | \(.Where | gsub("[|\n]"; " ") | .[0:90]) | \((.Title // "") | gsub("[|\n]"; " ") | .[0:90]) |"' <<<"$json")
	if [ -n "$rows" ]; then
		printf '%s\n' "$rows"
		found=1
	fi
done
[ "$found" = 0 ] || exit 10
