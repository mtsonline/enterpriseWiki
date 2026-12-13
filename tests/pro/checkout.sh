#!/usr/bin/env bash
# Checks out the Pro plugins (private repository mtsonline/enterprisewiki-pro)
# next to this repository, for the CI job "Pro plugins"
# (plan-pro-repo-ci.md, decisions of the project owner of 12.12.2026):
#
#   - with the read-only deploy key in PRO_DEPLOY_KEY (Ed25519);
#   - only over a hybrid post-quantum key exchange (NTRU Prime or ML-KEM
#     with X25519): if GitHub offers none of them, the job fails instead of
#     falling back to a classical one;
#   - the host key of github.com from the GitHub API (over TLS), never
#     taken on first use;
#   - PRO_REF: the branch (default main), checked before use.
#
# Usage: PRO_DEPLOY_KEY=... [PRO_REF=branch] tests/pro/checkout.sh DIR
set -euo pipefail

dir="${1:?usage: tests/pro/checkout.sh DIR}"
ref="${PRO_REF:-main}"
[ -n "${PRO_DEPLOY_KEY:-}" ] || { echo "PRO_DEPLOY_KEY is not set (pull requests from forks get no secrets)"; exit 1; }
# a branch name, nothing an option or a path could be made of
[[ "$ref" =~ ^[A-Za-z0-9][A-Za-z0-9._/-]{0,99}$ && "$ref" != *..* ]] || { echo "not a branch name: $ref"; exit 1; }

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
umask 077
printf '%s\n' "$PRO_DEPLOY_KEY" > "$work/key"
# the published host keys of github.com, read over TLS
curl -fsS --proto '=https' --tlsv1.2 https://api.github.com/meta \
	| python3 -c 'import json,sys; [print("github.com", k) for k in json.load(sys.stdin)["ssh_keys"]]' > "$work/known_hosts"
[ -s "$work/known_hosts" ] || { echo "no host keys of github.com"; exit 1; }

# the hybrid post-quantum methods this ssh knows (it refuses names it does
# not know, and older versions know only some of them)
kex="$(ssh -Q kex | grep -xE 'mlkem768x25519-sha256|sntrup761x25519-sha512|sntrup761x25519-sha512@openssh\.com' | paste -sd, -)"
[ -n "$kex" ] || { echo "this ssh offers no hybrid post-quantum key exchange"; exit 1; }
echo "key exchange only: $kex"
export GIT_SSH_COMMAND="ssh -i $work/key -o IdentitiesOnly=yes -o IdentityAgent=none -o BatchMode=yes \
-o UserKnownHostsFile=$work/known_hosts -o StrictHostKeyChecking=yes -o KexAlgorithms=$kex"
git clone --quiet --depth 1 --branch "$ref" -- git@github.com:mtsonline/enterprisewiki-pro.git "$dir"
echo "Pro plugins at $(git -C "$dir" rev-parse --short HEAD) ($ref)"
