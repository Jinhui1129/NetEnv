#!/bin/sh
set -eu
# No host network access. The guard is the owner of this network namespace.
rules_hash() {
    rules=$(nft -s list table inet netenv) || exit 1
    printf '%s' "$rules" | sha256sum
}
lockdown() {
    # Never replace or flush the existing policy. Keep the emergency table
    # until the whole namespace is discarded, even if the first table returns.
    nft -f - <<'EOF'
table inet netenv_lock {
    chain deny {
        type filter hook output priority -160; policy drop;
    }
}
EOF
    exit 1
}
case "$1" in
    verify)
        if nft list table inet netenv_lock >/dev/null 2>&1; then exit 1; fi
        expected=$(cat /run/netenv-policy) || exit 1
        actual=$(rules_hash) || lockdown
        [ -n "$expected" ] && [ "$actual" = "$expected" ] || lockdown
        exit ;;
    ready)
        guard verify
        ip -4 route get 1.1.1.1 | grep -q 'dev tun0'
        ! ip -6 route show default | grep -q .
        exit ;;
    install) ;;
    *) exit 2 ;;
esac

# The CLI passes a validated numeric address and port, never a config fragment.
case "$2" in ''|*[!0-9.]*) exit 2;; esac
case "$3" in ''|*[!0-9]*) exit 2;; esac
case "${4:-}" in
    tcp|udp)
        # Only Mihomo's dedicated user may contact the pinned upstream.
        upstream="$4 dport $3 ip daddr $2 meta skuid 65532 accept"
        tunnel=""
        if [ "${5:-}" = tun ]; then
            # Pre-create the interface for the unprivileged Mihomo process.
            # Only marked-by-UID upstream sockets and desktop replies use eth0.
            ip tuntap add dev tun0 mode tun user 65532
            ip addr add 198.18.0.1/30 dev tun0
            ip link set dev tun0 mtu 1500 up
            ip -4 route add default dev tun0 table 17890
            ip -4 rule add priority 100 uidrange 65532-65532 lookup main
            # Keep replies to the Docker desktop forwarder on the bridge.
            # The output filter still denies new direct connections.
            ip -4 rule add priority 101 lookup main suppress_prefixlength 0
            ip -4 rule add priority 102 ipproto tcp sport 3001 lookup main
            ip -4 rule add priority 103 lookup 17890
            tunnel='oifname "tun0" meta l4proto { tcp, udp } th dport != 53 accept'
        fi
        # Only TUN mode runs a loopback resolver. Never use Docker DNS.
        printf 'nameserver 127.0.0.1\n' > /etc/resolv.conf
        ;;
    ""|doctor)
        upstream="udp dport $3 ip daddr $2 meta skuid 0 accept"
        tunnel='oifname "tun0" accept'
        ;;
    *) exit 2 ;;
esac
nft -f - <<EOF
table inet netenv {
    chain early {
        type filter hook output priority -150; policy accept;
        ip daddr 127.0.0.11 drop
    }
    chain outgoing {
        type filter hook output priority 10; policy drop;
        oifname "lo" accept
        meta nfproto ipv6 drop
        oifname "eth0" $upstream
        oifname "eth0" tcp sport 3001 ct direction reply ct state established accept
        ip daddr { 0.0.0.0/8, 10.0.0.0/8, 100.64.0.0/10, 127.0.0.0/8, 169.254.0.0/16, 172.16.0.0/12, 192.168.0.0/16, 224.0.0.0/3 } drop
        $tunnel
    }
    chain incoming {
        type filter hook input priority 10; policy drop;
        iifname "lo" accept
        meta nfproto ipv6 drop
        ct state established,related accept
        iifname "eth0" tcp dport 3001 accept
    }
    chain routed {
        type filter hook forward priority 10; policy drop;
    }
}
EOF
rules_hash > /run/netenv-policy
guard verify
if [ "${4:-}" = doctor ]; then
    test -c /dev/net/tun
    test -r /run/test-input
    test "$(cat /run/test-input)" = netenv
    exit 0
fi
exec sleep infinity
