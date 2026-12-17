package network

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSubscriptionURL(t *testing.T) {
	valid := []string{
		"https://sub.example.com/api/v1/client/subscribe?token=abc",
		"https://8.8.4.4:5000/api/v1/client/subscribe?token=abc",
		"  https://a-1.example.org:8443/sub  ",
	}
	for _, s := range valid {
		if _, err := subscriptionURL(s); err != nil {
			t.Fatalf("rejected valid URL %q: %v", s, err)
		}
	}
	invalid := []string{
		"",
		"http://sub.example.com/sub",
		"https://user:pass@sub.example.com/sub",
		"https://sub.example.com/sub#frag",
		"https://localhost/sub",
		"https://127.0.0.1:5000/sub",
		"https://10.0.0.1:5000/sub",
		"https://192.168.1.1:5000/sub",
		"https://198.18.0.1:5000/sub",
		"https://[::1]:5000/sub",
		"https://sub.example.com:0/sub",
		"https://sub.example.com:70000/sub",
		"https://sub.example.com:/sub",
		"https://123.456/sub",
	}
	for _, s := range invalid {
		if _, err := subscriptionURL(s); !errors.Is(err, ErrLink) {
			t.Fatalf("accepted invalid URL %q: %v", s, err)
		}
	}
}

func TestParseCatalogYAML(t *testing.T) {
	secret := "top-secret-credential-991"
	yamlBody := `
port: 7890
allow-lan: true
external-controller: 0.0.0.0:9090
script:
  code: |
    def main(ctx, metadata):
      return "DIRECT"
dns:
  enable: true
  nameserver: [114.114.114.114]
proxies:
  - name: "日本 IEPL 01"
    type: trojan
    server: jp1.example.com
    port: 443
    password: "` + secret + `"
    sni: bing.example.com
    skip-cert-verify: true
    network: ws
    ws-opts:
      path: /ws
  - name: "美国 Reality"
    type: vless
    server: 1.1.1.1
    port: 8443
    uuid: "11111111-2222-3333-4444-555555555555"
    tls: true
    sni: yahoo.example.com
    flow: xtls-rprx-vision
    client-fingerprint: chrome
    reality-opts:
      public-key: "pubkey123"
      short-id: "abcd"
  - name: "新加坡 HY2"
    type: hysteria2
    server: sg.example.com
    port: 20443
    password: "` + secret + `"
    obfs: salamander
    obfs-password: "obfs-pw"
    skip-cert-verify: true
  - name: "香港 SS"
    type: ss
    server: hk.example.com
    port: 8388
    cipher: 2022-blake3-aes-128-gcm
    password: "` + secret + `"
    plugin: obfs
    plugin-opts:
      mode: tls
  - name: "内网跳过"
    type: ss
    server: 192.168.1.10
    port: 8388
    cipher: aes-256-gcm
    password: "x"
  - name: "不支持协议"
    type: wireguard
    server: 8.8.8.8
    port: 51820
  - name: "token=leak"
    type: trojan
    server: 8.8.8.8
    port: 443
    password: "x"
`
	cat, err := ParseCatalog([]byte("\ufeff" + yamlBody))
	if err != nil {
		t.Fatal(err)
	}
	if len(cat.Nodes) != 4 || cat.Skipped != 3 {
		t.Fatalf("got %d nodes and %d skipped", len(cat.Nodes), cat.Skipped)
	}
	for _, n := range cat.Nodes {
		if strings.Contains(fmt.Sprintf("%s %#v", n, n), secret) {
			t.Fatal("Node String/GoString leaked secret")
		}
	}
	ip := netip.MustParseAddr("93.184.216.34")
	// Domain-based trojan WS node preserves SNI and sets WS Host fallback to original domain.
	cfg0, err := cat.Nodes[0].Config(ip)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(cfg0), `"server":"93.184.216.34"`) ||
		!strings.Contains(string(cfg0), `"sni":"bing.example.com"`) ||
		!strings.Contains(string(cfg0), `"skip-cert-verify":true`) ||
		!strings.Contains(string(cfg0), `"Host":"jp1.example.com"`) ||
		strings.Contains(string(cfg0), "0.0.0.0:9090") {
		t.Fatalf("unexpected trojan config: %s", cfg0)
	}
	// IP-based vless node with sni copies sni to servername for Mihomo.
	cfg1, err := cat.Nodes[1].Config(netip.MustParseAddr("1.1.1.1"))
	if err != nil || !strings.Contains(string(cfg1), `"servername":"yahoo.example.com"`) {
		t.Fatalf("missing servername on IP vless node: %s %v", cfg1, err)
	}
	if cat.Nodes[2].Transport() != "udp" || cat.Nodes[0].Transport() != "tcp" {
		t.Fatal("wrong transport detection")
	}
	// SS plugin-opts preserves domain Host fallback.
	cfg3, err := cat.Nodes[3].Config(ip)
	if err != nil || !strings.Contains(string(cfg3), `"host":"hk.example.com"`) {
		t.Fatalf("missing plugin host fallback: %s %v", cfg3, err)
	}
	// A domain node pins its host to the validated address so a local TUN
	// client cannot hand the dialer a fake address. An IP node needs no entry.
	var doc map[string]any
	if json.Unmarshal(cfg0, &doc) != nil {
		t.Fatal("bad config json")
	}
	hosts, ok := doc["hosts"].(map[string]any)
	if !ok || len(hosts) != 1 {
		t.Fatalf("domain node not pinned: %s", cfg0)
	}
	list, ok := hosts["jp1.example.com"].([]any)
	if !ok || len(list) != 1 || list[0] != "93.184.216.34" {
		t.Fatalf("wrong pinned host: %v", hosts)
	}
	if strings.Contains(string(cfg1), `"hosts":`) {
		t.Fatalf("ip node should not add a host entry: %s", cfg1)
	}
	// A plain domain node without sni keeps the published domain as its TLS
	// identity, even though the dial address was replaced by a resolved IP.
	bare := Node{Name: "n", Type: "trojan", Server: "jp.example.com", Port: 443, Password: "x"}
	raw, err := bare.Config(netip.MustParseAddr("93.184.216.34"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"sni":"jp.example.com"`) || !strings.Contains(string(raw), `"server":"93.184.216.34"`) {
		t.Fatalf("domain node lost its TLS identity: %s", raw)
	}
	if !strings.Contains(string(raw), `"jp.example.com":["93.184.216.34"]`) {
		t.Fatalf("domain node host not pinned: %s", raw)
	}
}

func TestParseCatalogShareLinks(t *testing.T) {
	vmessObj := map[string]any{
		"v": "2", "ps": "日本 VMess", "add": "vmess.example.com", "port": "443",
		"id": "11111111-2222-3333-4444-555555555555", "aid": "", "net": "ws",
		"host": "cdn.example.com", "path": "/v2", "tls": "tls", "allowInsecure": 1,
	}
	vmessJSON, _ := json.Marshal(vmessObj)
	ssPlain := base64.StdEncoding.EncodeToString([]byte("aes-256-gcm:ss-pass@ss.example.com:8388"))
	ssSIP002 := base64.RawURLEncoding.EncodeToString([]byte("chacha20-ietf-poly1305:pw2"))
	lines := strings.Join([]string{
		"vmess://" + base64.StdEncoding.EncodeToString(vmessJSON),
		"vless://11111111-2222-3333-4444-555555555555@vless.example.com:443?security=reality&sni=www.example.com&fp=chrome&pbk=key1&sid=01&type=grpc&serviceName=grpc1#%E7%BE%8E%E5%9B%BD%20VLESS",
		"trojan://tr-pass@trojan.example.com:443?peer=sni.example.com&allowInsecure=1#Trojan-Node",
		"hy2://hy-pass@hy2.example.com:8443?insecure=1&sni=hy.example.com&obfs=salamander&obfs-password=opw#HY2-Node",
		"tuic://11111111-2222-3333-4444-555555555555:tuic-pw@tuic.example.com:8443?sni=tuic.example.com&congestion_control=bbr#TUIC-Node",
		"ss://" + ssPlain + "#Legacy-SS",
		"ss://" + ssSIP002 + "@1.1.1.1:8388#SIP002-SS",
		"ssr://unsupported",
	}, "\r\n")
	encoded := base64.StdEncoding.EncodeToString([]byte(lines))
	cat, err := ParseCatalog([]byte(encoded))
	if err != nil {
		t.Fatal(err)
	}
	if len(cat.Nodes) != 7 || cat.Skipped != 1 {
		t.Fatalf("got %d nodes and %d skipped", len(cat.Nodes), cat.Skipped)
	}
	if cat.Nodes[0].Name != "日本 VMess" || !cat.Nodes[0].SkipCertVerify || cat.Nodes[0].ServerName != "cdn.example.com" {
		t.Fatal("unexpected vmess parse")
	}
	if cat.Nodes[1].Name != "美国 VLESS" || cat.Nodes[1].GRPC == nil || cat.Nodes[1].GRPC.Service != "grpc1" {
		t.Fatal("unexpected vless parse")
	}
	if cat.Nodes[2].SNI != "sni.example.com" || !cat.Nodes[2].SkipCertVerify {
		t.Fatal("unexpected trojan parse")
	}
	if cat.Nodes[3].Type != "hysteria2" || !cat.Nodes[3].SkipCertVerify || cat.Nodes[3].Obfs != "salamander" {
		t.Fatal("unexpected hy2 parse")
	}
	if cat.Nodes[4].CongestionController != "bbr" || cat.Nodes[4].Transport() != "udp" {
		t.Fatal("unexpected tuic parse")
	}
}

func TestFetchCatalogErrors(t *testing.T) {
	u, err := subscriptionURL("https://sub.example.com:5000/api/v1/client/subscribe?token=test")
	if err != nil {
		t.Fatal(err)
	}
	// TLS certificate verification failure maps to ErrTLS without echoing the URL or token.
	_, err = fetchCatalog(context.Background(), u, roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, &tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}
	}))
	if !errors.Is(err, ErrTLS) || strings.Contains(err.Error(), "token=test") {
		t.Fatalf("expected ErrTLS, got %v", err)
	}
	// ErrDNS propagates cleanly through http.Client url.Error wrapping.
	_, err = fetchCatalog(context.Background(), u, roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, &url.Error{Op: "Get", URL: u.String(), Err: ErrDNS}
	}))
	if !errors.Is(err, ErrDNS) {
		t.Fatalf("expected ErrDNS, got %v", err)
	}
	// Non-200 HTTP response maps to ErrFetch.
	_, err = fetchCatalog(context.Background(), u, roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 403, Body: io.NopCloser(strings.NewReader("denied"))}, nil
	}))
	if !errors.Is(err, ErrFetch) {
		t.Fatalf("expected ErrFetch, got %v", err)
	}
}

// A local TUN client answers every lookup with a synthetic 198.18.x.x address.
// The resolver must not accept that answer, and must reach a real address
// through an encrypted lookup instead.
func TestResolveRejectsFakeIP(t *testing.T) {
	// Private and documentation ranges are never valid answers.
	for _, s := range []string{"198.18.0.5", "10.1.2.3", "192.168.1.1", "100.64.0.1", "127.0.0.1", "0.0.0.0"} {
		ip := netip.MustParseAddr(s)
		if PublicIP(ip) {
			t.Fatalf("%s accepted", s)
		}
	}
	// The DNS wire parser only returns public A records.
	msg, err := dnsQueryA("example.org")
	if err != nil || len(msg) < 12 {
		t.Fatal("bad query", err)
	}
	// A fake address in an answer must not be returned.
	fake := append([]byte{0x12, 0x34, 0x81, 0x80, 0x00, 0x01, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00}, msg[12:]...)
	fake = append(fake, 0xC0, 0x0C, 0x00, 0x01, 0x00, 0x01, 0x00, 0x00, 0x00, 0x3C, 0x00, 0x04, 198, 18, 0, 5)
	if ip, err := dnsAnswersFromWire(fake); err == nil {
		t.Fatalf("fake address accepted: %v", ip)
	}
	real := append([]byte{0x12, 0x34, 0x81, 0x80, 0x00, 0x01, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00}, msg[12:]...)
	real = append(real, 0xC0, 0x0C, 0x00, 0x01, 0x00, 0x01, 0x00, 0x00, 0x00, 0x3C, 0x00, 0x04, 93, 184, 216, 34)
	if ip, err := dnsAnswersFromWire(real); err != nil || ip.String() != "93.184.216.34" {
		t.Fatal("real answer rejected", ip, err)
	}
	// JSON answers follow the same rule: skip CNAME, keep only public A.
	body := []byte(`{"Status":0,"Answer":[{"name":"example.org","type":5,"data":"x.example.net"},{"name":"example.org","type":1,"data":"198.18.1.1"},{"name":"example.org","type":1,"data":"93.184.216.34"}]}`)
	if ip, err := firstPublicA(body); err != nil || ip.String() != "93.184.216.34" {
		t.Fatal("json answer not filtered", ip, err)
	}
}

// The system resolver can be answered by a local TUN client with a synthetic
// address. When that answer is not a real public IPv4 address, the encrypted
// lookup has to decide, and a failure must say what happened instead of
// producing a bare dial error inside the proxy container.
func TestResolvePublicRejectsPrivateAnswer(t *testing.T) {
	// These are the forms a TUN client uses to answer a local lookup.
	for _, s := range []string{"198.18.0.150", "198.19.255.1", "100.64.0.1"} {
		ip := netip.MustParseAddr(s)
		if PublicIP(ip) {
			t.Fatalf("%s must not be treated as public", s)
		}
	}
	// A name that cannot exist must fail loudly, not resolve to a fake address.
	c, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	if ip, err := ResolvePublic(c, "no-such-host-zzz-netenv.example"); err == nil {
		t.Fatalf("bogus name resolved: %v", ip)
	}
	if _, err := ResolvePublic(c, "198.18.0.150"); err == nil {
		t.Fatal("fake ip accepted as a node host")
	}
}
