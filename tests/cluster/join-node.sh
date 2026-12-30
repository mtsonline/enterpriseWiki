#!/bin/sh
# A second node joins the cluster of the wiki of EWIKI_CONFIG for the browser
# test (Administration -> Cluster lists it and revokes it), the real way:
# a token of the instance administration and "ewiki cluster join" with the
# node's own config.yaml (mode cluster, its folder for the key). The node is
# not started: it is listed without signs of life.
#
#	tests/cluster/join-node.sh
set -eu
node="$(dirname "$EWIKI_CONFIG")/node.yaml"
cp "$EWIKI_CONFIG" "$node"
EWIKI_CONFIG="$node" ./bin/ewiki config set mode cluster >/dev/null
# cluster.listen last: it is checked together with the other two
EWIKI_CONFIG="$node" ./bin/ewiki config set cluster.dir "$(dirname "$EWIKI_CONFIG")/node" >/dev/null
EWIKI_CONFIG="$node" ./bin/ewiki config set cluster.advertise node-e2e.example.com:7443 >/dev/null
EWIKI_CONFIG="$node" ./bin/ewiki config set cluster.listen 127.0.0.1:17443 >/dev/null
token=$(./bin/ewiki cluster token | sed -n 's/.*"token": *"\(ewc_[A-Za-z0-9_-]*\)".*/\1/p')
[ -n "$token" ] || { echo "join-node: no token" >&2; exit 1; }
EWIKI_CONFIG="$node" ./bin/ewiki cluster join "$token" >/dev/null
echo "join-node: node-e2e.example.com:7443 joined"
