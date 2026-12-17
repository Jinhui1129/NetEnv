package engine

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"

	"netenv/internal/network"
	"netenv/internal/store"
)

var (
	ProbeFailed = errors.New("出口未知，检测未通过")
	InvalidURL  = errors.New("请提供不带凭据、查询参数或片段的 HTTPS 检测地址，端口为 443")
	hostPattern = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9.-]{0,251}[a-zA-Z0-9]$")
)

func parseURL(raw string) (*url.URL, error) {
	u, e := url.Parse(raw)
	if e != nil || u.Scheme != "https" || u.User != nil || !hostPattern.MatchString(u.Hostname()) || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || len(raw) > 2048 || (u.Port() != "" && u.Port() != "443") {
		return nil, InvalidURL
	}
	if addr, e := netip.ParseAddr(u.Hostname()); e == nil && !network.PublicIP(addr) {
		return nil, InvalidURL
	}
	return u, nil
}
func validResponse(raw string) (string, error) {
	ip, e := netip.ParseAddr(strings.TrimSpace(raw))
	if len(raw) > 1024 || e != nil || !network.PublicIP(ip) {
		return "", ProbeFailed
	}
	return ip.String(), nil
}

const TraceURL = "https://www.cloudflare.com/cdn-cgi/trace"

type exitInfo struct{ IP, Country string }

func decodeExit(u *url.URL, raw string) (exitInfo, error) {
	var result exitInfo
	if u.String() == TraceURL {
		if len(raw) > 1024 {
			return result, ProbeFailed
		}
		var ip string
		for _, line := range strings.Split(raw, "\n") {
			k, v, _ := strings.Cut(strings.TrimSpace(line), "=")
			switch k {
			case "ip":
				if ip != "" {
					return exitInfo{}, ProbeFailed
				}
				ip = v
			case "loc":
				if len(v) != 2 || v[0] < 'A' || v[0] > 'Z' || v[1] < 'A' || v[1] > 'Z' || result.Country != "" {
					return exitInfo{}, ProbeFailed
				}
				result.Country = v
			}
		}
		// The pinned upstream is IPv4, but a remote proxy can itself
		// connect to the measurement service via a public IPv6 address.
		if addr, e := netip.ParseAddr(ip); e == nil && addr.Is6() && !addr.Is4In6() && addr.Zone() == "" && netip.MustParsePrefix("2000::/3").Contains(addr) && !netip.MustParsePrefix("2001:db8::/32").Contains(addr) {
			result.IP = addr.String()
			return result, nil
		}
		raw = ip
	}
	ip, e := validResponse(raw)
	if e != nil {
		return exitInfo{}, e
	}
	result.IP = ip
	return result, nil
}
func hostProbe(ctx context.Context, u *url.URL) (exitInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	addr, e := network.PublicServer(ctx, u.Hostname())
	if e != nil {
		return exitInfo{}, ProbeFailed
	}
	tr := &http.Transport{DisableKeepAlives: true, DisableCompression: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp4", net.JoinHostPort(addr.String(), "443"))
	}}
	defer tr.CloseIdleConnections()
	cl := http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, e := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if e != nil {
		return exitInfo{}, ProbeFailed
	}
	res, e := cl.Do(req)
	if e != nil {
		return exitInfo{}, ProbeFailed
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return exitInfo{}, ProbeFailed
	}
	raw, e := io.ReadAll(io.LimitReader(res.Body, 1025))
	if e != nil {
		return exitInfo{}, ProbeFailed
	}
	return decodeExit(u, string(raw))
}
func (s *Engine) appProbe(ctx context.Context, v store.Env, u *url.URL) (exitInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	app, e := s.inspect(ctx, v, "browser")
	if e != nil {
		return exitInfo{}, ProbeFailed
	}
	// Resolve in the app namespace, then pin the validated IP for the TLS request.
	if v.IsClash() {
		// Delegate the destination hostname to the selected proxy, never to host DNS.
		args := []string{"curl", "--disable", "--silent"}
		if v.Prefs.TUN {
			args = append(args, "--noproxy", "*", "--ipv4")
		} else {
			args = append(args, "--proxy", proxyURL, "--noproxy", "")
		}
		args = append(args, "--proto", "=https", "--max-time", "10", "--max-filesize", "1024", "--globoff", "--write-out", "|%{http_code}", u.String())
		b, e := s.exec(ctx, app.ID, "1000", args...)
		if e != nil || !strings.HasSuffix(b, "|200") {
			return exitInfo{}, ProbeFailed
		}
		return decodeExit(u, strings.TrimSuffix(b, "|200"))
	}
	out, e := s.exec(ctx, app.ID, "1000", "getent", "ahostsv4", u.Hostname())
	if e != nil {
		return exitInfo{}, ProbeFailed
	}
	var ip string
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		addr, e := netip.ParseAddr(f[0])
		if e != nil || !network.PublicIP(addr) {
			return exitInfo{}, ProbeFailed
		}
		ip = addr.String()
	}
	if ip == "" {
		return exitInfo{}, ProbeFailed
	}
	b, e := s.exec(ctx, app.ID, "1000", "curl", "--disable", "--silent", "--noproxy", "*", "--proto", "=https", "--max-time", "10", "--max-filesize", "1024", "--globoff", "--resolve", u.Hostname()+":443:"+ip, "--write-out", "|%{http_code}", u.String())
	if e != nil || !strings.HasSuffix(b, "|200") {
		return exitInfo{}, ProbeFailed
	}
	return decodeExit(u, strings.TrimSuffix(b, "|200"))
}
func (s *Engine) Check(ctx context.Context, v store.Env, raw string, compare bool) (map[string]any, error) {
	u, e := parseURL(raw)
	if e != nil {
		return nil, e
	}
	if s.Observe(ctx, v).State != store.Running {
		return nil, Unsafe
	}
	begin := time.Now()
	ip, e := s.appProbe(ctx, v, u)
	result := map[string]any{"observed_at": time.Now().UTC().Format(time.RFC3339), "exit_ip": nil, "name": v.Name}
	if e != nil {
		return result, e
	}
	result["exit_ip"] = ip.IP
	result["country"] = ip.Country
	result["latency_ms"] = time.Since(begin).Milliseconds()
	if compare {
		h, e := hostProbe(ctx, u)
		if e != nil {
			result["host_ip"] = nil
			return result, e
		}
		result["host_ip"] = h.IP
		result["host_country"] = h.Country
		if h.IP == ip.IP {
			result["warning"] = "SAME_EXIT"
		}
	}
	return result, nil
}
