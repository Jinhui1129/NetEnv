package network

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

const MaxSubscription = 4 << 20
const MaxNodes = 2048

var (
	ErrLink     = errors.New("请输入服务商提供的公网 HTTPS 订阅地址，支持自定义端口")
	ErrTLS      = errors.New("订阅地址证书校验未通过（常见于 IP 直连订阅）。请从 Clash 导出 YAML 文件后导入")
	ErrFetch    = errors.New("订阅读取失败。请检查链接是否有效、网络是否连通，或从 Clash 导出 YAML 后导入")
	ErrFormat   = errors.New("没有可用节点。请选择 Clash/Mihomo 的 proxies 订阅或受支持的节点列表")
	ErrNode     = errors.New("节点不可用，请检查所选线路和服务商配置")
	ErrDNS      = errors.New("域名未解析到可用的公网 IPv4 地址，请检查本机网络和 DNS 设置")
	domainLabel = regexp.MustCompile("^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$")
)

func validHost(host string) bool {
	if ip, e := netip.ParseAddr(host); e == nil {
		return PublicIP(ip)
	}
	if len(host) > 253 || !strings.Contains(host, ".") || strings.Trim(host, ".0123456789") == "" {
		return false
	}
	for _, s := range strings.Split(host, ".") {
		if !domainLabel.MatchString(s) {
			return false
		}
	}
	return true
}

// Resolve a node host to one public IPv4 address. The system resolver is
// trusted only while it returns a real public address. A TUN client's Fake-IP
// answer is discarded and an encrypted DNS lookup decides instead, because
// Mihomo receives the same fake answer from its own resolver.
func PublicServer(ctx context.Context, host string) (netip.Addr, error) {
	return ResolvePublic(ctx, host)
}
func subscriptionURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || len(raw) > 8192 || u.Scheme != "https" || u.User != nil || strings.Contains(raw, "#") || !validHost(u.Hostname()) || strings.HasSuffix(u.Host, ":") {
		return nil, ErrLink
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.ParseUint(p, 10, 16); err != nil || n == 0 {
			return nil, ErrLink
		}
	}
	return u, nil
}

func Download(ctx context.Context, raw string) (Catalog, error) {
	u, err := subscriptionURL(raw)
	if err != nil {
		return Catalog{}, err
	}
	tr := &http.Transport{DisableKeepAlives: true, MaxResponseHeaderBytes: 64 << 10, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			host, port, e := net.SplitHostPort(addr)
			if e != nil {
				return nil, ErrLink
			}
			ip, e := PublicServer(ctx, host)
			if e != nil {
				return nil, e
			}
			return (&net.Dialer{Timeout: 7 * time.Second}).DialContext(ctx, "tcp4", net.JoinHostPort(ip.String(), port))
		}}
	defer tr.CloseIdleConnections()
	return fetchCatalog(ctx, u, tr)
}
func fetchCatalog(ctx context.Context, u *url.URL, tr http.RoundTripper) (Catalog, error) {
	c := http.Client{Transport: tr, Timeout: 20 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > 3 || req.URL.Scheme != "https" || req.URL.User != nil || !strings.EqualFold(req.URL.Host, u.Host) {
			return http.ErrUseLastResponse
		}
		req.Header.Del("Referer")
		return nil
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return Catalog{}, ErrLink
	}
	req.Header.Set("User-Agent", "clash.meta/1.19.35")
	req.Header.Set("Accept", "application/yaml, text/yaml, text/plain, */*")
	res, err := c.Do(req)
	if err != nil {
		if errors.Is(err, ErrDNS) {
			return Catalog{}, ErrDNS
		}
		if errors.Is(err, ErrLink) {
			return Catalog{}, ErrLink
		}
		var certErr *tls.CertificateVerificationError
		if errors.As(err, &certErr) {
			return Catalog{}, ErrTLS
		}
		return Catalog{}, ErrFetch
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || res.ContentLength > MaxSubscription {
		return Catalog{}, ErrFetch
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, MaxSubscription+1))
	defer clear(raw)
	if err != nil || len(raw) > MaxSubscription {
		return Catalog{}, ErrFetch
	}
	return ParseCatalog(raw)
}

