#!/usr/bin/env bash
# Fetches the databases of IP ranges the wiki ships for its statistics
# (DB-IP Lite of the current month, CC BY 4.0, only from download.db-ip.com,
# each checked): countries and networks into plugins/site_stats/shipped/
# (embedded into the program by the next build), cities into geo/.
# Used before building a release or a Docker image; without it the program
# builds as well and the statistics say that no databases are shipped.
#
# Usage: scripts/geodata.sh
set -euo pipefail
cd "$(dirname "$0")/.."
go run ./tools/geodata "$@"
