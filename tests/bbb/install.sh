#!/usr/bin/env bash
# Installs a real BigBlueButton 3.0 for TestBigBlueButtonReal with the
# official bbb-install.sh, on a fresh Ubuntu 22.04 (a test VM or the runner
# of .github/workflows/bigbluebutton.yml); never on a server in use.
#
#   sudo tests/bbb/install.sh > /tmp/bbb.env && . /tmp/bbb.env
#
# The host name (default bbb.test) points to 127.0.0.1 and gets a
# self-signed certificate, trusted by the system (installed with -d, no
# Let's Encrypt). It prints EWIKI_TEST_BBB_URL and EWIKI_TEST_BBB_SECRET.
set -Eeuo pipefail

host="${EWIKI_BBB_HOST:-bbb.test}"
version=jammy-300 # the stable BigBlueButton 3.0 (bbb-install takes the newest 3.0.x)
log() { echo "$*" >&2; }

[ "$(id -u)" = 0 ] || { log "run as root"; exit 1; }
grep -q " $host\$" /etc/hosts || echo "127.0.0.1 $host" >> /etc/hosts

# a self-signed certificate for the host name, trusted by the system
mkdir -p /local/certs
openssl req -x509 -newkey rsa:2048 -nodes -days 7 -subj "/CN=$host" -addext "subjectAltName=DNS:$host" \
	-keyout /local/certs/privkey.pem -out /local/certs/fullchain.pem 2>/dev/null
cp /local/certs/fullchain.pem /usr/local/share/ca-certificates/ewiki-bbb-test.crt
update-ca-certificates >/dev/null

# bbb-install refuses to run next to Apache (the GitHub runner image has it);
# BigBlueButton brings its own nginx
if dpkg -s apache2 >/dev/null 2>&1; then
	systemctl stop apache2 2>/dev/null || true
	DEBIAN_FRONTEND=noninteractive apt-get purge -y -qq 'apache2*' >&2
fi

curl -fsSL https://raw.githubusercontent.com/bigbluebutton/bbb-install/v3.0.x-release/bbb-install.sh -o /tmp/bbb-install.sh
DEBIAN_FRONTEND=noninteractive bash /tmp/bbb-install.sh -v "$version" -s "$host" -d >&2

secret=$(bbb-conf --secret | sed -n 's/^ *Secret: *//p')
[ -n "$secret" ] || { log "no secret from bbb-conf"; exit 1; }
echo "export EWIKI_TEST_BBB_URL=https://$host/bigbluebutton/api"
echo "export EWIKI_TEST_BBB_SECRET=$secret"