// Decode only supported outbound fields. Provider rules, listeners, files,
// API controllers, scripts, nested providers and DNS settings never run.
type Node struct {
	Name                 string      `yaml:"name" json:"name"`
	Type                 string      `yaml:"type" json:"type"`
	Server               string      `yaml:"server" json:"server"`
	Port                 int         `yaml:"port" json:"port"`
	Password             string      `yaml:"password" json:"password,omitempty"`
	Username             string      `yaml:"username" json:"username,omitempty"`
	UUID                 string      `yaml:"uuid" json:"uuid,omitempty"`
	Cipher               string      `yaml:"cipher" json:"cipher,omitempty"`
	AlterID              int         `yaml:"alterId" json:"alterId,omitempty"`
	TLS                  bool        `yaml:"tls" json:"tls,omitempty"`
	SkipCertVerify       bool        `yaml:"skip-cert-verify" json:"skip-cert-verify,omitempty"`
	SNI                  string      `yaml:"sni" json:"sni,omitempty"`
	ServerName           string      `yaml:"servername" json:"servername,omitempty"`
	Network              string      `yaml:"network" json:"network,omitempty"`
	Flow                 string      `yaml:"flow" json:"flow,omitempty"`
	Fingerprint          string      `yaml:"client-fingerprint" json:"client-fingerprint,omitempty"`
	ALPN                 []string    `yaml:"alpn" json:"alpn,omitempty"`
	WS                   *WebSocket  `yaml:"ws-opts" json:"ws-opts,omitempty"`
	GRPC                 *GRPC       `yaml:"grpc-opts" json:"grpc-opts,omitempty"`
	H2                   *H2Opts     `yaml:"h2-opts" json:"h2-opts,omitempty"`
	Reality              *Reality    `yaml:"reality-opts" json:"reality-opts,omitempty"`
	Obfs                 string      `yaml:"obfs" json:"obfs,omitempty"`
	ObfsPassword         string      `yaml:"obfs-password" json:"obfs-password,omitempty"`
	Up                   string      `yaml:"up" json:"up,omitempty"`
	Down                 string      `yaml:"down" json:"down,omitempty"`
	CongestionController string      `yaml:"congestion-controller" json:"congestion-controller,omitempty"`
	UDPRelayMode         string      `yaml:"udp-relay-mode" json:"udp-relay-mode,omitempty"`
	Plugin               string      `yaml:"plugin" json:"plugin,omitempty"`
	PluginOpts           *PluginOpts `yaml:"plugin-opts" json:"plugin-opts,omitempty"`
}
type PluginOpts struct {
	Mode           string `yaml:"mode" json:"mode"`
	Host           string `yaml:"host" json:"host,omitempty"`
	Path           string `yaml:"path" json:"path,omitempty"`
	TLS            bool   `yaml:"tls" json:"tls,omitempty"`
	SkipCertVerify bool   `yaml:"skip-cert-verify" json:"skip-cert-verify,omitempty"`
}
type WebSocket struct {
	Path    string `yaml:"path" json:"path,omitempty"`
	Headers struct {
		Host string `yaml:"Host" json:"Host,omitempty"`
	} `yaml:"headers" json:"headers,omitempty"`
}
type GRPC struct {
	Service string `yaml:"grpc-service-name" json:"grpc-service-name"`
}
type H2Opts struct {
	Host []string `yaml:"host" json:"host,omitempty"`
	Path string   `yaml:"path" json:"path,omitempty"`
}
type Reality struct {
	Key string `yaml:"public-key" json:"public-key"`
	ID  string `yaml:"short-id" json:"short-id,omitempty"`
}
type Catalog struct {
	Source  string `json:"-"`
	Nodes   []Node
	Skipped int
}

