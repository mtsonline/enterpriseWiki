#!/usr/bin/env bash
# Sets up the runner of SDK plugins next to a systemd installation of
# Enterprise Wiki (scripts/install.sh): a service of its own under another
# Linux user, without network, that starts the plugins in their sandbox.
#
#   sudo ./scripts/install-plugin-runner.sh [INSTALL_DIR]   (default /opt/enterprisewiki)
#
# It creates the user and group ewiki-plugins (the wiki's user joins the
# group), the directories, a shared secret, the service
# enterprisewiki-plugins.service, and enters plugins.runner in the wiki's
# config.yaml. Run it again after an update: it changes nothing that exists.
set -euo pipefail
DIR="${1:-/opt/enterprisewiki}"
WIKI_USER="${EWIKI_USER:-ewiki}"
RUNNER_USER=ewiki-plugins
BASE=/var/lib/ewiki-plugins
SECRETS=/etc/ewiki

if [ "$(id -u)" -ne 0 ]; then echo "please run as root (sudo)" >&2; exit 1; fi
id "$WIKI_USER" >/dev/null 2>&1 || { echo "the wiki's user $WIKI_USER does not exist (scripts/install.sh first)" >&2; exit 1; }

echo "==> user and group $RUNNER_USER"
getent group "$RUNNER_USER" >/dev/null || groupadd --system "$RUNNER_USER"
id "$RUNNER_USER" >/dev/null 2>&1 || useradd --system --gid "$RUNNER_USER" --home "$BASE" --shell /usr/sbin/nologin "$RUNNER_USER"
usermod -aG "$RUNNER_USER" "$WIKI_USER"

echo "==> directories"
# programs: the wiki puts them there, the runner only reads them
install -d -o "$WIKI_USER" -g "$RUNNER_USER" -m 2750 "$BASE/programs"
# data: each plugin's own directory, for the wiki and the runner's group
install -d -o "$RUNNER_USER" -g "$RUNNER_USER" -m 2770 "$BASE/data"

echo "==> shared secret"
install -d -o root -g root -m 0755 "$SECRETS"
# one secret, two copies: each service reads only its own
if [ ! -s "$SECRETS/plugin-runner.secret" ]; then
  umask 077
  head -c 48 /dev/urandom | base64 > "$SECRETS/plugin-runner.secret"
fi
install -o "$WIKI_USER" -g "$WIKI_USER" -m 0400 "$SECRETS/plugin-runner.secret" "$SECRETS/plugin-runner.wiki.secret"
install -o "$RUNNER_USER" -g "$RUNNER_USER" -m 0400 "$SECRETS/plugin-runner.secret" "$SECRETS/plugin-runner.runner.secret"

echo "==> systemd service"
WIKI_UID="$(id -u "$WIKI_USER")"
cat > /etc/systemd/system/enterprisewiki-plugins.service <<UNIT
[Unit]
Description=Enterprise Wiki – runner of SDK plugins
Before=enterprisewiki.service

[Service]
User=$RUNNER_USER
Group=$RUNNER_USER
ExecStart=$DIR/bin/ewiki plugin-runner --socket /run/ewiki-plugins/runner.sock --secret-file $SECRETS/plugin-runner.runner.secret --programs $BASE/programs --data $BASE/data --wiki-uid $WIKI_UID
Restart=always
RestartSec=3
# the socket directory, for the wiki's group
RuntimeDirectory=ewiki-plugins
RuntimeDirectoryMode=2770
UMask=0007
# no network at all: plugins reach other servers only through the wiki's proxy
PrivateNetwork=yes
RestrictAddressFamilies=AF_UNIX
NoNewPrivileges=yes
ProtectSystem=strict
ReadWritePaths=$BASE/data
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectControlGroups=yes
ProtectProc=invisible
CapabilityBoundingSet=
# all plugins together
MemoryMax=4G
TasksMax=512

[Install]
WantedBy=multi-user.target
UNIT
systemctl daemon-reload
systemctl enable --now enterprisewiki-plugins

echo "==> the wiki's configuration"
sudo -u "$WIKI_USER" env HOME="$DIR" "$DIR/bin/ewiki" --config "$DIR/config.yaml" config set plugins.runner \
  "{socket: /run/ewiki-plugins/runner.sock, secret_file: $SECRETS/plugin-runner.wiki.secret, data: $BASE/data, programs: $BASE/programs}"
systemctl restart enterprisewiki
echo "==> done. Status: systemctl status enterprisewiki-plugins"
echo "    Programs of SDK plugins belong in $BASE/programs (plugins.sdk_dev until packages exist)."
