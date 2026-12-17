// Package network accepts a deliberately small WireGuard configuration dialect.
package network

import (
	"crypto/ecdh"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"unicode/utf8"
)

const MaxSize = 64 << 10

type Profile struct {
	Endpoint netip.AddrPort
	Address  netip.Prefix
	Identity string
	data     string
}

// Never include source values (even invalid section names) in diagnostics.
func (p Profile) INI() string      { return p.data }
func (p Profile) String() string   { return "[wireguard]" }
func (p Profile) GoString() string { return p.String() }

var reserved = func() []netip.Prefix {
	var ranges []netip.Prefix
	for _, s := range strings.Fields("0.0.0.0/8 10.0.0.0/8 100.64.0.0/10 127.0.0.0/8 169.254.0.0/16 172.16.0.0/12 192.0.0.0/24 192.0.2.0/24 192.88.99.0/24 192.168.0.0/16 198.18.0.0/15 198.51.100.0/24 203.0.113.0/24 224.0.0.0/3") {
		ranges = append(ranges, netip.MustParsePrefix(s))
	}
	return ranges
}()

func PublicIP(addr netip.Addr) bool {
	if !addr.Is4() || !addr.IsGlobalUnicast() {
		return false
	}
	for _, n := range reserved {
		if n.Contains(addr) {
			return false
		}
	}
	return true
}
func Parse(raw []byte) (Profile, error) {
	var p Profile
	if len(raw) == 0 || len(raw) > MaxSize || !utf8.Valid(raw) || strings.ContainsRune(string(raw), 0) {
		return p, fmt.Errorf("需要 1–65536 字节的 UTF-8 配置")
	}
	section := ""
	fields := map[string]string{}
	var client, peer []byte
	for i, line := range strings.Split(strings.TrimPrefix(string(raw), "\ufeff"), "\n") {
		s, _, _ := strings.Cut(line, "#")
		s = strings.TrimSpace(s)
		if s == "" || strings.HasPrefix(s, ";") {
			continue
		}
		if (s == "[Interface]" && section == "") || (s == "[Peer]" && section == "[Interface]") {
			section = s
			continue
		}
		key, val, ok := strings.Cut(s, "=")
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		if !ok || section == "" || fields[key] != "" {
			return Profile{}, fmt.Errorf("第 %d 行存在重复字段、多个对端或格式错误", i+1)
		}
		bad := func() error { return fmt.Errorf("第 %d 行 %s 无效", i+1, key) }
		switch section + "." + key {
		case "[Interface].PrivateKey", "[Peer].PublicKey", "[Peer].PresharedKey":
			decoded, err := base64.StdEncoding.Strict().DecodeString(val)
			if err != nil || len(decoded) != 32 || base64.StdEncoding.EncodeToString(decoded) != val || string(decoded) == string(make([]byte, 32)) {
				return Profile{}, bad()
			}
			if key == "PrivateKey" {
				priv, err := ecdh.X25519().NewPrivateKey(decoded)
				if err != nil {
					return Profile{}, bad()
				}
				client = priv.PublicKey().Bytes()
			}
			if key == "PublicKey" {
				peer = decoded
			}
		case "[Interface].Address":
			addr, err := netip.ParsePrefix(val)
			if err != nil || !addr.Addr().Is4() || !addr.Addr().IsGlobalUnicast() || addr.Bits() == 0 {
				return Profile{}, bad()
			}
			p.Address = addr
		case "[Peer].AllowedIPs":
			if val != "0.0.0.0/0" {
				return Profile{}, fmt.Errorf("第 %d 行 AllowedIPs 仅支持 IPv4 全隧道", i+1)
			}
		case "[Peer].Endpoint":
			ep, err := netip.ParseAddrPort(val)
			if err != nil || !PublicIP(ep.Addr()) || ep.Port() == 0 {
				return Profile{}, fmt.Errorf("第 %d 行 Endpoint 需要公网 IPv4 和有效 UDP 端口", i+1)
			}
			p.Endpoint = ep
			val = ep.String()
		case "[Peer].PersistentKeepalive":
			n, err := strconv.ParseUint(val, 10, 16)
			if err != nil {
				return Profile{}, bad()
			}
			val = strconv.Itoa(int(n))
		case "[Interface].DNS", "[Interface].PostUp", "[Interface].PreUp", "[Interface].PostDown", "[Interface].PreDown", "[Interface].Table":
			return Profile{}, fmt.Errorf("第 %d 行不支持 %s", i+1, key)
		default:
			return Profile{}, fmt.Errorf("第 %d 行包含不支持的字段或区段", i+1)
		}
		fields[key] = val
	}
	for _, k := range []string{"Address", "PrivateKey", "PublicKey", "Endpoint", "AllowedIPs"} {
		if fields[k] == "" {
			return Profile{}, fmt.Errorf("缺少字段 %s", k)
		}
	}
	if p.Address.Contains(p.Endpoint.Addr()) {
		return Profile{}, fmt.Errorf("隧道地址与对端冲突")
	}
	fingerprint := sha256.Sum256(append(client, peer...))
	p.Identity = hex.EncodeToString(fingerprint[:])
	var b strings.Builder
	b.WriteString("[Interface]\n")
	for _, k := range []string{"PrivateKey", "Address", "PublicKey", "Endpoint", "AllowedIPs", "PresharedKey", "PersistentKeepalive"} {
		if k == "PublicKey" {
			b.WriteString("\n[Peer]\n")
		}
		if fields[k] != "" {
			fmt.Fprintf(&b, "%s = %s\n", k, fields[k])
		}
	}
	p.data = b.String()
	return p, nil
}