func (Node) String() string   { return "[private proxy node]" }
func (Node) GoString() string { return "[private proxy node]" }
func (n Node) Valid() bool {
	if n.Name == "" || len(n.Name) > 256 || strings.Contains(n.Name, "://") || strings.Contains(strings.ToLower(n.Name), "token=") || strings.IndexFunc(n.Name, unicode.IsControl) >= 0 ||
		!validHost(n.Server) || n.Port < 1 || n.Port > 65535 {
		return false
	}
	if n.Network != "" && n.Network != "tcp" && n.Network != "ws" && n.Network != "grpc" && n.Network != "h2" {
		return false
	}
	if n.Plugin != "" && (n.Type != "ss" || (n.Plugin != "obfs" && n.Plugin != "v2ray-plugin") || n.PluginOpts == nil) {
		return false
	}
	if n.WS != nil && strings.ContainsAny(n.WS.Headers.Host+n.WS.Path, "\r\n") {
		return false
	}
	if n.H2 != nil && (len(n.H2.Host) > 8 || strings.ContainsAny(strings.Join(n.H2.Host, "")+n.H2.Path, "\r\n")) {
		return false
	}
	if strings.IndexFunc(n.SNI+n.ServerName+n.Flow+n.Fingerprint+n.Obfs+n.Up+n.Down+n.CongestionController+n.UDPRelayMode, unicode.IsControl) >= 0 {
		return false
	}
	if len(n.ALPN) > 10 {
		return false
	}
	raw, e := json.Marshal(n)
	if e != nil || len(raw) > 16<<10 {
		return false
	}
	switch n.Type {
	case "ss":
		return n.Password != "" && n.Cipher != "" && n.Cipher != "none" && n.Cipher != "dummy"
	case "vmess", "vless":
		return n.UUID != ""
	case "trojan", "hysteria2", "anytls":
		return n.Password != ""
	case "tuic":
		return n.Password != "" && n.UUID != ""
	case "http", "socks5":
		return true
	}
	return false
}
func (n Node) Transport() string {
	if n.Type == "hysteria2" || n.Type == "tuic" {
		return "udp"
	}
	return "tcp"
}

// Only the chosen outbound is passed to Mihomo. The destination is resolved
// at startup and the TLS identity is retained for domain-based nodes.
func (n Node) Config(ip netip.Addr) ([]byte, error) {
	return n.ProxyConfig(ip, false)
}

func (n Node) ProxyConfig(ip netip.Addr, useTUN bool) ([]byte, error) {
	if !n.Valid() || !ip.Is4() {
		return nil, ErrNode
	}
	original := n.Server
	// The provider published either a domain or a numeric address. A TLS
	// identity that falls back to the host must use the published form, not
	// the numeric address NetEnv resolved it to.
	fallback := original
	if n.Type == "vmess" || n.Type == "vless" {
		if n.ServerName == "" {
			if n.SNI != "" {
				n.ServerName = n.SNI
			} else {
				n.ServerName = fallback
			}
		}
	} else if n.SNI == "" {
		if n.ServerName != "" {
			n.SNI = n.ServerName
		} else {
			n.SNI = fallback
		}
	}
	if fallback != "" {
		if n.Network == "ws" {
			opts := WebSocket{}
			if n.WS != nil {
				opts = *n.WS
			}
			if opts.Headers.Host == "" {
				opts.Headers.Host = fallback
			}
			n.WS = &opts
		}
		if n.Network == "h2" {
			opts := H2Opts{}
			if n.H2 != nil {
				opts = *n.H2
			}
			if len(opts.Host) == 0 {
				opts.Host = []string{fallback}
			}
			n.H2 = &opts
		}
		if n.Plugin != "" && n.PluginOpts != nil && n.PluginOpts.Host == "" {
			opts := *n.PluginOpts
			opts.Host = fallback
			n.PluginOpts = &opts
		}
	}
	host := n.Server
	n.Name, n.Server = "selected", ip.String()
	if n.Type == "vmess" && n.Cipher == "" {
		n.Cipher = "auto"
	}
	doc := map[string]any{
		"port": 17890, "bind-address": "127.0.0.1", "allow-lan": false, "mode": "rule", "ipv6": false, "log-level": "silent",
		"proxies": []Node{n}, "rules": []string{"MATCH,selected"},
		"dns": map[string]bool{"enable": false}, "profile": map[string]bool{"store-selected": false},
	}
	if useTUN {
		// Guard owns the device and routes. Synthetic A records map back
		// to a hostname inside Mihomo, with no external DNS fallback.
		delete(doc, "port")
		doc["tun"] = map[string]any{
			"enable": true, "device": "tun0", "stack": "gvisor", "mtu": 1500,
			"auto-route": false, "auto-redirect": false, "auto-detect-interface": false,
		}
		doc["dns"] = map[string]any{
			"enable": true, "ipv6": false, "listen": "127.0.0.1:53",
			"enhanced-mode": "fake-ip", "fake-ip-range": "198.18.0.1/16",
			"nameserver": []string{"rcode://success"},
		}
	}
	// Mihomo dials the node through its system resolver, which a local TUN
	// client can answer with a fake address. Pin the host to the address that
	// was just validated so the dial and the guard rule agree on one IP.
	if _, err := netip.ParseAddr(host); err != nil {
		doc["hosts"] = map[string][]string{host: {ip.String()}}
	}
	return json.Marshal(doc)
}

