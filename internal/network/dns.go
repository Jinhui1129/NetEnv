// Package level DNS policy for node hosts.
//
// A local TUN client (Clash / Mihomo with Fake-IP) hijacks every DNS answer on
// this machine, including the ones Mihomo receives from its own resolver inside
// the container. Handing it a synthetic 198.18.x.x address makes the proxy dial
// that fake IP and fail with a bare TLS error, so node hosts must be resolved
// through a resolver outside that interception.
package network

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

// ErrResolve replaces ErrDNS with an actionable message. The environment cannot
// start because the machine's DNS answer is not a real address.
var ErrResolve = errors.New("节点域名被本机 DNS 返回了假地址（TUN / Fake-IP 模式）。NetEnv 已经用加密 DNS 重试仍失败，请确认外网可达后重试，或从 Clash 导出 YAML 再导入")

const maxDNSAnswer = 4096

// dohEndpoints are tried in order. Certificates are still verified; only the
// DNS transport changes. Both are public resolvers that answer A records.
var dohEndpoints = []string{
	"https://223.5.5.5/resolve",
	"https://1.1.1.1/dns-query",
}

// The system resolver is used only when it returns a usable public address.
// Otherwise a DoH lookup decides, so a TUN client's fake answer never reaches
// the proxy dialer.
func ResolvePublic(ctx context.Context, host string) (netip.Addr, error) {
	if ip, err := netip.ParseAddr(host); err == nil {
		if !PublicIP(ip.Unmap()) {
			return netip.Addr{}, ErrResolve
		}
		return ip.Unmap(), nil
	}
	if !validHost(host) {
		return netip.Addr{}, ErrResolve
	}
	c, cancel := context.WithTimeout(ctx, 3*time.Second)
	system, systemErr := lookupSystem(c, host)
	cancel()
	if systemErr == nil {
		return system, nil
	}
	addr, err := lookupDoH(ctx, host)
	if err != nil {
		return netip.Addr{}, ErrResolve
	}
	return addr, nil
}

func lookupSystem(ctx context.Context, host string) (netip.Addr, error) {
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
	if err != nil || len(addrs) == 0 {
		return netip.Addr{}, ErrResolve
	}
	// A mixed or private answer is not usable, even if one entry is public.
	for _, ip := range addrs {
		if !PublicIP(ip.Unmap()) {
			return netip.Addr{}, ErrResolve
		}
	}
	return addrs[0].Unmap(), nil
}

func lookupDoH(ctx context.Context, host string) (netip.Addr, error) {
	tr := &http.Transport{
		DisableKeepAlives:      true,
		MaxResponseHeaderBytes: 32 << 10,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{
		Transport: tr,
		// The resolver is chosen by name in the list, never by a redirect.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	for _, base := range dohEndpoints {
		c, cancel := context.WithTimeout(ctx, 6*time.Second)
		ip, err := queryEndpoint(c, client, base, host)
		cancel()
		if err == nil {
			return ip, nil
		}
	}
	return netip.Addr{}, ErrResolve
}

func queryEndpoint(ctx context.Context, client *http.Client, base, host string) (netip.Addr, error) {
	if strings.Contains(base, "/dns-query") {
		return wireQuery(ctx, client, base, host)
	}
	body, err := jsonQuery(ctx, client, base, host)
	if err != nil {
		return netip.Addr{}, err
	}
	return firstPublicA(body)
}

func jsonQuery(ctx context.Context, client *http.Client, base, host string) ([]byte, error) {
	u := base + "?name=" + host + "&type=A"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/dns-json")
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, ErrResolve
	}
	return io.ReadAll(io.LimitReader(res.Body, maxDNSAnswer))
}

// wireQuery asks a DoH endpoint for an A record. Only type A is requested and
// only publically routable answers are accepted.
func wireQuery(ctx context.Context, client *http.Client, base, host string) (netip.Addr, error) {
	msg, err := dnsQueryA(host)
	if err != nil {
		return netip.Addr{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base, bytes.NewReader(msg))
	if err != nil {
		return netip.Addr{}, err
	}
	req.Header.Set("Content-Type", "application/dns-message")
	req.Header.Set("Accept", "application/dns-message")
	res, err := client.Do(req)
	if err != nil {
		return netip.Addr{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return netip.Addr{}, ErrResolve
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxDNSAnswer))
	if err != nil {
		return netip.Addr{}, err
	}
	return dnsAnswersFromWire(raw)
}

// firstPublicA reads the JSON answer shape used by AliDNS and Cloudflare.
func firstPublicA(body []byte) (netip.Addr, error) {
	var doc struct {
		Status int `json:"Status"`
		Answer []struct {
			Type int    `json:"type"`
			Data string `json:"data"`
		} `json:"Answer"`
	}
	if json.Unmarshal(body, &doc) != nil || doc.Status != 0 {
		return netip.Addr{}, ErrResolve
	}
	for _, a := range doc.Answer {
		if a.Type != 1 {
			continue
		}
		if ip, err := netip.ParseAddr(strings.TrimSpace(a.Data)); err == nil && PublicIP(ip.Unmap()) {
			return ip.Unmap(), nil
		}
	}
	return netip.Addr{}, ErrResolve
}

// dnsQueryA builds a minimal DNS query message for an A record.
func dnsQueryA(host string) ([]byte, error) {
	if len(host) > 253 || !validHost(host) {
		return nil, ErrResolve
	}
	msg := []byte{0x00, 0x01, 0x01, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 {
			return nil, ErrResolve
		}
		msg = append(msg, byte(len(label)))
		msg = append(msg, label...)
	}
	msg = append(msg, 0x00, 0x00, 0x01, 0x00, 0x01)
	return msg, nil
}

// dnsAnswersFromWire extracts the first public A record from a response.
func dnsAnswersFromWire(raw []byte) (netip.Addr, error) {
	if len(raw) < 12 {
		return netip.Addr{}, ErrResolve
	}
	if qd := int(raw[4])<<8 | int(raw[5]); qd != 1 {
		return netip.Addr{}, ErrResolve
	}
	if ancount := int(raw[6])<<8 | int(raw[7]); ancount == 0 {
		return netip.Addr{}, ErrResolve
	}
	off := 12
	for off < len(raw) && raw[off] != 0 {
		if raw[off]&0xC0 != 0 {
			return netip.Addr{}, ErrResolve
		}
		off += int(raw[off]) + 1
	}
	off++ // root label
	if off+4 > len(raw) {
		return netip.Addr{}, ErrResolve
	}
	off += 4 // QTYPE + QCLASS
	for off+12 <= len(raw) {
		// A compression pointer may end the owner name.
		nameLen := 0
		for off+nameLen < len(raw) {
			b := raw[off+nameLen]
			if b == 0 {
				nameLen++
				break
			}
			if b&0xC0 == 0xC0 {
				nameLen += 2
				break
			}
			nameLen += int(b) + 1
		}
		off += nameLen
		if off+10 > len(raw) {
			return netip.Addr{}, ErrResolve
		}
		typ := int(raw[off])<<8 | int(raw[off+1])
		rdlen := int(raw[off+8])<<8 | int(raw[off+9])
		off += 10
		if off+rdlen > len(raw) {
			return netip.Addr{}, ErrResolve
		}
		if typ == 1 && rdlen == 4 {
			var a [4]byte
			copy(a[:], raw[off:off+4])
			ip := netip.AddrFrom4(a)
			if PublicIP(ip) {
				return ip, nil
			}
		}
		off += rdlen
	}
	return netip.Addr{}, ErrResolve
}
