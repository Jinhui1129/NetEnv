#!/bin/sh
set -eu
# Disposable test-only endpoint. No forwarding to any external destination.
ip link add wgtest type wireguard
wg setconf wgtest /run/peer.conf
ip address add 192.0.2.7/32 dev wgtest
ip link set wgtest up
ip route add 10.119.0.3/32 dev wgtest
while true; do
    printf 'HTTP/1.1 200 OK\r\nContent-Length: 1\r\nConnection: close\r\n\r\n%s' "$1" | nc -s 192.0.2.7 -l -p 8181 -w 2 >/dev/null || true
done