func decode64(s string) ([]byte, error) {
	s = strings.TrimRight(strings.Join(strings.Fields(s), ""), "=")
	s = strings.NewReplacer("-", "+", "_", "/").Replace(s)
	return base64.RawStdEncoding.DecodeString(s)
}
func ParseCatalog(raw []byte) (Catalog, error) {
	var out Catalog
	if len(raw) == 0 || len(raw) > MaxSubscription || !utf8.Valid(raw) {
		return out, ErrFormat
	}
	raw = bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf}))
	if !bytes.Contains(raw, []byte(":")) {
		b, err := decode64(string(raw))
		if err != nil || !utf8.Valid(b) {
			return out, ErrFormat
		}
		raw = bytes.TrimSpace(b)
	}
	add := func(n Node) {
		n.Name = strings.TrimSpace(n.Name)
		n.Type = strings.ToLower(n.Type)
		if n.Valid() && len(out.Nodes) < MaxNodes {
			out.Nodes = append(out.Nodes, n)
		} else {
			out.Skipped++
		}
	}
	if bytes.Contains(raw, []byte("proxies:")) || bytes.HasPrefix(raw, []byte("{")) || bytes.Contains(raw, []byte(`"proxies":`)) {
		var doc yaml.Node
		if yaml.Unmarshal(raw, &doc) != nil || len(doc.Content) != 1 {
			return out, ErrFormat
		}
		root := doc.Content[0]
		if root.Kind != yaml.MappingNode {
			return out, ErrFormat
		}
		for i := 0; i+1 < len(root.Content); i += 2 {
			list := root.Content[i+1]
			if root.Content[i].Value != "proxies" || list.Kind != yaml.SequenceNode {
				continue
			}
			for _, row := range list.Content {
				var n Node
				if row.Kind != yaml.MappingNode || row.Decode(&n) != nil {
					out.Skipped++
					continue
				}
				add(n)
			}
			break
		}
	} else {
		for _, line := range strings.Split(string(raw), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			add(parseShare(line))
		}
	}
	if len(out.Nodes) == 0 {
		return out, ErrFormat
	}
	return out, nil
}

func parseNum(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(x))
		return n
	}
	return 0
}

func queryBool(q url.Values, keys ...string) bool {
	for _, k := range keys {
		switch strings.ToLower(strings.TrimSpace(q.Get(k))) {
		case "1", "true":
			return true
		}
	}
	return false
}

func parseShare(line string) Node {
	var n Node
	if strings.HasPrefix(line, "vmess://") {
		b, e := decode64(strings.TrimPrefix(line, "vmess://"))
		var x struct {
			Ps, Add, ID, Net, Host, Path, TLS, SNI, Scy, FP string
			Port, Aid, AllowInsecure, VerifyCert            any
		}
		if e != nil || json.Unmarshal(b, &x) != nil {
			return n
		}
		sni := x.SNI
		if sni == "" && x.TLS == "tls" {
			sni = x.Host
		}
		skip := parseNum(x.AllowInsecure) == 1 || x.AllowInsecure == true || x.VerifyCert == false
		n = Node{Name: x.Ps, Type: "vmess", UUID: x.ID, Server: x.Add, Network: x.Net, TLS: x.TLS == "tls", SkipCertVerify: skip, ServerName: sni, Cipher: x.Scy, Fingerprint: x.FP}
		n.Port = parseNum(x.Port)
		n.AlterID = parseNum(x.Aid)
		if x.Net == "ws" {
			n.WS = &WebSocket{Path: x.Path}
			n.WS.Headers.Host = x.Host
		}
		if x.Net == "grpc" {
			n.GRPC = &GRPC{Service: x.Path}
		}
		if x.Net == "h2" {
			n.H2 = &H2Opts{Path: x.Path}
			if x.Host != "" {
				n.H2.Host = strings.Split(x.Host, ",")
			}
		}
		return n
	}
	if strings.HasPrefix(line, "ss://") && !strings.Contains(line, "@") {
		data, fragment, _ := strings.Cut(line[5:], "#")
		plain, e := decode64(data)
		if e != nil {
			return n
		}
		auth, server, found := strings.Cut(string(plain), "@")
		if !found {
			return n
		}
		line = "ss://" + base64.RawURLEncoding.EncodeToString([]byte(auth)) + "@" + server + "#" + fragment
	}
	u, e := url.Parse(line)
	if e != nil || u.User == nil {
		return n
	}
	q := u.Query()
	sni := q.Get("sni")
	if sni == "" {
		sni = q.Get("peer")
	}
	n = Node{
		Name:                 u.Fragment,
		Type:                 strings.ToLower(u.Scheme),
		Server:               u.Hostname(),
		SNI:                  sni,
		SkipCertVerify:       queryBool(q, "insecure", "allowInsecure", "skip-cert-verify"),
		Network:              q.Get("type"),
		Flow:                 q.Get("flow"),
		Fingerprint:          q.Get("fp"),
		Obfs:                 q.Get("obfs"),
		ObfsPassword:         q.Get("obfs-password"),
		CongestionController: q.Get("congestion_control"),
		UDPRelayMode:         q.Get("udp_relay_mode"),
	}
	n.Port, _ = strconv.Atoi(u.Port())
	if n.Name == "" {
		n.Name = strings.ToUpper(n.Type)
	}
	if q.Get("alpn") != "" {
		n.ALPN = strings.Split(q.Get("alpn"), ",")
	}
	if n.Network == "ws" {
		n.WS = &WebSocket{Path: q.Get("path")}
		n.WS.Headers.Host = q.Get("host")
	}
	if n.Network == "grpc" {
		n.GRPC = &GRPC{Service: q.Get("serviceName")}
	}
	if n.Network == "h2" {
		n.H2 = &H2Opts{Path: q.Get("path")}
		if q.Get("host") != "" {
			n.H2.Host = strings.Split(q.Get("host"), ",")
		}
	}
	user := u.User.Username()
	switch n.Type {
	case "ss":
		if q.Get("plugin") != "" {
			return Node{}
		}
		if pw, ok := u.User.Password(); ok {
			n.Cipher, n.Password = user, pw
		} else if b, err := decode64(user); err == nil {
			n.Cipher, n.Password, _ = strings.Cut(string(b), ":")
		}
	case "vless":
		n.UUID = user
		n.ServerName = n.SNI
		sec := q.Get("security")
		n.TLS = sec == "tls" || sec == "reality" || sec == "xtls"
		if sec == "reality" {
			n.Reality = &Reality{Key: q.Get("pbk"), ID: q.Get("sid")}
		}
	case "trojan", "hysteria2", "hy2", "anytls":
		if n.Type == "hy2" {
			n.Type = "hysteria2"
		}
		n.Password = user
	case "tuic":
		n.UUID = user
		n.Password, _ = u.User.Password()
	default:
		return Node{}
	}
	return n
}
